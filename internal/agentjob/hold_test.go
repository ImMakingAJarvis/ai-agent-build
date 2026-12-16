package agentjob

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHoldReleaseRoundTrip is the card's core story: a ready job is held
// with a reason, loads back as parked and held, and comes back to ready on
// release with the hold cleared.
func TestHoldReleaseRoundTrip(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "a"})

	if err := s.Hold("a", "  wait for the photo window  "); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	j, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Parked {
		t.Errorf("status = %s, want parked", j.Status)
	}
	if !j.Held {
		t.Error("Held = false, want true")
	}
	if j.HeldReason != "wait for the photo window" {
		t.Errorf("HeldReason = %q, want the trimmed reason", j.HeldReason)
	}

	if err := s.Release("a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	j, err = s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Ready {
		t.Errorf("status = %s, want ready", j.Status)
	}
	if j.Held {
		t.Error("Held = true after Release, want false")
	}
	if j.HeldReason != "" {
		t.Errorf("HeldReason = %q after Release, want empty", j.HeldReason)
	}
}

// TestHoldOnlyReady: holding a running, done or nightly-parked job errors
// and changes nothing.
func TestHoldOnlyReady(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "run"})
	ingest(t, s, Spec{ID: "fin"})
	ingest(t, s, Spec{ID: "night", Tags: []string{TagNightly}})
	if err := s.SetStatus("run", State{Status: Running}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("fin", State{Status: Done}); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"run": Running, "fin": Done, "night": Parked}
	for _, id := range []string{"run", "fin", "night"} {
		err := s.Hold(id, "why not")
		if err == nil {
			t.Errorf("Hold(%s): want error", id)
			continue
		}
		if !strings.Contains(err.Error(), "only a ready job can be held") {
			t.Errorf("Hold(%s) error %q must say only a ready job can be held", id, err)
		}
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != want[id] {
			t.Errorf("%s: status = %s, want %s (a refused hold must not move the job)", id, j.Status, want[id])
		}
		if j.Held {
			t.Errorf("%s: Held = true after a refused hold", id)
		}
	}
}

// TestReleaseOnlyHeld: a parked job that is not held (the nightly gate
// parked it) cannot be released.
func TestReleaseOnlyHeld(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "night", Tags: []string{TagNightly}})

	err := s.Release("night")
	if err == nil {
		t.Fatal("Release of a nightly-parked job: want error")
	}
	if !strings.Contains(err.Error(), "not held") {
		t.Errorf("error %q must say the job is not held", err)
	}
	j, err := s.Get("night")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Parked || j.Held {
		t.Errorf("after a refused release: status %s, Held %v; want parked, not held", j.Status, j.Held)
	}
}

// TestHeldSurvivesSweepAndRecover: a held job stays parked through a
// dependency sweep and a Recover — a dependency that fails while the job
// is held does not turn the hold into a dep-block, and no sweep releases
// it (only Release does). A state file that somehow carries both Held and
// DepBlock is left alone as well.
func TestHeldSurvivesSweepAndRecover(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "b"})
	ingest(t, s, Spec{ID: "a", DependsOn: []string{"b"}})

	if err := s.Hold("a", "on hold"); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	// b fails while a is held: the sweep SetStatus triggers must not move
	// the held job.
	if err := s.SetStatus("b", State{Status: Failed}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.SweepDeps()
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Errorf("SweepDeps changed %d job(s), want 0 (a held job is not dep-blocked)", len(changed))
	}
	if err := s.Recover(); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Parked || !j.Held || j.HeldReason != "on hold" {
		t.Errorf("after sweep+recover: status %s, Held %v, reason %q; want parked, held, on hold", j.Status, j.Held, j.HeldReason)
	}
	if j.DepBlock != "" {
		t.Errorf("DepBlock = %q, want empty (the hold is not a dep-block)", j.DepBlock)
	}

	// A corrupted state (Held and DepBlock set) is left parked too: the
	// guard, not the empty DepBlock, keeps it out. b is requeued first, so
	// the only thing that could release a is the unpark branch.
	if err := s.setState("a", State{Status: Parked, Held: true, HeldReason: "on hold", DepBlock: "b:failed"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("b", State{Status: Ready}); err != nil {
		t.Fatal(err)
	}
	changed, err = s.SweepDeps()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changed {
		if c.ID == "a" {
			t.Error("SweepDeps moved the held job that carries a stale DepBlock")
		}
	}
	j, err = s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Parked || !j.Held {
		t.Errorf("after requeue+sweep: status %s, Held %v; want parked, held", j.Status, j.Held)
	}
}

// TestHoldClearsPin: holding a pinned job clears its Pin (card m5-6c), so
// a released job comes back into the normal queue order, not at its old
// pinned position.
func TestHoldClearsPin(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "b"})
	if err := s.SetPins([]string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Pin != 1 {
		t.Fatalf("a.Pin = %d, want 1", a.Pin)
	}

	if err := s.Hold("a", "hold the pin"); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	a, err = s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Pin != 0 {
		t.Errorf("a.Pin = %d after Hold, want 0", a.Pin)
	}

	if err := s.Release("a"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	jobs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	// b still holds pin 2; a is back ready but unpinned, so b leads.
	if len(jobs) != 2 || jobs[0].ID != "b" || jobs[1].ID != "a" {
		t.Fatalf("List order = %+v; the released job must not reappear at its stale pin", jobs)
	}
}

// TestNextSkipsHeld: a held job is parked, so Next offers the other ready
// job — the hold pulls it out of the queue order — while it still shows
// in the backlog list.
func TestNextSkipsHeld(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "b"})
	if err := s.Hold("a", "later"); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	next, err := s.Next()
	if err != nil {
		t.Fatal(err)
	}
	if next == nil || next.ID != "b" {
		t.Fatalf("Next = %+v, want b (a is held out of the queue)", next)
	}
	jobs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, j := range jobs {
		if j.ID != "a" {
			continue
		}
		found = true
		if j.Status != Parked || !j.Held {
			t.Errorf("a in List: status %s, Held %v; want parked, held", j.Status, j.Held)
		}
	}
	if !found {
		t.Error("List does not contain the held job a")
	}
}

// TestHeldOldStateLoads: a state.json written before the held fields
// existed (no "held"/"held_reason" keys) loads with Held false — an old
// parked job is not held, and Release refuses it.
func TestHeldOldStateLoads(t *testing.T) {
	s := newStore(t)
	skipUnlessFiles(t, s)
	dir := s.JobDir("old")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	job := `{"id":"old","title":"old job","instructions":"x","class":"build","priority":1,"created_at":"2026-12-07T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "job.json"), []byte(job), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"status":"parked"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("old")
	if err != nil {
		t.Fatal(err)
	}
	if j.Held {
		t.Error("Held = true for a state.json without the field, want false")
	}
	if j.HeldReason != "" {
		t.Errorf("HeldReason = %q, want empty", j.HeldReason)
	}
	if err := s.Release("old"); err == nil {
		t.Error("Release of a job from before the field: want error (it is not held)")
	}
}
