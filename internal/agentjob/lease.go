// lease.go — database leases for job claims (card jobdb-lease-claim,
// plan-jobs-db).
//
// In database mode a claim is a lease, not a status flip: the worker
// stamps lease_owner (WorkerID()) and lease_until (now +
// job_lease_seconds) on the jobs row, and a per-Store keeper goroutine
// extends lease_until every TTL/6 (30 s at the default 180 s) while the
// round holds the job. A worker that dies simply stops beating; once
// lease_until has passed — and the restart grace window below has
// elapsed — the job is claimable again. No pid check, no stale "claimed"
// status to clean up: the files path judges dead claims by pid
// (claimDead); the database judges them by expiry.
//
// The claim transaction is the only way a job changes hands:
//
//	SELECT pg_advisory_xact_lock(7710002)   -- serialize claims cluster-wide
//	SELECT … FOR UPDATE the candidate      -- lock the row itself
//	re-count the group's live leases       -- enforce the cap (plan pq-2)
//	UPDATE … lease_owner, lease_until      -- stamp, commit
//
// so two workers can never claim the same job and the group cap
// (per_epic_parallel) cannot be exceeded by a race. The advisory lock is
// transaction-scoped: it is released by the commit, and every claim on
// every node lines up behind it.
//
// Only the lease columns are written. The state document (ready →
// claimed), the event ledger row and the round-robin clock are the
// caller's follow-up — the lease is the distributed half of a claim, the
// mirror half stays in DualWrite (card agentjob-db-dispatch).
package agentjob

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// settingJobLeaseSeconds is the store setting carrying the lease TTL.
const settingJobLeaseSeconds = "job_lease_seconds"

// DefaultJobLeaseSeconds is the lease TTL when the setting is absent,
// unparsable or nonsensical: three minutes. The keeper beats at TTL/6,
// so the owner misses at most five beats before the lease dies — long
// enough to survive a busy box, short enough that a dead worker's job
// returns to the pool quickly.
const DefaultJobLeaseSeconds = 180

// JobLeaseSeconds returns the lease TTL in seconds, read through the
// settings seam. Missing or invalid falls back to the default: the TTL
// is a preference, never a wedge (the PerEpicParallel rule).
func (s *Store) JobLeaseSeconds() int {
	v, err := s.GetSetting(settingJobLeaseSeconds)
	if err != nil || v == "" {
		return DefaultJobLeaseSeconds
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return DefaultJobLeaseSeconds
	}
	return n
}

// SetJobLeaseSeconds persists the TTL through the settings seam. n must
// be >= 1 — a zero TTL would expire every lease before the first beat.
func (s *Store) SetJobLeaseSeconds(n int) error {
	if n < 1 {
		return fmt.Errorf("agentjob: job_lease_seconds must be >= 1, got %d", n)
	}
	return s.SetSetting(settingJobLeaseSeconds, strconv.Itoa(n))
}

// leaseRestartGrace is the post-restart grace window: a lease that has
// expired is still honoured for this long after lease_until passed. The
// owner may be restarting — a keeper beat that failed during a brief
// database or process outage leaves the lease looking dead while the
// round is still running — and during the window another worker's claim
// is refused and the lease still holds its group slot. Once the window
// has passed the lease is definitively dead and the job is claimable
// (the dead-claim takeover). Package variable so the tests disable it
// (set to 0) and expire a lease by hand.
var leaseRestartGrace = 30 * time.Second

// WorkerID returns this process's stable lease owner id:
// "<hostname>/<pid>/<random suffix>", cached for the process lifetime.
// The suffix separates two processes that reuse a pid — a restart, or a
// container whose pid namespace restarts numbering — so a lease stamped
// by the old process can never be read as held by the new one. Every
// stamp and every keeper beat from this process carries the same id.
var (
	workerIDOnce sync.Once
	workerIDVal  string
)

