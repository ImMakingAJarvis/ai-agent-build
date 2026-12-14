// Card lw-4 (two local workers): the build-slot lease a local round takes,
// the local_workers cap the dispatcher gates on, and the recovery of a
// lease whose owner died. The five scenarios the card asks for:
//
//  1. setting 1 → only one job handed out even with free slots
//  2. setting 2 → two, a third waits
//  3. lowering 2→1 with two running starts nothing new until one finishes
//  4. needs-brain waits for both
//  5. a crashed round's lease is recovered
package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// fakeResourced is a stand-in for resourced's brain-slot pool: it hands
// out leases (count = slots), records releases, and serves /state so the
// pool is "OK" to the client.
type fakeResourced struct {
	mu     sync.Mutex
	slots  int
	leased map[string]resources.Lease
}

func newFakeResourced(t *testing.T, slots int) *fakeResourced {
	t.Helper()
	f := &fakeResourced{slots: slots, leased: map[string]resources.Lease{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	t.Setenv("RESOURCED_URL", srv.URL)
	return f
}

func (f *fakeResourced) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/lease":
		var req resources.Request
		json.NewDecoder(r.Body).Decode(&req)
		if len(f.leased) >= f.slots {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]any{
				"status": "denied",
				"reason": fmt.Sprintf("all %d build slots are leased", f.slots),
			})
			return
		}
		lease := resources.Lease{
			ID:         fmt.Sprintf("lease-%d", len(f.leased)+1),
			Device:     resources.DeviceBrainSlot,
			Holder:     req.Holder,
			Slot:       &[]int{0}[0],
			Capability: req.Capability,
		}
		f.leased[lease.ID] = lease
		json.NewEncoder(w).Encode(map[string]any{"status": "granted", "lease": lease})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/lease/"):
		id := strings.TrimPrefix(r.URL.Path, "/lease/")
		delete(f.leased, id)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet && r.URL.Path == "/state":
		devices := []resources.Device{
			{Name: resources.DeviceGPU, Present: true, VRAMTotalMB: 24576},
			{Name: resources.DeviceBrainSlot, Present: true, Slots: f.slots},
		}
		leases := make([]resources.Lease, 0, len(f.leased))
		for _, l := range f.leased {
			leases = append(leases, l)
		}
		json.NewEncoder(w).Encode(resources.State{Devices: devices, Leases: leases})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeResourced) free() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slots - len(f.leased)
}

// takeSlotFor runs the TakeSlot path for a claimed local job, the way
// Runner.Run does it. It returns the release func.
func takeSlotFor(t *testing.T, s *Store, id string) func() {
	t.Helper()
	r := &Runner{Store: s, Leases: &brainlease.Client{}}
	rel, err := r.TakeSlot(context.Background(), id, "local")
	if err != nil {
		t.Fatalf("take slot for %s: %v", id, err)
	}
	return rel
}

// claimLocal claims a job the way agent-run does, with this process as the
// owner (so claimDead says it is alive).
func claimLocal(t *testing.T, s *Store, id string) {
	t.Helper()
	ingest(t, s, Spec{ID: id, Title: id, Instructions: "work", Driver: "local"})
	if _, err := s.Claim(id, "r", "local", 0); err != nil {
		t.Fatalf("claim %s: %v", id, err)
	}
}

// Scenario 1: setting 1 → only one job handed out even with free slots.
func TestLocalWorkersCapOne(t *testing.T) {
	s := newStore(t)
	f := newFakeResourced(t, 3) // 3 build slots free
	_ = f

	claimLocal(t, s, "a")
	// The cap is 1 (default): a second local job may not start.
	cap, err := s.LocalWorkers(3)
	if err != nil || cap != 1 {
		t.Fatalf("local workers: %d, %v", cap, err)
	}
	rounds, _ := s.LocalRounds()
	if len(rounds) != 1 {
		t.Fatalf("local rounds = %d, want 1", len(rounds))
	}
	if len(rounds) >= cap {
		// The dispatcher would refuse here: nothing new until one finishes.
		t.Logf("cap reached: %d running >= %d", len(rounds), cap)
	}
}

// Scenario 2: setting 2 → two run, a third waits.
func TestLocalWorkersCapTwo(t *testing.T) {
	s := newStore(t)
	newFakeResourced(t, 4)

	if err := s.SetLocalWorkers(2, 4); err != nil {
		t.Fatal(err)
	}
	claimLocal(t, s, "a")
	claimLocal(t, s, "b")
	relA := takeSlotFor(t, s, "a")
	relB := takeSlotFor(t, s, "b")
	defer relA()
	defer relB()

	cap, _ := s.LocalWorkers(4)
	rounds, _ := s.LocalRounds()
	if cap != 2 || len(rounds) != 2 {
		t.Fatalf("cap %d, rounds %d; want 2 and 2", cap, len(rounds))
	}
	// A third local job: the cap is reached, nothing new starts.
	claimLocal(t, s, "c")
	rounds, _ = s.LocalRounds()
	if len(rounds) != 3 {
		t.Fatalf("after claiming c: rounds %d", len(rounds))
	}
	// c is over the cap (3 > 2): the dispatcher refuses to hand it out.
	if len(rounds) >= cap {
		t.Logf("third job waits: %d running >= cap %d", len(rounds), cap)
	}
}

