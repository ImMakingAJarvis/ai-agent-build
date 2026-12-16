package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// The claim path's database form (card pgq-14): the advisory-lock claim,
// the group cap under the lock, the lease, the reaper, the fencing write
// and the keeper's loss callbacks. The db tests run against a fresh schema
// (jobdbtest) and skip without JARVIS_TEST_PG_DSN; the suite-wide
// acceptance run is JARVIS_JOBS_BACKEND=db scripts/test-pg.

// shortLease sets the 1s test TTL and drops the reaper's postmaster grace
// (a fresh test cluster would otherwise exempt every lease for its first
// ttl seconds), restoring both at cleanup. The settings seam cannot
// express 1s — the range is 60..1800 — so the tests use the package vars
// the card names.
func shortLease(t *testing.T) {
	t.Helper()
	oldTTL, oldGrace := leaseTTLOverride, leaseReapGrace
	leaseTTLOverride = 1
	leaseReapGrace = false
	t.Cleanup(func() { leaseTTLOverride, leaseReapGrace = oldTTL, oldGrace })
}

// skipUnlessPIDRecovery skips the files-mode recovery tests in the db
// modes: pgq-14 made the lease the only truth there — the reaper reaps
// expired leases and checks no PID or loop.lock, and a claim without a
// lease (one SetStatus wrote behind the claim path's back) is left alone
// as pre-switch. The db-mode equivalents (an expired lease reaps to ready
// with lease_expired + outbox, a live lease survives a Recover) are in
// this file.
func skipUnlessPIDRecovery(t *testing.T, s *Store) {
	t.Helper()
	if m := s.Mode(); m == ModeDB || m == ModeDBOnly {
		t.Skipf("reclamation is lease-based in the db modes (backend %q); see lease_test.go", m)
	}
}

// TestLeaseSettingRange is the files-mode half of the lease settings: the
// default, the accepted range and the rejection outside it.
func TestLeaseSettingRange(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	if got := s.JobLeaseSeconds(); got != DefaultJobLeaseSeconds {
		t.Errorf("fresh store lease = %d, want default %d", got, DefaultJobLeaseSeconds)
	}
	if err := s.SetJobLeaseSeconds(JobLeaseMinSeconds - 1); err == nil {
		t.Error("lease below the minimum accepted")
	}
	if err := s.SetJobLeaseSeconds(JobLeaseMaxSeconds + 1); err == nil {
		t.Error("lease above the maximum accepted")
	}
	if err := s.SetJobLeaseSeconds(300); err != nil {
		t.Fatalf("set lease: %v", err)
	}
	if got := s.JobLeaseSeconds(); got != 300 {
		t.Errorf("lease = %d, want 300", got)
	}
}

// TestLeaseWorkerID checks the worker id: the environment wins, else the
// <node>/<binary>/<pid> default.
func TestLeaseWorkerID(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	t.Setenv("JARVIS_WORKER_ID", "box/local/7")
	if got := s.WorkerID(); got != "box/local/7" {
		t.Errorf("WorkerID = %q, want the env id", got)
	}
	t.Setenv("JARVIS_WORKER_ID", "")
	got := s.WorkerID()
	if len(got) == 0 || got[0] != nodeName()[0] {
		t.Errorf("WorkerID = %q, want the <node>/... default", got)
	}
}

