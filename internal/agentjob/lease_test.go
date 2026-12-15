// lease_test.go — the lease claim, the keeper and the TTL setting
// (card jobdb-lease-claim). The DB-backed tests run against a fresh
// schema per test (jobdbtest) and skip without JARVIS_TEST_PG_DSN: run
// them with scripts/test-pg or set the variable by hand.
//
// They run at a 1 s TTL with the restart grace window disabled through
// the package variable, so a lease can be expired by hand and the keeper
// proves itself in seconds. Concurrent claims go through claimLeaseAs
// with distinct fake owners: WorkerID is cached per process, so racing
// the public ClaimLease would race the SAME owner — and re-stamping your
// own live lease is allowed, which would hide the very bug these tests
// exist for.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// ---- WorkerID and the TTL setting: no database needed ----

func TestLeaseWorkerID(t *testing.T) {
	id := WorkerID()
	if id == "" {
		t.Fatal("WorkerID is empty")
	}
	if id != WorkerID() {
		t.Fatalf("WorkerID not stable: %q then %q", id, WorkerID())
	}
	// <hostname>/<pid>/<suffix>: three slash-separated parts, the middle
	// one is this process's pid.
	parts := splitSlash3(id)
	if len(parts) != 3 {
		t.Fatalf("WorkerID %q is not <host>/<pid>/<suffix>", id)
	}
	if parts[1] != fmt.Sprint(os.Getpid()) {
		t.Fatalf("WorkerID %q carries pid %q, want %d", id, parts[1], os.Getpid())
	}
	if parts[2] == "" {
		t.Fatalf("WorkerID %q has an empty random suffix", id)
	}
}

func splitSlash3(s string) []string {
	out := []string{}
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func TestLeaseSettingSeconds(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if got := s.JobLeaseSeconds(); got != DefaultJobLeaseSeconds {
		t.Fatalf("unset job_lease_seconds = %d, want default %d", got, DefaultJobLeaseSeconds)
	}
	if err := s.SetJobLeaseSeconds(45); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got := s.JobLeaseSeconds(); got != 45 {
		t.Fatalf("job_lease_seconds = %d, want 45", got)
	}
	if err := s.SetJobLeaseSeconds(0); err == nil {
		t.Fatal("SetJobLeaseSeconds(0) accepted")
	}
	// A corrupt setting file falls back to the default — the TTL is a
	// preference, never a wedge.
	bad := filepath.Join(dir, "settings", settingJobLeaseSeconds+".json")
	if err := os.WriteFile(bad, []byte("not-json"), 0o644); err != nil {
		t.Fatalf("write corrupt setting: %v", err)
	}
	if got := s.JobLeaseSeconds(); got != DefaultJobLeaseSeconds {
		t.Fatalf("corrupt job_lease_seconds = %d, want default %d", got, DefaultJobLeaseSeconds)
	}
}

// ---- DB-backed tests ----

// leaseSetup returns a store on a fresh migrated schema with the restart
// grace window disabled (a hand-expired lease is claimable at once) and
// the package-level keeper registry drained when the test ends.
func leaseSetup(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	_, dsn := jobdbtest.NewFor(t)
	t.Setenv("JARVIS_PG_DSN", dsn)

	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	pool, err := PoolFor(s)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}

	old := leaseRestartGrace
	leaseRestartGrace = 0
	t.Cleanup(func() { leaseRestartGrace = old })

	// Stop the keeper before jobdbtest's schema-drop cleanup runs (cleanups
	// are LIFO, and this one is registered after NewFor's).
	t.Cleanup(func() {
		k := s.leaseKeeperFor()
		k.mu.Lock()
		ids := make([]string, 0, len(k.held))
		for id := range k.held {
			ids = append(ids, id)
		}
		k.mu.Unlock()
		for _, id := range ids {
			k.untrack(id)
		}
	})
	return s, pool
}