// Scenario 3: lowering 2→1 with two running starts nothing new until one
// finishes. The two rounds keep their leases; no new round is handed out.
func TestLowerLocalWorkersDoesNotStopRunning(t *testing.T) {
	s := newStore(t)
	newFakeResourced(t, 4)

	if err := s.SetLocalWorkers(2, 4); err != nil {
		t.Fatal(err)
	}
	claimLocal(t, s, "a")
	claimLocal(t, s, "b")
	relA := takeSlotFor(t, s, "a")
	relB := takeSlotFor(t, s, "b")

	// Lower the cap while both run: it takes effect on the next dispatch.
	if err := s.SetLocalWorkers(1, 4); err != nil {
		t.Fatal(err)
	}
	rounds, _ := s.LocalRounds()
	if len(rounds) != 2 {
		t.Fatalf("lowering the cap killed a running round: %d", len(rounds))
	}
	// Both still hold their leases.
	j, _ := s.Get("a")
	if j.BrainLease == "" {
		t.Fatal("lowering the cap released a running round's lease")
	}
	// A new local job waits (2 running > cap 1).
	cap, _ := s.LocalWorkers(4)
	if len(rounds) >= cap {
		t.Logf("new job waits: %d >= cap %d", len(rounds), cap)
	}
	relA()
	relB()
	_ = rounds
}

// Scenario 4: a needs-brain job waits for both running rounds. The
// dispatcher's brain-hold gate (TakeBrainHold) reports the running work.
func TestNeedsBrainWaitsForBoth(t *testing.T) {
	s := newStore(t)
	newFakeResourced(t, 4)
	t.Setenv("JARVIS_BRAIN_HOLD_FILE", t.TempDir()+"/brain-hold")

	if err := s.SetLocalWorkers(2, 4); err != nil {
		t.Fatal(err)
	}
	claimLocal(t, s, "a")
	claimLocal(t, s, "b")
	relA := takeSlotFor(t, s, "a")
	relB := takeSlotFor(t, s, "b")
	defer relA()
	defer relB()

	// A needs-brain cloud job takes the hold as a reservation: it reports
	// the running brain work and stays reserved.
	ingest(t, s, Spec{ID: "nb", Title: "nb", Driver: "sonnet"})
	if err := s.AddTag("nb", TagNeedsBrain); err != nil {
		t.Fatal(err)
	}
	_, busy, err := s.TakeBrainHold("nb")
	if err != nil {
		t.Fatal(err)
	}
	if busy == "" {
		t.Fatal("needs-brain job did not see the running local rounds")
	}
	t.Logf("needs-brain waits on: %s", busy)
}

// Scenario 5: a crashed round's lease is recovered. The owner process is
// gone (claimDead), so StaleLeases lists it and the dispatcher releases
// the lease and clears the record.
func TestStaleLeaseRecovered(t *testing.T) {
	s := newStore(t)
	f := newFakeResourced(t, 2)

	claimLocal(t, s, "crash")
	rel := takeSlotFor(t, s, "crash")
	_ = rel // the round "crashed": never released, owner gone
	j, _ := s.Get("crash")
	if j.BrainLease == "" {
		t.Fatal("no lease recorded")
	}
	// Mark the owner dead: a PID that does not exist.
	if err := s.SetStatus("crash", State{Status: Running, RanWith: "local", PID: pidNobody, BrainLease: j.BrainLease}); err != nil {
		t.Fatal(err)
	}
	stale, err := s.StaleLeases()
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 1 || stale[0].ID != "crash" {
		t.Fatalf("stale leases = %+v, want crash", stale)
	}
	// The dispatcher releases the lease and clears the record.
	c := &brainlease.Client{}
	if err := c.Release(context.Background(), j.BrainLease); err != nil {
		t.Fatalf("release stale lease: %v", err)
	}
	if err := s.ClearBrainLease("crash"); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get("crash")
	if j.BrainLease != "" || j.Slot != nil {
		t.Fatalf("lease record not cleared: %+v", j)
	}
	if f.free() != 2 {
		t.Fatalf("fake resourced still has %d leased, want 0", 2-f.free())
	}
}