// WorkerID is safe for concurrent use; the once cache makes it cheap.
func WorkerID() string {
	workerIDOnce.Do(func() {
		host, err := os.Hostname()
		if err != nil || host == "" {
			host = "unknown"
		}
		suffix := make([]byte, 3)
		if _, err := rand.Read(suffix); err != nil {
			// crypto/rand does not fail on Linux; fall back to the clock
			// so the id is still distinct enough to stamp.
			nanos := uint64(time.Now().UnixNano())
			suffix = []byte{byte(nanos), byte(nanos >> 8), byte(nanos >> 16)}
		}
		workerIDVal = fmt.Sprintf("%s/%d/%s", host, os.Getpid(), hex.EncodeToString(suffix))
	})
	return workerIDVal
}

var (
	// ErrLeaseHeld means the job carries a live lease — or one still
	// inside the restart grace window — owned by another worker.
	ErrLeaseHeld = errors.New("agentjob: lease held by another worker")
	// ErrGroupFull means the job's group already has per_epic_parallel
	// live leases; the claim refused itself rather than race the cap.
	ErrGroupFull = errors.New("agentjob: group cap reached")
)

const (
	// leaseClaimLockKey is the cluster-wide advisory lock every claim
	// transaction holds (pg_advisory_xact_lock — released by the commit).
	// It serializes claims on every node so the cap recount and the
	// stamp cannot interleave. The migration lock is 7710001
	// (internal/jobdb); this is the claim path's own key.
	leaseClaimLockKey = int64(7710002)
	// leaseClaimTimeout bounds one claim transaction: the advisory-lock
	// wait plus the stamp. A claim is single-row work; ten seconds is
	// generous and still fails fast for a caller whose context is done.
	leaseClaimTimeout = 10 * time.Second
	// leaseBeatTimeout bounds one keeper beat.
	leaseBeatTimeout = 5 * time.Second
)

// ClaimLease claims job id in the database for this process: one
// transaction that takes the cluster advisory lock, re-counts the group's
// live leases against the cap (PerEpicParallel), locks the candidate row
// FOR UPDATE, and stamps lease_owner = WorkerID(), lease_until = now() +
// JobLeaseSeconds(). On success a keeper starts extending the lease every
// TTL/6 until ReleaseLease or a lost lease.
//
// The candidate must be ready, or claimed/running with its lease dead
// past the restart grace window (the dead-claim takeover, judged by lease
// expiry where the files path judges it by pid). A live lease owned by
// this process is re-stamped (idempotent — a retried claim keeps its
// job); one owned by another is ErrLeaseHeld. The returned Job is read
// inside the transaction; its State is the row's CURRENT state document —
// ClaimLease does not write one (see the package comment).
//
// The pool comes from PoolFor: in files mode (no JARVIS_PG_DSN) the
// claim fails with that error, which is the mode gate.
func (s *Store) ClaimLease(ctx context.Context, id string) (Job, time.Time, error) {
	return s.claimLeaseAs(ctx, id, WorkerID())
}

