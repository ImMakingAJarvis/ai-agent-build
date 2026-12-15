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
