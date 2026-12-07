package sched

import (
	"reflect"
	"testing"
	"time"
)

// These tests pin the Explain API and the Pin field (card m5-6a) before
// card m5-6b implements them; every test skips until then. They reuse the
// package's fixed clock t0 and default Params p0 (card m5.1b: voice 100,
// chat 90, fix 70, build 50, background 20; AgingPerMinute 1; floor 90,
// so Cap 89). If a test description below contradicts the reason rules,
// the rules win.

// explainEntry finds the entry for id in got.
func explainEntry(t *testing.T, got []Entry, id string) Entry {
	t.Helper()
	for _, e := range got {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no entry for %q in %v", id, got)
	return Entry{}
}

func TestExplainEmpty(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	got := Explain(p0, t0, nil, 1)
	if got == nil {
		t.Fatal("Explain with no ready tasks: want an empty non-nil slice, got nil")
	}
	if len(got) != 0 {
		t.Fatalf("Explain with no ready tasks: want 0 entries, got %d", len(got))
	}
}

func TestExplainOrderMatchesDecide(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{
		{ID: "b1", Class: "build", ReadySince: t0.Add(-5 * time.Minute)},
		{ID: "v1", Class: "voice", ReadySince: t0.Add(-1 * time.Minute)},
		{ID: "f1", Class: "fix", ReadySince: t0.Add(-2 * time.Minute)},
		{ID: "bg1", Class: "background", ReadySince: t0.Add(-30 * time.Minute)},
		{ID: "c1", Class: "chat", ReadySince: t0.Add(-10 * time.Minute)},
	}
	got := Explain(p0, t0, ready, len(ready))
	want := Decide(p0, t0, ready, len(ready))
	if len(got) != len(want) {
		t.Fatalf("Explain returned %d entries, Decide %d ids", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("position %d: Explain order %q, Decide order %q", i+1, got[i].ID, id)
		}
		if got[i].Position != i+1 {
			t.Errorf("entry %d (ID %q): Position = %d, want %d", i, got[i].ID, got[i].Position, i+1)
		}
	}
}

func TestExplainReasonFirst(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{{ID: "b1", Class: "build", ReadySince: t0}}
	got := Explain(p0, t0, ready, 1)
	if len(got) != 1 {
		t.Fatalf("want 1 entry, got %d", len(got))
	}
	want := "build priority 50; first in line; starts now"
	if got[0].Reason != want {
		t.Errorf("Reason = %q, want %q", got[0].Reason, want)
	}
}

func TestExplainReasonAged(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{
		{ID: "f1", Class: "fix", ReadySince: t0},
		{ID: "b1", Class: "build", ReadySince: t0.Add(-7*time.Minute - 30*time.Second)},
	}
	got := Explain(p0, t0, ready, 1)
	e := explainEntry(t, got, "b1")
	if e.Position != 2 {
		t.Errorf("build Position = %d, want 2 (behind the fix task)", e.Position)
	}
	want := "build priority 50 + 7.5 aging (7 min waiting); behind f1: higher priority; waits for a free slot"
	if e.Reason != want {
		t.Errorf("Reason = %q, want %q", e.Reason, want)
	}
}

func TestExplainReasonCapped(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{{ID: "bg1", Class: "background", ReadySince: t0.Add(-1000 * time.Minute)}}
	got := Explain(p0, t0, ready, 1)
	if len(got) != 1 {
		t.Fatalf("want 1 entry, got %d", len(got))
	}
	want := "background priority 20 + 69.0 aging (1000 min waiting) (aging capped at 89); first in line; starts now"
	if got[0].Reason != want {
		t.Errorf("Reason = %q, want %q", got[0].Reason, want)
	}
}

func TestExplainReasonTieWaitingLonger(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	// Equal Effective (70) with different ReadySince: a build aged 20 min
	// meets a fresh fix.
	ready := []Task{
		{ID: "f1", Class: "fix", ReadySince: t0},
		{ID: "b1", Class: "build", ReadySince: t0.Add(-20 * time.Minute)},
	}
	got := Explain(p0, t0, ready, 1)
	if got[0].ID != "b1" {
		t.Fatalf("first in order = %q, want the longer-waiting build", got[0].ID)
	}
	want := "fix priority 70; behind b1: waiting longer; waits for a free slot"
	if got[1].Reason != want {
		t.Errorf("Reason = %q, want %q", got[1].Reason, want)
	}
}

func TestExplainReasonTieByID(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	// Identical Effective and ReadySince: the ID decides.
	ready := []Task{
		{ID: "b2", Class: "build", ReadySince: t0.Add(-3 * time.Minute)},
		{ID: "b1", Class: "build", ReadySince: t0.Add(-3 * time.Minute)},
	}
	got := Explain(p0, t0, ready, 1)
	if got[0].ID != "b1" {
		t.Fatalf("first in order = %q, want b1 (id tie-break)", got[0].ID)
	}
	want := "build priority 50 + 3.0 aging (3 min waiting); behind b1: tie broken by id; waits for a free slot"
	if got[1].Reason != want {
		t.Errorf("Reason = %q, want %q", got[1].Reason, want)
	}
}

func TestExplainReasonPinned(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{
		{ID: "bg1", Class: "background", Pin: 2, ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0},
	}
	got := Explain(p0, t0, ready, 2)
	if got[0].ID != "bg1" {
		t.Fatalf("first in order = %q, want the pinned bg1", got[0].ID)
	}
	wantPinned := "pinned at position 2; first in line; starts now"
	if got[0].Reason != wantPinned {
		t.Errorf("pinned Reason = %q, want %q", got[0].Reason, wantPinned)
	}
	wantFix := "fix priority 70; behind bg1: pinned ahead; starts now"
	if got[1].Reason != wantFix {
		t.Errorf("fix Reason = %q, want %q", got[1].Reason, wantFix)
	}
}

func TestExplainUnknownClass(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{{ID: "w1", Class: "weird", ReadySince: t0}}
	got := Explain(p0, t0, ready, 1)
	if len(got) != 1 {
		t.Fatalf("want 1 entry, got %d", len(got))
	}
	want := "weird (unknown class, counts as background) priority 20; first in line; starts now"
	if got[0].Reason != want {
		t.Errorf("Reason = %q, want %q", got[0].Reason, want)
	}
}

func TestExplainStartsCount(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "c1", Class: "chat", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0},
	}
	got := Explain(p0, t0, ready, 2)
	if len(got) != 3 {
		t.Fatalf("want 3 entries, got %d", len(got))
	}
	wantStarts := []bool{true, true, false}
	for i, want := range wantStarts {
		if got[i].Starts != want {
			t.Errorf("entry %d (ID %q): Starts = %v, want %v", i, got[i].ID, got[i].Starts, want)
		}
	}
}