// leaseSeed writes one job row (ready unless status says otherwise).
func leaseSeed(t *testing.T, pool *pgxpool.Pool, id, epic, status string) {
	t.Helper()
	// No Owner: the empty-owner fallback (DefaultOwner) is not what this
	// card tests, and spelling it out here would add a facts-drift hit.
	sp := Spec{ID: id, Title: "lease test " + id, Class: ClassBuild, Priority: 10,
		CreatedAt: time.Now().UTC(), Epic: epic}
	st := State{Status: status}
	specB, err := json.Marshal(sp)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	stateB, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	row := jobdb.JobRow{ID: id, Spec: specB, State: stateB,
		Pool: "default", Grp: sp.Group(), Affinity: "box"}
	if err := jobdb.UpsertJob(context.Background(), pool, row); err != nil {
		t.Fatalf("upsert %s: %v", id, err)
	}
}

// leaseRow reads the lease columns of one job.
func leaseRow(t *testing.T, pool *pgxpool.Pool, id string) (owner *string, until *time.Time) {
	t.Helper()
	err := pool.QueryRow(context.Background(),
		`SELECT lease_owner, lease_until FROM jobs WHERE id = $1`, id).
		Scan(&owner, &until)
	if err != nil {
		t.Fatalf("read lease of %s: %v", id, err)
	}
	return owner, until
}

// leaseExpire pushes a job's lease_until into the past by hand.
func leaseExpire(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`UPDATE jobs SET lease_until = now() - make_interval(secs => 5) WHERE id = $1`, id)
	if err != nil {
		t.Fatalf("expire %s: %v", id, err)
	}
}

func TestLeaseMissingJob(t *testing.T) {
	s, _ := leaseSetup(t)
	_, _, err := s.claimLeaseAs(context.Background(), "no-such-job", "w/1/aa")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("claim of missing job: %v, want os.ErrNotExist", err)
	}
}

func TestLeaseNotClaimableStatus(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "lease-done", "leasegrp-nc", Done)
	_, _, err := s.claimLeaseAs(context.Background(), "lease-done", "w/1/aa")
	if err == nil || errors.Is(err, ErrLeaseHeld) || errors.Is(err, ErrGroupFull) {
		t.Fatalf("claim of a done job: %v, want a not-claimable error", err)
	}
}

// TestLeaseConcurrentClaims: six workers race one ready job through the
// claim transaction; exactly one may win. Without the advisory lock and
// the FOR UPDATE row lock they would all stamp and the job would run
// six times.
func TestLeaseConcurrentClaims(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "lease-race", "leasegrp-race", Ready)

	const n = 6
	owners := make([]string, n)
	for i := range owners {
		owners[i] = fmt.Sprintf("worker-%d/%d/race", i, os.Getpid())
	}
	errs := make(chan error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, _, err := s.claimLeaseAs(context.Background(), "lease-race", owners[i])
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)

	winners := 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, ErrLeaseHeld):
		default:
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d winners out of %d, want exactly 1", winners, n)
	}
	owner, _ := leaseRow(t, pool, "lease-race")
	if owner == nil {
		t.Fatal("winner left no lease_owner on the row")
	}
}

