package agentjob

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSetPinsOrdersNext is the card's claim-order story: three ready loop
// jobs, the owner pins c then a — NextLoop offers c, then a after c is
// claimed, then b. The loop lock is held so the claimed jobs stay claimed
// instead of being recovered as dead.
func TestSetPinsOrdersNext(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Driver: DriverLoop})
	ingest(t, s, Spec{ID: "b", Driver: DriverLoop})
	ingest(t, s, Spec{ID: "c", Driver: DriverLoop})
	if err := s.SetPins([]string{"c", "a"}); err != nil {
		t.Fatalf("SetPins: %v", err)
	}
	holdLoopLock(t, s)

	first, err := s.NextLoop()
	if err != nil {
		t.Fatal(err)
	}
	if first == nil || first.ID != "c" {
		t.Fatalf("first = %+v, want c", first)
	}
	if _, err := s.ClaimLoop("c", "r1"); err != nil {
		t.Fatal(err)
	}
	second, err := s.NextLoop()
	if err != nil {
		t.Fatal(err)
	}
	if second == nil || second.ID != "a" {
		t.Fatalf("second = %+v, want a", second)
	}
	if _, err := s.ClaimLoop("a", "r2"); err != nil {
		t.Fatal(err)
	}
	third, err := s.NextLoop()
	if err != nil {
		t.Fatal(err)
	}
	if third == nil || third.ID != "b" {
		t.Fatalf("third = %+v, want b", third)
	}
}

// TestSetPinsClearsOthers: a new pin order replaces the old one — a job
// that was pinned but is not in the new list loses its Pin.
func TestSetPinsClearsOthers(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "b"})
	if err := s.SetPins([]string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPins([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Pin != 0 {
		t.Errorf("a.Pin = %d, want 0", a.Pin)
	}
	b, err := s.Get("b")
	if err != nil {
		t.Fatal(err)
	}
	if b.Pin != 1 {
		t.Errorf("b.Pin = %d, want 1", b.Pin)
	}
}

// TestSetPinsEmptyClears: an empty ids slice clears every pin.
func TestSetPinsEmptyClears(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "b"})
	if err := s.SetPins([]string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPins([]string{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Pin != 0 {
			t.Errorf("%s.Pin = %d, want 0", id, j.Pin)
		}
	}
}

// TestSetPinsRejectsNonReady: a parked id fails the whole call — the
// error names it and no job is written.
func TestSetPinsRejectsNonReady(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "p"})
	if err := s.SetStatus("p", State{Status: Parked}); err != nil {
		t.Fatal(err)
	}
	err := s.SetPins([]string{"a", "p"})
	if err == nil {
		t.Fatal("SetPins with a parked id: want error")
	}
	if !strings.Contains(err.Error(), "p") || !strings.Contains(err.Error(), "parked") {
		t.Errorf("error %q must name the parked job and its status", err)
	}
	a, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Pin != 0 {
		t.Errorf("a.Pin = %d, want 0 (failed call must write nothing)", a.Pin)
	}
	p, err := s.Get("p")
	if err != nil {
		t.Fatal(err)
	}
	if p.Pin != 0 {
		t.Errorf("p.Pin = %d, want 0", p.Pin)
	}
}

// TestSetPinsRejectsDuplicateAndUnknown: a repeated id, an unknown id and
// an invalid id each fail the whole call with nothing written.
func TestSetPinsRejectsDuplicateAndUnknown(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "b"})

	for name, ids := range map[string][]string{
		"duplicate": {"a", "a"},
		"unknown":   {"a", "ghost"},
		"bad id":    {"a", "../b"},
	} {
		err := s.SetPins(ids)
		if err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	for _, id := range []string{"a", "b"} {
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Pin != 0 {
			t.Errorf("%s.Pin = %d after rejected calls, want 0", id, j.Pin)
		}
	}
}

// TestPinOldJobLoads: a hand-written job.json from before the field
// existed (no "pin" key) loads with Pin 0.
func TestPinOldJobLoads(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"status":"ready"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("old")
	if err != nil {
		t.Fatal(err)
	}
	if j.Pin != 0 {
		t.Errorf("Pin = %d for a job.json without the field, want 0", j.Pin)
	}
	if j.Status != Ready {
		t.Errorf("status = %s, want ready", j.Status)
	}
}

// TestPinIgnoredWhenNotReady: a done job that still carries a Pin must
// not jump a ready job in List order — Pin only counts while ready.
func TestPinIgnoredWhenNotReady(t *testing.T) {
	s := newStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	ingest(t, s, Spec{ID: "a", CreatedAt: base})
	ingest(t, s, Spec{ID: "b", CreatedAt: base.Add(time.Second)})
	// Pin b while it is still ready, then finish it: the Pin field stays
	// on the job (SetStatus only rewrites state.json).
	if err := s.SetPins([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("b", State{Status: Done}); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("List = %d jobs, want 2", len(jobs))
	}
	if jobs[0].ID != "a" || jobs[1].ID != "b" {
		t.Fatalf("List order = %s, %s; the done pinned job must not jump the ready job", jobs[0].ID, jobs[1].ID)
	}
}