func TestExplainDoesNotModifyInput(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	ready := []Task{
		{ID: "bg1", Class: "background", Pin: 1, ReadySince: t0.Add(-900 * time.Minute)},
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "b1", Class: "build", ReadySince: t0.Add(-2 * time.Minute)},
	}
	snapshot := make([]Task, len(ready))
	copy(snapshot, ready)
	Explain(p0, t0, ready, 1)
	if !reflect.DeepEqual(ready, snapshot) {
		t.Errorf("Explain modified its input: before %v, after %v", snapshot, ready)
	}
}

func TestDecidePinFirst(t *testing.T) {
	t.Skip("enabled by card m5-6b")
	// A pinned task beats every unpinned one, even a fresh voice.
	got := Decide(p0, t0, []Task{
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "bg1", Class: "background", Pin: 1, ReadySince: t0.Add(-10 * time.Minute)},
	}, 2)
	if want := []string{"bg1", "v1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("pinned background vs fresh voice: got %v, want %v", got, want)
	}
	// Two pinned: the lower Pin goes first.
	got = Decide(p0, t0, []Task{
		{ID: "b3", Class: "build", Pin: 3, ReadySince: t0},
		{ID: "b1", Class: "build", Pin: 1, ReadySince: t0},
	}, 2)
	if want := []string{"b1", "b3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("two pinned, lower Pin first: got %v, want %v", got, want)
	}
	// Pins tie: ID order.
	got = Decide(p0, t0, []Task{
		{ID: "b2", Class: "build", Pin: 2, ReadySince: t0},
		{ID: "b1", Class: "build", Pin: 2, ReadySince: t0},
	}, 2)
	if want := []string{"b1", "b2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("pins tie, ID order: got %v, want %v", got, want)
	}
}