// TestLeaseKeeperExtends: at a 1 s TTL the keeper must push lease_until
// forward for as long as the lease is held — past the original expiry,
// so a claim by another owner is refused — and stop when it is released.
func TestLeaseKeeperExtends(t *testing.T) {
	s, pool := leaseSetup(t)
	if err := s.SetJobLeaseSeconds(1); err != nil {
		t.Fatalf("set ttl: %v", err)
	}
	leaseSeed(t, pool, "lease-keep", "leasegrp-keep", Ready)

	job, until, err := s.ClaimLease(context.Background(), "lease-keep")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if job.ID != "lease-keep" {
		t.Fatalf("claimed job = %q", job.ID)
	}
	if k := s.leaseKeeperFor(); k.heldCount() != 1 {
		t.Fatalf("keeper holds %d leases after claim, want 1", k.heldCount())
	}
	first := until

	// Sleep past the original expiry (TTL 1 s) plus margin: the keeper
	// beats every TTL/6 (~166 ms), so lease_until must have moved.
	time.Sleep(3 * time.Second)
	owner, second := leaseRow(t, pool, "lease-keep")
	if owner == nil || *owner != WorkerID() {
		t.Fatalf("lease_owner = %v after 3 s, want %s", owner, WorkerID())
	}
	if second == nil || !second.After(first.Add(500*time.Millisecond)) {
		t.Fatalf("lease_until did not advance: first %v, then %v", first, second)
	}
	// The kept lease is still live: another owner may not claim it.
	if _, _, err := s.claimLeaseAs(context.Background(), "lease-keep", "other/1/aa"); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("claim against a kept lease: %v, want ErrLeaseHeld", err)
	}

	// Release clears the lease and stops the keeper; the job (its state
	// document untouched, still ready) is claimable again.
	if err := s.ReleaseLease(context.Background(), "lease-keep"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if owner, until := leaseRow(t, pool, "lease-keep"); owner != nil || until != nil {
		t.Fatalf("lease columns after release: %v / %v, want NULL / NULL", owner, until)
	}
	if k := s.leaseKeeperFor(); k.heldCount() != 0 {
		t.Fatalf("keeper still holds %d leases after release", k.heldCount())
	}
	if _, _, err := s.claimLeaseAs(context.Background(), "lease-keep", "other/2/bb"); err != nil {
		t.Fatalf("re-claim after release: %v", err)
	}
}

// TestLeaseExpiredClaim: a lease dead past the grace window is
// claimable by another worker (the dead-claim takeover); inside the
// window it is not (the owner may still be restarting and beating).
func TestLeaseExpiredClaim(t *testing.T) {
	s, pool := leaseSetup(t)
	leaseSeed(t, pool, "lease-exp", "leasegrp-exp", Ready)

	if _, _, err := s.claimLeaseAs(context.Background(), "lease-exp", "dead/1/aa"); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	leaseExpire(t, pool, "lease-exp")
	// Grace is 0 in this test: the expired lease is dead, the job is
	// ready, so another worker takes it over.
	if _, until, err := s.claimLeaseAs(context.Background(), "lease-exp", "taker/2/bb"); err != nil {
		t.Fatalf("takeover of expired lease: %v", err)
	} else if until.Before(time.Now()) {
		t.Fatalf("takeover stamped a stale lease_until %v", until)
	}

	// With the grace window re-armed, a JUST-expired lease is still
	// honoured: the claim is refused even though lease_until is past.
	leaseRestartGrace = time.Hour
	leaseExpire(t, pool, "lease-exp")
	if _, _, err := s.claimLeaseAs(context.Background(), "lease-exp", "latecomer/3/cc"); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("claim inside grace window: %v, want ErrLeaseHeld", err)
	}
}

