// Job leases, claims, the reaper and fencing (card pgq-14) — the db and
// dbonly modes' claim/recover rules. files and dual keep the flock + PID
// rules unchanged (store.go Claim/recover route here only when readsDB()).
//
// The shape, from the card:
//
//   - A claim takes a lease: lease_owner = the worker's id, lease_until =
//     now + job_lease_seconds (default 180, range 60..1800, store setting).
//     One lease keeper goroutine per Store renews every held job every
//     TTL/6 and keeps this worker's `workers` row fresh.
//   - Recovery is the reaper: in-flight jobs whose lease expired go back to
//     ready through the update seam with a lease_expired event — no PID or
//     loop.lock checks (the container-PID blind spot this fixes). Claims
//     with no lease at all (pre-switch) are left alone.
//   - Fencing: a write from a round whose lease the keeper sees go to
//     another worker is refused (ErrLeaseLost) and recorded as a
//     stale_write event — the database is the truth, and the truth says
//     this worker no longer holds the job.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// settingJobLease is the job lease length in seconds (60..1800).
const settingJobLease = "job_lease_seconds"

// DefaultJobLeaseSeconds is the lease length when the setting is missing
// or unreadable: three minutes — long enough for a heartbeat loss or a
// slow DB blip not to end a round, short enough that a dead worker's job
// is back in the queue quickly.
const DefaultJobLeaseSeconds = 180

// The lease length's valid range. SetJobLeaseSeconds refuses anything
// outside it; JobLeaseSeconds falls back to the default on anything
// outside it, so a hand-edited setting can never wedge the queue.
const (
	JobLeaseMinSeconds = 60
	JobLeaseMaxSeconds = 1800
)

// claimAdvisoryKey serialises claims across every worker: each claim takes
// this transaction-level advisory lock before the job's row lock, so the
// group in-flight re-count and the cap check see a consistent queue.
const claimAdvisoryKey int64 = 7710002

// ErrGroupAtCap is the claim's group answer: the job's group already has
// per_epic_parallel jobs in flight, so this claim would break the cap. The
// caller re-picks another job (the picker's cap is a snapshot; the claim is
// the truth).
var ErrGroupAtCap = errors.New("agentjob: group is at its parallel cap")

// ErrLeaseLost is the fencing answer (card pgq-14): the write came from a
// round whose lease this store's keeper saw go to another worker (or back
// to the queue). The row is not written; the attempt is recorded as a
// stale_write event.
var ErrLeaseLost = errors.New("agentjob: lease lost — write refused")

// Test overrides (the card: "tests set a 1s TTL and turn off the postmaster
// grace through a package var"). leaseTTLOverride, when > 0, is the lease
// length in seconds instead of the setting — the setting's 60..1800 range
// cannot express the 1s a test needs. leaseReapGrace, when false, drops
// the reaper's postmaster-start grace (a test schema's database may have
// just started; the grace exists so a restarted server does not instantly
// reap every live lease).
var (
	leaseTTLOverride int
	leaseReapGrace   = true
)

// nodeName is JARVIS_NODE, or "box" — the machine's name in a worker id.
func nodeName() string {
	if n := os.Getenv("JARVIS_NODE"); n != "" {
		return n
	}
	return "box"
}

// Node is this machine's node name (JARVIS_NODE, else "box") — the same
// name a worker id carries and the affinity a node's picker answers to
// (card pgq-18: the dispatch keys it listens on are "<pool>.<node>").
func Node() string { return nodeName() }

// WorkerID is this process's worker id: JARVIS_WORKER_ID when set (the
// Runner sets it for itself — box/local/1, box/cloud/<n> — and passes it
// into the round's env), else <JARVIS_NODE|box>/<binary>/<pid>.
func (s *Store) WorkerID() string {
	if w := os.Getenv("JARVIS_WORKER_ID"); w != "" {
		return w
	}
	bin := filepath.Base(os.Args[0])
	if bin == "" || bin == "." {
		bin = "agent"
	}
	return nodeName() + "/" + bin + "/" + strconv.Itoa(os.Getpid())
}