// claimLeaseAs is ClaimLease with the owner spelled out — the tests race
// several owners through one process (WorkerID is cached per process),
// and nothing in production passes a different owner.
func (s *Store) claimLeaseAs(ctx context.Context, id, owner string) (Job, time.Time, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return Job{}, time.Time{}, err
	}
	maxLive := s.PerEpicParallel()
	ttl := s.JobLeaseSeconds()

	ctx, cancel := context.WithTimeout(ctx, leaseClaimTimeout)
	defer cancel()

	tx, err := pool.Begin(ctx)
	if err != nil {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit

	// 1. One claim at a time, cluster-wide. The lock is held until the
	// commit below, so the cap recount in step 3 sees every stamp that
	// landed before this transaction started.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, leaseClaimLockKey); err != nil {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: advisory lock: %w", id, err)
	}

	// 2. The candidate row, locked, with the database's clock so the
	// liveness decision below never mixes clocks.
	var (
		specB, stateB []byte
		grp, status   string
		leaseOwner    *string
		leaseUntil    *time.Time
		dbNow         time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT spec, state, grp, status, lease_owner, lease_until, now()
		FROM jobs WHERE id = $1 FOR UPDATE`, id).
		Scan(&specB, &stateB, &grp, &status, &leaseOwner, &leaseUntil, &dbNow)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: job %s: %w", id, os.ErrNotExist)
	}
	if err != nil {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: load: %w", id, err)
	}
	job, err := scanJob(specB, stateB)
	if err != nil {
		return Job{}, time.Time{}, err
	}

	// 3. The lease decides claimability. A lease is live while
	// lease_until is in the future, or within the restart grace window
	// (the owner may still be beating after a restart or a blip).
	live := leaseUntil != nil && leaseUntil.After(dbNow.Add(-leaseRestartGrace))
	switch {
	case live && leaseOwner != nil && *leaseOwner == owner:
		// Our own live lease: fall through to the re-stamp.
	case live:
		return Job{}, time.Time{}, fmt.Errorf("agentjob: job %s: %w (owner %s until %s)",
			id, ErrLeaseHeld, *leaseOwner, leaseUntil.UTC().Format(time.RFC3339))
	default:
		// No lease, or dead past the grace window. The job must be in a
		// claimable status: a fresh claim is ready, a takeover is a
		// claimed/running job whose owner stopped beating.
		switch status {
		case Ready, Claimed, Running:
		default:
			return Job{}, time.Time{}, fmt.Errorf("agentjob: job %s is %q, not claimable", id, status)
		}
	}

	// 4. Re-count the group's live leases under the advisory lock: the
	// candidate is excluded (a re-stamp must not count against itself),
	// and liveness uses the same grace expression as step 3 — a lease
	// inside the window still holds its slot.
	var liveCount int
	err = tx.QueryRow(ctx, `
		SELECT count(*) FROM jobs
		WHERE grp = $1
		  AND lease_owner IS NOT NULL
		  AND lease_until > now() - make_interval(secs => $2::double precision)
		  AND id <> $3`, grp, leaseRestartGrace.Seconds(), id).Scan(&liveCount)
	if err != nil {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: cap recount: %w", id, err)
	}
	if liveCount >= maxLive {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: job %s: group %s: %w (%d live leases, cap %d)",
			id, grp, ErrGroupFull, liveCount, maxLive)
	}

	// 5. Stamp and commit — the lock releases with the transaction.
	var until time.Time
	err = tx.QueryRow(ctx, `
		UPDATE jobs
		SET lease_owner = $2,
		    lease_until = now() + make_interval(secs => $3::double precision),
		    version     = version + 1,
		    updated_at  = now()
		WHERE id = $1
		RETURNING lease_until`, id, owner, float64(ttl)).Scan(&until)
	if err != nil {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: stamp: %w", id, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: commit: %w", id, err)
	}

	// 6. Only our own leases get a keeper; a test racing fake owners
	// through claimLeaseAs must not start beating for them.
	if owner == WorkerID() {
		s.leaseKeeperFor().track(id)
	}
	return job, until, nil
}

// ReleaseLease clears this process's lease on job id — the round ended,
// however it ended. The lease columns go back to NULL; the state
// document is the caller's follow-up (the finish path settles
// done/failed through DualWrite, as in the files path). A lease this
// process does not own is left untouched and simply stops being kept;
// a database error keeps the lease tracked so the next beat retries.
func (s *Store) ReleaseLease(ctx context.Context, id string) error {
	pool, err := PoolFor(s)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, leaseBeatTimeout)
	defer cancel()
	_, err = pool.Exec(ctx, `
		UPDATE jobs
		SET lease_owner = NULL,
		    lease_until = NULL,
		    version     = version + 1,
		    updated_at  = now()
		WHERE id = $1 AND lease_owner = $2`, id, WorkerID())
	if err != nil {
		return fmt.Errorf("agentjob: release %s: %w", id, err)
	}
	s.leaseKeeperFor().untrack(id)
	return nil
}

// ---- Operator commands (card jobs-lease-cmds) ----
//
// The three functions below exist for the operational CLI, not for the
// round path: an operator taking ownership of a round that is already in
// flight (ClaimLeaseAs, mark-running --worker), draining a node that is
// going away (Leases, ReleaseLeaseAs), and re-running a claim by
// hand (db claim-as). They are the same transaction and the same columns
// the keeper uses — no second write path.

// ClaimLeaseAs is ClaimLease with the owner named explicitly. It runs the
// same advisory-lock transaction, the same cap recount and the same
// stamp; the only difference is who gets credited on the row.
//
// It is the operator's entry point (jarvis-jobs db claim-as, and
// mark-running --worker): the owner is a worker id the caller supplies,
// typically the id a stuck round printed, so a takeover is recorded
// against the worker that will actually beat the lease. A lease this
// owner already holds live is re-stamped (idempotent); one another worker
// holds live is ErrLeaseHeld.
//
// No keeper starts for a foreign owner: the beating stays with the
// process that claimed, and an operator stamping a lease for someone
// else's round does not silently become its heartbeat.
func (s *Store) ClaimLeaseAs(ctx context.Context, id, owner string) (Job, time.Time, error) {
	if strings.TrimSpace(owner) == "" {
		return Job{}, time.Time{}, fmt.Errorf("agentjob: claim %s: worker id is empty", id)
	}
	job, until, err := s.claimLeaseAs(ctx, id, owner)
	if err != nil || owner != WorkerID() {
		return job, until, err
	}
	// claimLeaseAs only tracks its own leases; spell it out so a future
	// change there cannot leave our own operator claim un-beaten.
	s.leaseKeeperFor().track(id)
	return job, until, nil
}

// LeaseInfo is one held lease as an operator sees it: which job, its
// status, who holds it, until when, and whether it is still live.
type LeaseInfo struct {
	ID     string    `json:"id"`
	Status string    `json:"status"`
	Owner  string    `json:"lease_owner"`
	Until  time.Time `json:"lease_until"`
	Live   bool      `json:"live"`
}

// Leases lists the jobs carrying a lease, soonest to expire first. An
// empty owner lists every worker's; a non-empty one lists that worker's
// alone. It is the read half of drain-node: what does this worker still
// hold, and is any of it still inside the restart grace window.
//
// Dead leases are included and marked Live=false — a node that died
// leaves its leases behind until the reaper takes them, and an operator
// draining that node needs to see them, not have them hidden.
func (s *Store) Leases(ctx context.Context, owner string) ([]LeaseInfo, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, leaseClaimTimeout)
	defer cancel()
	// An empty owner is the all-workers listing: the predicate drops out
	// rather than matching nothing, so `drain-node` with no --worker can
	// answer "who holds what" with the same query.
	where := "lease_owner IS NOT NULL"
	args := []any{leaseRestartGrace.Seconds()}
	if owner != "" {
		where = "lease_owner = $1"
		args = append([]any{owner}, args...)
	}
	rows, err := pool.Query(ctx, fmt.Sprintf(`
		SELECT id, status, lease_owner, lease_until,
		       lease_until IS NOT NULL
		         AND lease_until > now() - make_interval(secs => $%d::double precision)
		FROM jobs
		WHERE %s
		ORDER BY lease_until NULLS FIRST, id`, len(args), where), args...)
	if err != nil {
		return nil, fmt.Errorf("agentjob: leases %q: %w", owner, err)
	}
	defer rows.Close()
	var out []LeaseInfo
	for rows.Next() {
		var (
			l     LeaseInfo
			until *time.Time
		)
		if err := rows.Scan(&l.ID, &l.Status, &l.Owner, &until, &l.Live); err != nil {
			return nil, fmt.Errorf("agentjob: leases %s: scan: %w", owner, err)
		}
		if until != nil {
			l.Until = *until
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ReleaseLeaseAs clears the lease on job id held by owner, whatever
// process holds it. ReleaseLease only ever clears this process's own
// lease; this is the operator's (drain-node --release): a node is going
// away and its jobs must become claimable again now, not when the grace
// window and the reaper get to them.
//
// It writes nothing but the lease columns — the job's status is left as
// it is, so the job is claimable rather than silently re-queued — and
// records a stale_write-free bump of version like any other lease write.
// A job whose lease has already moved on (owner no longer matches) is
// reported as such rather than overwritten.
func (s *Store) ReleaseLeaseAs(ctx context.Context, id, owner string) error {
	pool, err := PoolFor(s)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, leaseBeatTimeout)
	defer cancel()
	tag, err := pool.Exec(ctx, `
		UPDATE jobs
		SET lease_owner = NULL,
		    lease_until = NULL,
		    version     = version + 1,
		    updated_at  = now()
		WHERE id = $1 AND lease_owner = $2`, id, owner)
	if err != nil {
		return fmt.Errorf("agentjob: release %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("agentjob: job %s: no lease held by %s", id, owner)
	}
	if owner == WorkerID() {
		s.leaseKeeperFor().untrack(id)
	}
	return nil
}

// leaseKeeper is the per-Store heartbeat: one goroutine while this
// process holds at least one lease, extending each held job's
// lease_until every TTL/6. It stops when the last lease is released or
// lost, and restarts on the next claim.
type leaseKeeper struct {
	s      *Store
	mu     sync.Mutex
	held   map[string]bool
	stopCh chan struct{}
	run    bool
}

// The registry is keyed by Store and never drops entries: a production
// store lives for the process lifetime, and deleting on stop raced a
// concurrent track (the store would get a second keeper while the first
// was still winding down). The `run` flag restarts the goroutine
// instead; a test's temp-dir store keeps at most one keeper.
var (
	keepersMu    sync.Mutex
	storeKeepers = map[*Store]*leaseKeeper{}
)

func (s *Store) leaseKeeperFor() *leaseKeeper {
	keepersMu.Lock()
	defer keepersMu.Unlock()
	k, ok := storeKeepers[s]
	if !ok {
		k = &leaseKeeper{s: s, held: map[string]bool{}}
		storeKeepers[s] = k
	}
	return k
}

// track records one lease and starts the goroutine if it is not running.
func (k *leaseKeeper) track(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.held[id] = true
	if !k.run {
		k.run = true
		k.stopCh = make(chan struct{})
		go k.runKeeper(k.stopCh)
	}
}

// untrack drops one lease; when the last one goes, the goroutine stops.
func (k *leaseKeeper) untrack(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.held, id)
	if len(k.held) == 0 && k.run {
		k.run = false
		close(k.stopCh)
	}
}

// heldCount reports how many leases the keeper is beating for (tests).
func (k *leaseKeeper) heldCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.held)
}

func (k *leaseKeeper) runKeeper(stopCh chan struct{}) {
	for {
		// The TTL is re-read every round: a settings change takes effect
		// without a restart, and the beat interval follows it (TTL/6).
		interval := time.Duration(k.s.JobLeaseSeconds()) * time.Second / 6
		if interval <= 0 {
			interval = time.Millisecond
		}
		timer := time.NewTimer(interval)
		select {
		case <-stopCh:
			timer.Stop()
			return
		case <-timer.C:
			timer.Stop()
			k.beat()
			if k.heldCount() == 0 {
				return
			}
		}
	}
}

// beat extends every held lease once. A lease the database says we no
// longer own (expired and taken, released elsewhere, or the row gone) is
// dropped — that is the "stopped when the lease is lost" path. A
// database error keeps it tracked and is logged to jobdb-errors.log:
// the lease expires on its own if the outage outlasts the TTL, and the
// next beat after recovery either resurrects it (owner still us) or
// drops it (owner gone).
func (k *leaseKeeper) beat() {
	pool, err := PoolFor(k.s)
	if err != nil {
		k.s.logDBError("", "lease-keeper-pool", err)
		return
	}
	k.mu.Lock()
	ids := make([]string, 0, len(k.held))
	for id := range k.held {
		ids = append(ids, id)
	}
	k.mu.Unlock()
	for _, id := range ids {
		lost, err := k.beatOne(pool, id)
		if err != nil {
			k.s.logDBError(id, "lease-beat", err)
			continue
		}
		if lost {
			k.untrack(id)
		}
	}
}

// beatOne extends one lease: lease_until only — version and updated_at
// stay put, the heartbeat is not job activity. RowsAffected 0 means the
// lease is no longer ours to extend.
func (k *leaseKeeper) beatOne(pool *pgxpool.Pool, id string) (lost bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), leaseBeatTimeout)
	defer cancel()
	tag, err := pool.Exec(ctx, `
		UPDATE jobs
		SET lease_until = now() + make_interval(secs => $1::double precision)
		WHERE id = $2 AND lease_owner = $3`,
		float64(k.s.JobLeaseSeconds()), id, WorkerID())
	if err != nil {
		return false, fmt.Errorf("agentjob: lease beat %s: %w", id, err)
	}
	return tag.RowsAffected() == 0, nil
}