// TestLeaseGroupCap: the cap recount inside the claim transaction stops
// a group from exceeding per_epic_parallel — both in sequence and under
// a race.
func TestLeaseGroupCap(t *testing.T) {
	s, pool := leaseSetup(t)

	// Sequence: three jobs in one epic, default cap 2.
	leaseSeed(t, pool, "cap-a", "leasegrp-cap", Ready)
	leaseSeed(t, pool, "cap-b", "leasegrp-cap", Ready)
	leaseSeed(t, pool, "cap-c", "leasegrp-cap", Ready)
	if _, _, err := s.claimLeaseAs(context.Background(), "cap-a", "w1/1/aa"); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if _, _, err := s.claimLeaseAs(context.Background(), "cap-b", "w2/2/bb"); err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if _, _, err := s.claimLeaseAs(context.Background(), "cap-c", "w3/3/cc"); !errors.Is(err, ErrGroupFull) {
		t.Fatalf("third claim at cap 2: %v, want ErrGroupFull", err)
	}
	// Free one slot and the third claim succeeds.
	if _, err := pool.Exec(context.Background(),
		`UPDATE jobs SET lease_owner = NULL, lease_until = NULL WHERE id = 'cap-a'`); err != nil {
		t.Fatalf("free slot: %v", err)
	}
	if _, _, err := s.claimLeaseAs(context.Background(), "cap-c", "w3/3/cc"); err != nil {
		t.Fatalf("claim after freeing a slot: %v", err)
	}

	// Race: cap 1, two workers, two jobs, one group — the advisory lock
	// must serialise them so exactly one fits.
	if err := s.SetPerEpicParallel(1); err != nil {
		t.Fatalf("set cap: %v", err)
	}
	leaseSeed(t, pool, "race-a", "leasegrp-racecap", Ready)
	leaseSeed(t, pool, "race-b", "leasegrp-racecap", Ready)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, id := range []string{"race-a", "race-b"} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			<-start
			_, _, err := s.claimLeaseAs(context.Background(), id, fmt.Sprintf("rw-%d/1/aa", i))
			errs <- err
		}(i, id)
	}
	close(start)
	wg.Wait()
	close(errs)
	winners := 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, ErrGroupFull):
		default:
			t.Fatalf("unexpected cap-race error: %v", err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d winners at cap 1, want exactly 1", winners)
	}
}

// ---- reaping and fencing (card agentjob-lease-reap-fence) ----

// leaseSetupDB is leaseSetup with the store in database mode: the reaper
// and the fence only run there (files mode has no leases), and the mode is
// read per call, so setting the env after the store is open is enough.
func leaseSetupDB(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	s, pool := leaseSetup(t)
	t.Setenv(EnvJobsBackend, string(ModeDB))
	return s, pool
}