// setWorkerID derives this round's worker id (<node>/<lane>/<worker>,
// box/local/1 for the single-worker lane, box/cloud/<n> for the cloud
// lane), sets JARVIS_WORKER_ID so WorkerID() and Actor() answer it, and
// returns it. An id already in the environment wins: a launcher that named
// this worker (scripts/agent-cloud) knows better than a default.
func (r *Runner) setWorkerID() string {
	if w := os.Getenv("JARVIS_WORKER_ID"); w != "" {
		return w
	}
	lane := r.Lane
	if lane == "" {
		lane = "local"
	}
	n := r.Worker
	if n < 1 {
		n = 1
	}
	w := nodeName() + "/" + lane + "/" + strconv.Itoa(n)
	_ = os.Setenv("JARVIS_WORKER_ID", w)
	return w
}

// JobLeaseSeconds is the lease length in seconds: the setting when it is
// readable and inside 60..1800, the default otherwise.
func (s *Store) JobLeaseSeconds() int {
	if leaseTTLOverride > 0 {
		return leaseTTLOverride
	}
	b, err := s.getSetting(settingJobLease)
	if err != nil || b == nil {
		return DefaultJobLeaseSeconds
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil || n < JobLeaseMinSeconds || n > JobLeaseMaxSeconds {
		return DefaultJobLeaseSeconds
	}
	return n
}

// SetJobLeaseSeconds persists the lease length; the range is the store's,
// not a suggestion.
func (s *Store) SetJobLeaseSeconds(n int) error {
	if n < JobLeaseMinSeconds || n > JobLeaseMaxSeconds {
		return fmt.Errorf("agentjob: job_lease_seconds must be %d..%d, got %d",
			JobLeaseMinSeconds, JobLeaseMaxSeconds, n)
	}
	return s.putSetting(settingJobLease, n)
}

// claimDB is the claim transaction for the db modes (card pgq-14), one
// transaction doing everything the files mode's flock+update did — plus
// the lease:
//
//  1. pg_advisory_xact_lock — every claim in the store serialises here, so
//     the group re-count in step 3 sees a consistent queue.
//  2. SELECT ... FOR UPDATE on the job's row, then the ready check: ready,
//     or in-flight with an EXPIRED lease (the reaper may not have run yet —
//     a claim may take one over). In-flight with no lease at all is a
//     pre-switch claim: left alone, refused.
//  3. The group re-count: at per_epic_parallel in flight, the claim is
//     refused with ErrGroupAtCap and the caller re-picks.
//  4. UPDATE: the claimed state + lease_owner = worker, lease_until =
//     now() + TTL.
//  5. The `claimed` event {worker, via}, then the served clock.
//
// as names the worker to claim as ("" = this process's WorkerID); via names
// the caller in the event ("runner", "loop", "tool"); pid is the PID the
// state records (0 for loop claims and ClaimAs); keeper starts the lease
// keeper and holds the id — true for real claims, false for ClaimAs, whose
// claim must NOT be kept alive.
func (s *Store) claimDB(id, round, driver string, worker, pid int, as, via string, keeper bool) (Job, error) {
	// Settings resolve BEFORE Begin (the createDB/updateDB rule: a pool
	// query inside the transaction would ask for a second connection while
	// holding one and the row lock).
	ttl := s.JobLeaseSeconds()
	capN := s.PerEpicParallel()
	defAff := s.DefaultAffinity()
	workerID := as
	if workerID == "" {
		workerID = s.WorkerID()
	}
	// The lane the job's state names ("" for a first claim) — read here so
	// the event can carry it, as the files mode's Claim does.
	lane := ""
	if j, err := s.Get(id); err == nil {
		lane = j.Lane
	}

	pool, err := s.db()
	if err != nil {
		return Job{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return Job{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, claimAdvisoryKey); err != nil {
		return Job{}, fmt.Errorf("agentjob: claim lock: %w", err)
	}
	var specB, stateB []byte
	var leaseOwner pgtype.Text
	var leaseUntil pgtype.Timestamptz
	err = tx.QueryRow(ctx,
		`SELECT spec, state, lease_owner, lease_until FROM jobs WHERE id = $1 FOR UPDATE`, id).
		Scan(&specB, &stateB, &leaseOwner, &leaseUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, os.ErrNotExist)
	}
	if err != nil {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, err)
	}
	j, err := scanJob(specB, stateB)
	if err != nil {
		return Job{}, err
	}

	// The ready check. An in-flight job with a lease that has passed is
	// reclaimable: the keeper's renewal missed (its worker died) and the
	// reaper has not run yet. One with no lease is pre-switch: untouched.
	switch {
	case j.Status == Ready:
	case (j.Status == Claimed || j.Status == Running || j.Status == Paused) &&
		leaseOwner.Valid && leaseUntil.Valid && leaseUntil.Time.Before(time.Now()):
	default:
		return Job{}, fmt.Errorf("agentjob: job %s is %s, not ready", id, j.Status)
	}

	// The group re-count, under the claim lock: two pickers can hand out
	// the same group's last slot; the second claim finds the group at cap.
	var inflight int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE grp = $1 AND status IN ('claimed','running')`,
		j.Group()).Scan(&inflight); err != nil {
		return j, fmt.Errorf("agentjob: job %s: group count: %w", id, err)
	}
	if inflight >= capN {
		return j, ErrGroupAtCap
	}

	before := j.State
	j.State = State{Status: Claimed, RanWith: driver, Round: round, PID: pid,
		ClaimedAt: time.Now().UTC().Format(time.RFC3339), Worker: worker}
	newSpec, err := json.Marshal(j.Spec)
	if err != nil {
		return j, err
	}
	newState, err := json.Marshal(j.State)
	if err != nil {
		return j, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE jobs
		SET spec = $2, state = $3,
		    lease_owner = $4,
		    lease_until = now() + make_interval(secs => $5),
		    version = version + 1, updated_at = now()
		WHERE id = $1`, id, newSpec, newState, workerID, ttl); err != nil {
		return j, fmt.Errorf("agentjob: job %s: %w", id, err)
	}
	if err := jobdb.AppendEvent(ctx, tx, jobdb.EventRow{
		JobID: id, Event: EventClaimed,
		FromStatus: before.Status, ToStatus: j.Status,
		Actor: workerID,
		Detail: capDetail(map[string]any{
			"worker": workerID, "via": via, "round": round, "lane": lane,
		}),
	}); err != nil {
		return j, err
	}
	row := jobdb.JobRow{
		ID: id, Spec: newSpec, State: newState,
		Pool: PoolFor(j.Spec), Grp: j.Spec.Group(),
		Affinity: AffinityFor(j.Spec, defAff),
	}
	if err := s.outboxRules(ctx, tx, row, &before, j.State, Event{Kind: EventClaimed}, before.Status); err != nil {
		return j, err
	}
	if err := tx.Commit(ctx); err != nil {
		return j, err
	}
	committed = true
	// The file mirror follows the commit (db mode only). Its failures are
	// logged, never returned: the row is the truth.
	s.mirrorFiles(id)
	if keeper {
		s.startKeeper(id)
	}
	// Round-robin clock (plan pq-2): record the group's last claim time.
	// A failure is not fatal — the claim stands, the group's turn simply
	// stays where it was.
	_ = s.markServed(j, time.Now().UTC())
	return j, nil
}