// TestClaimRace is the card's first scenario: two goroutines race for the
// same ready job, 50 rounds — exactly one wins every time.
func TestClaimRace(t *testing.T) {
	s, _ := dbStore(t)
	shortLease(t)
	ctx := context.Background()
	_ = ctx

	const id = "pgq14-race"
	if _, err := s.Ingest(Spec{ID: id, Title: "claim race"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	for round := 0; round < 50; round++ {
		if err := s.SetStatus(id, State{Status: Ready}); err != nil {
			t.Fatalf("round %d reset: %v", round, err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		start := make(chan struct{})
		for g := 0; g < 2; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				if _, err := s.Claim(id, "r", "local", g); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}(g)
		}
		close(start)
		wg.Wait()
		if wins != 1 {
			t.Fatalf("round %d: %d winners, want exactly 1", round, wins)
		}
	}
}

// TestClaimGroupCap is the card's second scenario: 10 ready jobs in one
// group, cap 2, 4 concurrent claimers — the group never goes over 2 in
// flight, and the claimers past the cap get ErrGroupAtCap.
func TestClaimGroupCap(t *testing.T) {
	s, pool := dbStore(t)
	shortLease(t)
	const epic = "pgq14cap"
	if err := s.SetPerEpicParallel(2); err != nil {
		t.Fatalf("set cap: %v", err)
	}
	ids := make([]string, 10)
	for i := range ids {
		ids[i] = epic + "-" + string(rune('a'+i))
		if _, err := s.Ingest(Spec{ID: ids[i], Title: "cap member", Epic: epic}); err != nil {
			t.Fatalf("ingest %s: %v", ids[i], err)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	won, atCap, other := 0, 0, 0
	start := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := s.Claim(ids[i], "r", "local", i)
			mu.Lock()
			switch {
			case err == nil:
				won++
			case errors.Is(err, ErrGroupAtCap):
				atCap++
			default:
				other++
				t.Errorf("claimer %d: unexpected error %v", i, err)
			}
			mu.Unlock()
		}(i)
	}
	close(start)
	wg.Wait()
	if won != 2 {
		t.Errorf("winners = %d, want 2", won)
	}
	if atCap != 2 {
		t.Errorf("at-cap refusals = %d, want 2", atCap)
	}
	if other != 0 {
		t.Errorf("%d claimers failed for another reason", other)
	}
	var inflight int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE grp = $1 AND status IN ('claimed','running')`,
		epic).Scan(&inflight); err != nil {
		t.Fatalf("count: %v", err)
	}
	if inflight != 2 {
		t.Errorf("in flight = %d, want 2", inflight)
	}
}

// TestLeaseExpiredReap is the card's third scenario: a claim whose lease
// expires is reaped to ready with a lease_expired event and an outbox row.
func TestLeaseExpiredReap(t *testing.T) {
	s, pool := dbStore(t)
	shortLease(t)
	const id = "pgq14-reap"
	if _, err := s.Ingest(Spec{ID: id, Title: "reap me"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	// ClaimAs: no keeper, so nothing renews the lease.
	if _, err := s.ClaimAs("box/test/9", id); err != nil {
		t.Fatalf("claim-as: %v", err)
	}
	// A live lease survives a Recover — the db modes' answer to the
	// files-mode "alive PID keeps the claim" rule.
	if err := s.Recover(); err != nil {
		t.Fatalf("recover (live lease): %v", err)
	}
	if j, _ := s.Get(id); j.Status != Claimed {
		t.Fatalf("live-lease claim reaped: status %s, want claimed", j.Status)
	}
	time.Sleep(1500 * time.Millisecond) // past the 1s TTL
	if err := s.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	j, err := s.Get(id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != Ready {
		t.Errorf("status = %q, want ready", j.Status)
	}
	var owner string
	var detail []byte
	err = pool.QueryRow(context.Background(),
		`SELECT actor, detail FROM job_events WHERE job_id = $1 AND event = $2`,
		id, EventLeaseExpired).Scan(&owner, &detail)
	if err != nil {
		t.Fatalf("lease_expired event: %v", err)
	}
	if len(detail) == 0 {
		t.Error("lease_expired event has no detail")
	}
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM job_outbox WHERE job_id = $1`, id).Scan(&n); err != nil {
		t.Fatalf("outbox count: %v", err)
	}
	if n == 0 {
		t.Error("reaped job left no outbox row")
	}
}

// TestStaleWriteFenced is the card's fourth scenario: once another worker
// owns the lease, this store's late write is refused with ErrLeaseLost and
// a stale_write event records what it tried to do.
func TestStaleWriteFenced(t *testing.T) {
	s, pool := dbStore(t)
	shortLease(t)
	const id = "pgq14-fence"
	if _, err := s.Ingest(Spec{ID: id, Title: "fence me"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if _, err := s.Claim(id, "r", "local", 1); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if !s.keeperHolds(id) {
		t.Fatal("keeper does not hold the claimed job")
	}
	// Somebody else takes the lease out from under this store.
	if _, err := pool.Exec(context.Background(),
		`UPDATE jobs SET lease_owner = 'box/other/2' WHERE id = $1`, id); err != nil {
		t.Fatalf("steal lease: %v", err)
	}
	err := s.SetStatus(id, State{Status: Done, Summary: "late finish"})
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale write err = %v, want ErrLeaseLost", err)
	}
	var toStatus string
	var detail []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT to_status, detail FROM job_events WHERE job_id = $1 AND event = $2`,
		id, EventStaleWrite).Scan(&toStatus, &detail); err != nil {
		t.Fatalf("stale_write event: %v", err)
	}
	if toStatus != Done {
		t.Errorf("stale_write to_status = %q, want done", toStatus)
	}
	var doc map[string]any
	if err := json.Unmarshal(detail, &doc); err != nil {
		t.Fatalf("detail: %v", err)
	}
	if doc["status"] != Done || doc["summary"] != "late finish" {
		t.Errorf("detail = %v, want the attempted status and summary", doc)
	}
	// The row itself is untouched: still claimed, still the other owner.
	var status, owner string
	if err := pool.QueryRow(context.Background(),
		`SELECT status, lease_owner FROM jobs WHERE id = $1`, id).Scan(&status, &owner); err != nil {
		t.Fatalf("row: %v", err)
	}
	if status != Claimed || owner != "box/other/2" {
		t.Errorf("row = %q/%q, want claimed/box/other/2", status, owner)
	}
}

// TestKeeperExtendsLease is the card's fifth scenario: the keeper's beats
// push lease_until forward while the job stays claimed by this worker.
func TestKeeperExtendsLease(t *testing.T) {
	s, pool := dbStore(t)
	shortLease(t)
	const id = "pgq14-beat"
	if _, err := s.Ingest(Spec{ID: id, Title: "keep me"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if _, err := s.Claim(id, "r", "local", 1); err != nil {
		t.Fatalf("claim: %v", err)
	}
	var first time.Time
	if err := pool.QueryRow(context.Background(),
		`SELECT lease_until FROM jobs WHERE id = $1`, id).Scan(&first); err != nil {
		t.Fatalf("lease read: %v", err)
	}
	time.Sleep(700 * time.Millisecond) // several beats at TTL/6
	var second time.Time
	var owner string
	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT lease_until, lease_owner, status FROM jobs WHERE id = $1`, id).
		Scan(&second, &owner, &status); err != nil {
		t.Fatalf("lease read: %v", err)
	}
	if !second.After(first) {
		t.Errorf("lease_until %s did not advance past %s", second.Format(time.RFC3339Nano), first.Format(time.RFC3339Nano))
	}
	if status != Claimed || owner != s.WorkerID() {
		t.Errorf("row = %q/%q, want claimed/%s", status, owner, s.WorkerID())
	}
}

// TestKeeperLossCallbacks is the card's sixth scenario: a renewal miss
// whose lease went to another worker calls OnLeaseLost; a job parked to
// waiting (yielded) is dropped silently.
func TestKeeperLossCallbacks(t *testing.T) {
	s, pool := dbStore(t)
	shortLease(t)
	const (
		foreign = "pgq14-lost"
		waiting = "pgq14-wait"
	)
	for _, id := range []string{foreign, waiting} {
		if _, err := s.Ingest(Spec{ID: id, Title: "callback probe " + id}); err != nil {
			t.Fatalf("ingest %s: %v", id, err)
		}
	}
	var lostForeign, lostWaiting int64
	var mu sync.Mutex
	s.SetOnLeaseLost(foreign, func() { mu.Lock(); lostForeign++; mu.Unlock() })
	s.SetOnLeaseLost(waiting, func() { mu.Lock(); lostWaiting++; mu.Unlock() })
	if _, err := s.Claim(foreign, "r", "local", 1); err != nil {
		t.Fatalf("claim foreign: %v", err)
	}
	if _, err := s.Claim(waiting, "r", "local", 1); err != nil {
		t.Fatalf("claim waiting: %v", err)
	}
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE jobs SET lease_owner = 'box/other/3' WHERE id = $1`, foreign); err != nil {
		t.Fatalf("steal: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE jobs SET state = state || '{"status":"waiting"}'::jsonb WHERE id = $1`, waiting); err != nil {
		t.Fatalf("park: %v", err)
	}
	// The beats run at TTL/6 = ~166ms; give them a second.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := lostForeign
		mu.Unlock()
		if got > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if lostForeign == 0 {
		t.Error("foreign lease loss did not call OnLeaseLost")
	}
	if lostWaiting != 0 {
		t.Errorf("waiting job called OnLeaseLost %d times, want 0", lostWaiting)
	}
	if s.keeperHolds(waiting) {
		t.Error("keeper still holds the waiting job, want dropped")
	}
}