// leaseStamp sets the lease columns by hand: until == nil clears them, a
// negative duration pushes lease_until into the past.
func leaseStamp(t *testing.T, pool *pgxpool.Pool, id, owner string, until *time.Duration) {
	t.Helper()
	var sql string
	var args []any
	if until == nil {
		sql = `UPDATE jobs SET lease_owner = NULL, lease_until = NULL WHERE id = $1`
		args = []any{id}
	} else {
		sql = `UPDATE jobs
		       SET lease_owner = $2,
		           lease_until = now() + make_interval(secs => $3::double precision)
		       WHERE id = $1`
		args = []any{id, owner, until.Seconds()}
	}
	tag, err := pool.Exec(context.Background(), sql, args...)
	if err != nil {
		t.Fatalf("stamp lease of %s: %v", id, err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("stamp lease of %s matched %d rows, want 1 (seed the row first)",
			id, tag.RowsAffected())
	}
}

// leaseStatusAndDoc returns a row's status and its raw state document, so
// a test can prove a fenced write changed nothing.
func leaseStatusAndDoc(t *testing.T, pool *pgxpool.Pool, id string) (string, []byte) {
	t.Helper()
	var status string
	var stateB []byte
	err := pool.QueryRow(context.Background(),
		`SELECT status, state FROM jobs WHERE id = $1`, id).Scan(&status, &stateB)
	if err != nil {
		t.Fatalf("read row %s: %v", id, err)
	}
	return status, stateB
}

// leaseEvents lists the event kinds recorded for one job, oldest first.
func leaseEvents(t *testing.T, pool *pgxpool.Pool, id string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT event FROM job_events WHERE job_id = $1 ORDER BY seq`, id)
	if err != nil {
		t.Fatalf("read events of %s: %v", id, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ev string
		if err := rows.Scan(&ev); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, ev)
	}
	return out
}

func TestRecoverReapsExpiredLease(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "reap-expired", "reapgrp", Running)
	// A worker that died: its lease lapsed five seconds ago.
	past := -5 * time.Second
	leaseStamp(t, pool, "reap-expired", "dead/9/aa", &past)

	if err := s.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	status, _ := leaseStatusAndDoc(t, pool, "reap-expired")
	if status != Ready {
		t.Fatalf("expired lease not reaped: status %q", status)
	}
	owner, until := leaseRow(t, pool, "reap-expired")
	if owner != nil || until != nil {
		t.Fatalf("reaped job kept its lease: owner %v until %v", owner, until)
	}
}

func TestRecoverKeepsFreshLease(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "reap-fresh", "reapgrp-fresh", Running)
	future := 60 * time.Second
	leaseStamp(t, pool, "reap-fresh", "alive/9/aa", &future)

	if err := s.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	status, _ := leaseStatusAndDoc(t, pool, "reap-fresh")
	if status != Running {
		t.Fatalf("live lease reaped: status %q", status)
	}
	owner, until := leaseRow(t, pool, "reap-fresh")
	if owner == nil || until == nil || *owner != "alive/9/aa" {
		t.Fatalf("live lease altered: owner %v until %v", owner, until)
	}
}

// TestRecoverKeepsUnleasedJob: the reaper only reaps a job whose
// lease_until is SET and in the past. A claimed job with no lease has no
// owner to judge, and in the database modes the PID rule is gone.
func TestRecoverKeepsUnleasedJob(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "reap-unleased", "reapgrp-unleased", Claimed)
	leaseStamp(t, pool, "reap-unleased", "", nil)

	if err := s.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	status, _ := leaseStatusAndDoc(t, pool, "reap-unleased")
	if status != Claimed {
		t.Fatalf("unleased job reaped: status %q", status)
	}
}

// TestRecoverPostmasterGrace: inside the restart grace window measured
// from pg_postmaster_start_time() the reaper holds back entirely — a
// database that just came back has every keeper failing at once, and
// reaping then would queue every in-flight round at once. The shared test
// server has been up for days, so the start time is pinned.
func TestRecoverPostmasterGrace(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "reap-grace", "reapgrp-grace", Running)
	past := -5 * time.Second
	leaseStamp(t, pool, "reap-grace", "blip/9/aa", &past)

	old := postmasterStartTime
	postmasterStartTime = func(context.Context, *pgxpool.Pool) (time.Time, error) {
		return time.Now().Add(-10 * time.Second), nil // the server came up 10 s ago
	}
	t.Cleanup(func() { postmasterStartTime = old })
	leaseRestartGrace = time.Hour // leaseSetup zeroed it; put a window back

	if err := s.Recover(); err != nil {
		t.Fatalf("recover inside the grace window: %v", err)
	}
	if status, _ := leaseStatusAndDoc(t, pool, "reap-grace"); status != Running {
		t.Fatalf("reaped inside the post-restart grace window: status %q", status)
	}

	// Once the window has passed the very same job is reaped.
	leaseRestartGrace = 0
	if err := s.Recover(); err != nil {
		t.Fatalf("recover after the grace window: %v", err)
	}
	if status, _ := leaseStatusAndDoc(t, pool, "reap-grace"); status != Ready {
		t.Fatalf("expired lease not reaped after the grace window: status %q", status)
	}
}

// TestRecoverLoopClaimsFilter: the loop-only Recover keeps its filter in
// the database modes too — a host round is not the loop's to reap.
func TestRecoverLoopClaimsFilter(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "reap-loop-only", "reapgrp-loop", Running)
	past := -5 * time.Second
	leaseStamp(t, pool, "reap-loop-only", "dead/9/aa", &past)

	if err := s.RecoverLoopClaims(); err != nil {
		t.Fatalf("recover loop claims: %v", err)
	}
	if status, _ := leaseStatusAndDoc(t, pool, "reap-loop-only"); status != Running {
		t.Fatalf("a non-loop job was reaped by RecoverLoopClaims: %q", status)
	}
}

func TestLeaseLostFenceOwnLiveLease(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "fence-own", "fencegrp-own", Running)
	if _, _, err := s.ClaimLease(context.Background(), "fence-own"); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := s.FenceWrite("fence-own"); err != nil {
		t.Fatalf("fence of our own live lease: %v", err)
	}
	if evs := leaseEvents(t, pool, "fence-own"); len(evs) != 0 {
		t.Fatalf("a write under our own lease recorded events %v", evs)
	}
}

func TestLeaseLostFenceOtherOwner(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "fence-other", "fencegrp-other", Running)
	// Somebody else claimed it: our write must be refused.
	s.claimLeaseAs(context.Background(), "fence-other", "other/9/bb") //nolint:errcheck

	err := s.FenceWrite("fence-other")
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("fence of a job leased to another worker: %v, want ErrLeaseLost", err)
	}
}

// TestLeaseLostExpiredPastGrace: our own lease, expired past the restart
// grace window, is lost too — anybody may have claimed the job since.
func TestLeaseLostExpiredPastGrace(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "fence-expired", "fencegrp-expired", Running)
	past := -5 * time.Second
	leaseStamp(t, pool, "fence-expired", WorkerID(), &past)

	if err := s.FenceWrite("fence-expired"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("fence of our own dead lease: %v, want ErrLeaseLost", err)
	}
}

// TestStaleWriteEvent: a fenced write leaves the row exactly as it was and
// records one stale_write event — the evidence that a worker wrote after
// losing its job — and fires the OnLeaseLost hook so the runner aborts.
func TestStaleWriteEvent(t *testing.T) {
	s, pool := leaseSetupDB(t)
	leaseSeed(t, pool, "stale-1", "stalegrp", Running)
	s.claimLeaseAs(context.Background(), "stale-1", "other/9/bb") //nolint:errcheck
	_, before := leaseStatusAndDoc(t, pool, "stale-1")

	var fired []string
	s.SetOnLeaseLost(func(id string) { fired = append(fired, id) })
	t.Cleanup(func() { s.SetOnLeaseLost(nil) })

	if err := s.FenceWrite("stale-1"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("fenced write: %v, want ErrLeaseLost", err)
	}
	if len(fired) != 1 || fired[0] != "stale-1" {
		t.Fatalf("OnLeaseLost hook: %v, want [stale-1]", fired)
	}
	status, after := leaseStatusAndDoc(t, pool, "stale-1")
	if status != Running || string(after) != string(before) {
		t.Fatalf("fenced write changed the row: status %q, state %s -> %s", status, before, after)
	}
	evs := leaseEvents(t, pool, "stale-1")
	if len(evs) != 1 || evs[0] != string(EventStaleWrite) {
		t.Fatalf("events after a fenced write: %v, want [stale_write]", evs)
	}
}

// TestStaleWriteFilesModeNoFence: files mode has no leases, so a write is
// never fenced and no event is ever recorded.
func TestStaleWriteFilesModeNoFence(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "fence-files", Title: "files", Priority: 5,
		CreatedAt: time.Now().UTC()})
	if err := s.FenceWrite("fence-files"); err != nil {
		t.Fatalf("files-mode fence: %v, want nil", err)
	}
}

// TestLeaseLostStopsClaimLoop wires the fence into ClaimLoop: when another
// worker holds the lease the claim answers ErrLeaseLost and the caller must
// stop, not retry — and the files it already has are untouched.
func TestLeaseLostStopsClaimLoop(t *testing.T) {
	s, pool := leaseSetupDB(t)
	ingest(t, s, Spec{ID: "loop-fence", Title: "loop", Priority: 5,
		CreatedAt: time.Now().UTC()})
	leaseSeed(t, pool, "loop-fence", "loopgrp-fence", Ready)
	future := 60 * time.Second
	leaseStamp(t, pool, "loop-fence", "other/9/bb", &future)

	_, err := s.ClaimLoop("loop-fence", "round-1")
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("ClaimLoop under another worker's lease: %v, want ErrLeaseLost", err)
	}
	j, err := s.Get("loop-fence")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != Ready {
		t.Fatalf("fenced ClaimLoop changed the job: status %q", j.Status)
	}
}