// ClaimAs claims a job as the given worker id WITHOUT starting the lease
// keeper (card pgq-14): the test tool for pgq-20's two-worker races and
// cap tests — the claim stands on its lease alone, and expires like any
// other when nothing renews it. db modes only.
func (s *Store) ClaimAs(worker, id string) (Job, error) {
	if !s.readsDB() {
		return Job{}, fmt.Errorf("agentjob: claim-as needs the db or dbonly backend (mode %q)", s.Mode())
	}
	if worker == "" {
		return Job{}, fmt.Errorf("agentjob: claim-as: empty worker id")
	}
	return s.claimDB(id, "", "", 0, 0, worker, "tool", false)
}

// MarkStandinLease gives a job the stand-in round's lease (card pgq-14,
// mark-running): lease_owner "standin:<user>", lease_until six hours out,
// and NO keeper — the stand-in is a script or a hand, not a worker, and its
// lease only has to outlive the scripted round. db modes only; a no-op in
// files and dual, which have no lease columns to set.
func (s *Store) MarkStandinLease(id string) error {
	if !s.readsDB() {
		return nil
	}
	owner := "standin:?"
	if u, err := user.Current(); err == nil && u.Username != "" {
		owner = "standin:" + u.Username
	}
	pool, err := s.db()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	if _, err := pool.Exec(ctx, `
		UPDATE jobs SET lease_owner = $2, lease_until = now() + interval '6 hours'
		WHERE id = $1`, id, owner); err != nil {
		return fmt.Errorf("agentjob: job %s: %w", id, err)
	}
	return nil
}

// DrainNode requeues every in-flight job leased to the given node (card
// pgq-14, `jarvis-jobs drain-node <node>`): the machine is going away and
// its rounds die with it, so every job whose lease_owner starts "<node>/"
// goes back to ready with a node_drained event and its lease cleared. The
// requeued ids come back for the CLI to print. Only in-flight jobs are
// touched: the lease columns outlive a finished job, and requeueing a done
// job would be wrong. db modes only.
func (s *Store) DrainNode(node string) ([]string, error) {
	if !s.readsDB() {
		return nil, fmt.Errorf("agentjob: drain-node needs the db or dbonly backend (mode %q)", s.Mode())
	}
	if node == "" {
		return nil, fmt.Errorf("agentjob: drain-node: empty node")
	}
	pool, err := s.db()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	rows, err := pool.Query(ctx, `
		SELECT id FROM jobs
		WHERE lease_owner LIKE $1 AND status IN ('claimed','running','paused')
		ORDER BY created_at`, node+"/%")
	if err != nil {
		cancel()
		return nil, fmt.Errorf("agentjob: drain-node: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	cancel()

	drained := []string{}
	for _, id := range ids {
		if _, err := s.update(id, Event{Kind: EventNodeDrained, Detail: map[string]any{"node": node}},
			func(j *Job) error {
				j.State = State{Status: Ready}
				return nil
			}); err != nil {
			return drained, err
		}
		ctx2, cancel2 := context.WithTimeout(context.Background(), dbTxTimeout)
		_, err := pool.Exec(ctx2,
			`UPDATE jobs SET lease_owner = NULL, lease_until = NULL WHERE id = $1 AND status = 'ready'`, id)
		cancel2()
		if err != nil {
			return drained, fmt.Errorf("agentjob: job %s: %w", id, err)
		}
		drained = append(drained, id)
	}
	return drained, nil
}

// reapDB is recover's database form (card pgq-14): in-flight jobs whose
// lease expired go back to ready, with a lease_expired event carrying the
// dead owner and the deadline it missed. No PID or loop.lock checks — the
// lease is the liveness proof, and loopd's container has no business
// judging the host's PIDs anyway. Claims with no lease (pre-switch) are
// left alone. The postmaster-start grace keeps a freshly restarted server
// from instantly reaping every live lease; tests turn it off.
func (s *Store) reapDB(only func(Job) bool) error {
	pool, err := s.db()
	if err != nil {
		return err
	}
	q := `
		SELECT id, lease_owner, lease_until FROM jobs
		WHERE status IN ('claimed','running','paused')
		  AND lease_owner IS NOT NULL
		  AND lease_until < now()`
	var args []any
	if leaseReapGrace {
		q += ` AND now() - pg_postmaster_start_time() > make_interval(secs => $1)`
		args = append(args, s.JobLeaseSeconds())
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	rows, err := pool.Query(ctx, q, args...)
	if err != nil {
		cancel()
		return err
	}
	type expired struct {
		id    string
		owner string
		until string
	}
	var list []expired
	for rows.Next() {
		var e expired
		var owner pgtype.Text
		var until pgtype.Timestamptz
		if err := rows.Scan(&e.id, &owner, &until); err != nil {
			rows.Close()
			cancel()
			return err
		}
		e.owner = owner.String
		if until.Valid {
			e.until = until.Time.UTC().Format(time.RFC3339)
		}
		list = append(list, e)
	}
	rows.Close()
	cancel()

	for _, e := range list {
		if only != nil {
			j, err := s.Get(e.id)
			if err != nil {
				continue // gone between the reaper's read and here
			}
			if !only(j) {
				continue
			}
		}
		// Back to ready through the update seam — the event, the outbox
		// doorbell and the file mirror all follow, exactly as any other
		// status change does.
		if _, err := s.update(e.id, Event{Kind: EventLeaseExpired, Detail: map[string]any{
			"owner": e.owner, "lease_until": e.until,
		}}, func(j *Job) error {
			j.State = State{Status: Ready}
			return nil
		}); err != nil {
			return err
		}
		// The job is back in the queue leaseless: the next claim takes a
		// fresh lease, and LocalRunning/DrainNode stop seeing this row.
		ctx2, cancel2 := context.WithTimeout(context.Background(), dbTxTimeout)
		_, err := pool.Exec(ctx2,
			`UPDATE jobs SET lease_owner = NULL, lease_until = NULL WHERE id = $1 AND status = 'ready'`, e.id)
		cancel2()
		if err != nil {
			return fmt.Errorf("agentjob: job %s: %w", e.id, err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// The lease keeper: one goroutine per Store, started at the first claim.

// leaseKeeper renews this store's held leases and keeps the worker's
// `workers` row fresh. ids is the set of job ids this store claims to own;
// a miss on renewal decides the job's fate (beat below).
type leaseKeeper struct {
	s    *Store
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	ids  map[string]bool
}

// startKeeper starts the keeper on first use and holds id. Every claim
// with a keeper goes through here; the goroutine starts once per Store.
func (s *Store) startKeeper(id string) {
	if !s.readsDB() {
		return
	}
	s.keeperMu.Lock()
	k := s.keeper
	if k == nil {
		k = &leaseKeeper{s: s, stop: make(chan struct{}), done: make(chan struct{}), ids: map[string]bool{}}
		s.keeper = k
		// Heartbeat every TTL/6 (the card): a worker that misses three
		// beats has lost the lease; three misses fit inside one TTL.
		interval := time.Duration(s.JobLeaseSeconds()) * time.Second / 6
		if interval <= 0 {
			interval = 100 * time.Millisecond
		}
		go k.run(interval)
	}
	s.keeperMu.Unlock()
	k.mu.Lock()
	k.ids[id] = true
	k.mu.Unlock()
}

// stopKeeper stops the keeper and waits for its beat to finish, so Close
// never leaves a goroutine touching a closed pool.
func (s *Store) stopKeeper() {
	s.keeperMu.Lock()
	k := s.keeper
	s.keeper = nil
	s.keeperMu.Unlock()
	if k == nil {
		return
	}
	close(k.stop)
	<-k.done
}

// keeperHolds reports whether this store's keeper still holds id — the
// fencing check in updateDB asks exactly this.
func (s *Store) keeperHolds(id string) bool {
	s.keeperMu.Lock()
	k := s.keeper
	s.keeperMu.Unlock()
	if k == nil {
		return false
	}
	k.mu.Lock()
	held := k.ids[id]
	k.mu.Unlock()
	return held
}

func (k *leaseKeeper) run(interval time.Duration) {
	defer close(k.done)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-k.stop:
			return
		case <-t.C:
			k.beat()
		}
	}
}

// beat is one heartbeat (card pgq-14):
//
//  1. Renew every held job still leased to this worker and still in
//     flight: UPDATE ... lease_until = now() + TTL ... RETURNING id.
//  2. Upsert this worker's `workers` row: last_seen, job_id, info.
//  3. For each id the renewal missed, re-read the job: another worker owns
//     its lease, or it is back to ready — the keeper's job is lost, and
//     OnLeaseLost(id) says so (the Runner kills the round it owns).
//     Anything else (yielded, finished, stopped) drops the id silently.
//
// A lease-loss id stays in the held set on purpose: the round it kills may
// still write (a late finish), and the fencing check in updateDB is armed
// only while the keeper holds the id.
func (k *leaseKeeper) beat() {
	s := k.s
	me := s.WorkerID()
	k.mu.Lock()
	ids := make([]string, 0, len(k.ids))
	for id := range k.ids {
		ids = append(ids, id)
	}
	k.mu.Unlock()

	pool, err := s.db()
	if err != nil {
		return // already logged by db()
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()

	var held []string
	if len(ids) > 0 {
		ttl := s.JobLeaseSeconds()
		rows, err := pool.Query(ctx, `
			UPDATE jobs SET lease_until = now() + make_interval(secs => $2)
			WHERE id = ANY($1) AND lease_owner = $3
			  AND status IN ('claimed','running','paused')
			RETURNING id`, ids, ttl, me)
		if err != nil {
			s.dbError("", "lease renew", err)
		} else {
			kept := map[string]bool{}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err == nil {
					kept[id] = true
					held = append(held, id)
				}
			}
			rows.Close()
			for _, id := range ids {
				if kept[id] {
					continue
				}
				// The renewal missed: re-read and decide (step 3).
				var owner pgtype.Text
				var status string
				err := pool.QueryRow(ctx, `SELECT lease_owner, status FROM jobs WHERE id = $1`, id).
					Scan(&owner, &status)
				switch {
				case errors.Is(err, pgx.ErrNoRows):
					k.drop(id) // the job is gone
				case err != nil:
					s.dbError(id, "lease re-read", err) // keep held; next beat retries
				case status == Ready:
					s.OnLeaseLost(id)
				case owner.Valid && owner.String != "" && owner.String != me:
					s.OnLeaseLost(id)
				default:
					k.drop(id) // yielded, finished, stopped
				}
			}
		}
	}
	s.touchWorker(me, soleHeld(held))
}

func (k *leaseKeeper) drop(id string) {
	k.mu.Lock()
	delete(k.ids, id)
	k.mu.Unlock()
}

// soleHeld is the one job this worker holds, for the workers row's job_id
// ("", when it holds none or several — the column is a hint, not a lock).
func soleHeld(ids []string) string {
	if len(ids) == 1 {
		return ids[0]
	}
	return ""
}

// touchWorker upserts this worker's `workers` row (card pgq-14): last_seen,
// the job it holds, and info {version, pid}. The worker id's shape is
// <node>/<lane-or-pool>/<n> (the schema's comment), so node and pool come
// out of its first two segments.
func (s *Store) touchWorker(workerID, jobID string) {
	if !s.readsDB() {
		return
	}
	pool, err := s.db()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	node, lane := workerID, ""
	if i := strings.Index(node, "/"); i > 0 {
		node, lane = node[:i], node[i+1:]
		if j := strings.Index(lane, "/"); j > 0 {
			lane = lane[:j]
		}
	}
	infoB, err := json.Marshal(map[string]any{"version": buildVersion(), "pid": os.Getpid()})
	if err != nil {
		infoB = []byte("{}")
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO workers (worker_id, node, pool, info, job_id)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''))
		ON CONFLICT (worker_id) DO UPDATE SET
			last_seen = now(), info = EXCLUDED.info, job_id = EXCLUDED.job_id`,
		workerID, node, lane, infoB, jobID)
	if err != nil {
		s.dbError("", "workers upsert", err)
	}
}

// buildVersion is this binary's build stamp (the vcs.revision), read once.
var buildVersion = sync.OnceValue(func() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return bi.Main.Version
})

// ---------------------------------------------------------------------------
// Lease-loss callbacks: the keeper says a job's lease is gone; the round
// that owns it (registered by the Runner) kills itself.

// SetOnLeaseLost registers fn to run when the lease keeper finds this
// job's lease is no longer ours (card pgq-14, OnLeaseLost). fn is the
// round's own kill path — the Runner registers one that kills the driver
// child and leaves the job's status alone: whoever holds the lease now
// owns the job, and a late finish must not write over it. A nil fn
// unregisters.
func (s *Store) SetOnLeaseLost(id string, fn func()) {
	s.lostMu.Lock()
	defer s.lostMu.Unlock()
	if s.lostFns == nil {
		s.lostFns = map[string]func(){}
	}
	if fn == nil {
		delete(s.lostFns, id)
		return
	}
	s.lostFns[id] = fn
}

// OnLeaseLost runs the callback registered for id, if any. The keeper
// calls it when a renewal miss says the lease went to another worker or the
// job came back to ready.
func (s *Store) OnLeaseLost(id string) {
	s.lostMu.Lock()
	fn := s.lostFns[id]
	s.lostMu.Unlock()
	if fn != nil {
		fn()
	}
}

// writeStaleWrite records a refused write (card pgq-14, fencing): the
// attempted status and summary, in its OWN transaction — the refused
// write's transaction is already rolled back, and the ledger must outlive
// it.
func (s *Store) writeStaleWrite(id, from string, attempted State) {
	pool, err := s.db()
	if err != nil {
		s.dbError(id, "stale_write", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		s.dbError(id, "stale_write", err)
		return
	}
	if err := jobdb.AppendEvent(ctx, tx, jobdb.EventRow{
		JobID: id, Event: EventStaleWrite,
		FromStatus: from, ToStatus: attempted.Status,
		Actor: Actor(),
		Detail: capDetail(map[string]any{
			"status":  attempted.Status,
			"summary": attempted.Summary,
		}),
	}); err != nil {
		_ = tx.Rollback(context.Background())
		s.dbError(id, "stale_write", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.dbError(id, "stale_write", err)
	}
}
