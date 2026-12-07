package sched

import (
	"reflect"
	"testing"
	"time"
)

// These tests were written first (card M5.3b); card M5.3c implements the
// preemption and swap-budget rules and unskips them. As in sched_test.go
// every test drives the simulated clock from the fixed base time t0.

// pq is p0 (sched_test.go) plus the preemption knobs: one reservation of
// one slot at minimum priority 90 (which lands on the highest slot ID),
// priority gap 20, a 30 s minimum run, and a swap budget of 2 per
// 10-minute window.
var pq = Params{
	Priorities: map[string]int{
		"voice":      100,
		"chat":       90,
		"fix":        70,
		"build":      50,
		"background": 20,
	},
	AgingPerMinute:   1,
	ReservationFloor: 90,
	Reservations:     []Reservation{{1, 90}},
	PriorityGap:      20,
	MinRunMs:         30000,
	SwapBudget:       2,
	SwapWindowMs:     600000,
}

// copySwaps is a deep copy of s, for the no-mutation checks.
func copySwaps(s Swaps) Swaps {
	out := make(Swaps, len(s))
	for k, v := range s {
		c := make([]time.Time, len(v))
		copy(c, v)
		out[k] = c
	}
	return out
}

func TestSwapsLeft(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	if got := SwapsLeft(pq, t0, Swaps{}, 0); got != 2 {
		t.Errorf("SwapsLeft(no swaps) = %d, want 2 (the full budget)", got)
	}
	s1 := Swaps{0: {t0.Add(-1 * time.Minute)}}
	if got := SwapsLeft(pq, t0, s1, 0); got != 1 {
		t.Errorf("SwapsLeft(one swap 1m ago) = %d, want 1 (inside the 10m window)", got)
	}
	s2 := Swaps{0: {t0.Add(-1 * time.Minute), t0.Add(-2 * time.Minute)}}
	if got := SwapsLeft(pq, t0, s2, 0); got != 0 {
		t.Errorf("SwapsLeft(two swaps in the window) = %d, want 0 (budget exhausted)", got)
	}
	s3 := Swaps{0: {t0.Add(-11 * time.Minute), t0.Add(-12 * time.Minute)}}
	if got := SwapsLeft(pq, t0, s3, 0); got != 2 {
		t.Errorf("SwapsLeft(two swaps 11m+ ago) = %d, want 2 (outside the window)", got)
	}
	s4 := Swaps{1: {t0.Add(-1 * time.Minute), t0.Add(-2 * time.Minute)}}
	if got := SwapsLeft(pq, t0, s4, 0); got != 2 {
		t.Errorf("SwapsLeft(other slots full) = %d, want 2 (other slots do not count)", got)
	}
}

func TestRecordSwapImmutable(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	s := Swaps{
		0: {t0.Add(-11 * time.Minute), t0.Add(-1 * time.Minute)},
		1: {t0.Add(-30 * time.Second)},
	}
	orig := copySwaps(s)
	got := RecordSwap(pq, t0, s, 2)
	if !reflect.DeepEqual(s, orig) {
		t.Errorf("RecordSwap modified its input: now %v, was %v", s, orig)
	}
	want := Swaps{
		0: {t0.Add(-1 * time.Minute)},
		1: {t0.Add(-30 * time.Second), t0},
		2: {t0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("RecordSwap(slot 2) = %v, want %v (now appended, the 11-minute entry dropped from every slot)", got, want)
	}
}

func TestOrderWarmBeforeCold(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	cold := Candidate{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}
	warm := Candidate{Task: Task{ID: "c2", Class: "chat", ReadySince: t0}, WarmKV: true}
	got := Order(pq, t0, []Candidate{cold, warm})
	if !reflect.DeepEqual(got, []Candidate{warm, cold}) {
		t.Errorf("Order(equal effective, one warm) = %v, want the warm one first", got)
	}
}

func TestOrderResumingBeforeNew(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	n := Candidate{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}
	r := Candidate{Task: Task{ID: "c2", Class: "chat", ReadySince: t0}, Resuming: true}
	got := Order(pq, t0, []Candidate{n, r})
	if !reflect.DeepEqual(got, []Candidate{r, n}) {
		t.Errorf("Order(equal effective, neither warm, one resuming) = %v, want the resuming one first", got)
	}
}

func TestOrderThenAgeThenID(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	// Chat's base 90 is above the cap, so both have the same effective 90
	// no matter how long they waited: the earlier ReadySince comes first.
	old := Candidate{Task: Task{ID: "c1", Class: "chat", ReadySince: t0.Add(-30 * time.Minute)}}
	fresh := Candidate{Task: Task{ID: "c2", Class: "chat", ReadySince: t0}}
	got := Order(pq, t0, []Candidate{fresh, old})
	if !reflect.DeepEqual(got, []Candidate{old, fresh}) {
		t.Errorf("Order(equal effective) = %v, want the earlier ReadySince first", got)
	}
	// Everything else equal: ID ascending.
	b2 := Candidate{Task: Task{ID: "b2", Class: "build", ReadySince: t0}}
	b1 := Candidate{Task: Task{ID: "b1", Class: "build", ReadySince: t0}}
	got2 := Order(pq, t0, []Candidate{b2, b1})
	if !reflect.DeepEqual(got2, []Candidate{b1, b2}) {
		t.Errorf("Order(all else equal) = %v, want ID ascending", got2)
	}
}

func TestOrderEffectiveBeatsWarm(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	coldChat := Candidate{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}              // effective 90
	warmFix := Candidate{Task: Task{ID: "f1", Class: "fix", ReadySince: t0.Add(-10 * time.Minute)}, WarmKV: true} // effective 80
	got := Order(pq, t0, []Candidate{warmFix, coldChat})
	if !reflect.DeepEqual(got, []Candidate{coldChat, warmFix}) {
		t.Errorf("Order(90 cold vs 80 warm) = %v, want the higher effective first", got)
	}
}

func TestPreemptGapMet(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	running := []Running{{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	want := []Preemption{{Candidate: "c1", Slot: 0, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(90 vs 50, gap 20) = %v, want %v", got, want)
	}
}

func TestPreemptGapNotMet(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "f1", Class: "fix", ReadySince: t0}}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	// 70 < 70+20: a fix never preempts a fix.
	running := []Running{{Task: "f2", Slot: 0, Class: "fix", StartedAt: t0.Add(-60 * time.Second)}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); got != nil {
		t.Errorf("Preempt(70 vs 70, gap 20) = %v, want nil", got)
	}
	// 70 >= 50+20: the boundary is inclusive.
	running = []Running{{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	want := []Preemption{{Candidate: "f1", Slot: 0, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(70 vs 50, gap 20) = %v, want %v (boundary inclusive)", got, want)
	}
}

func TestPreemptMinRun(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	// 10 s < 30 s minimum run: nothing to preempt.
	running := []Running{{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-10 * time.Second)}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); got != nil {
		t.Errorf("Preempt(victim 10s in) = %v, want nil", got)
	}
	// 30 s: the boundary is inclusive.
	running = []Running{{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-30 * time.Second)}}
	want := []Preemption{{Candidate: "c1", Slot: 0, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(victim 30s in) = %v, want %v (boundary inclusive)", got, want)
	}
}

func TestPreemptNeverEqualOrHigher(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	running := []Running{{Task: "c2", Slot: 0, Class: "chat", StartedAt: t0.Add(-60 * time.Second)}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); got != nil {
		t.Errorf("Preempt(90 vs 90, gap 20) = %v, want nil (never equal or higher)", got)
	}
}

func TestPreemptAgedCandidateUsesEffective(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	// The candidate aged 20 min at 1/min: base 50, effective 70.
	ready := []Candidate{{Task: Task{ID: "b1", Class: "build", ReadySince: t0.Add(-20 * time.Minute)}}}
	running := []Running{{Task: "b2", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	want := []Preemption{{Candidate: "b1", Slot: 0, Victim: "b2", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(aged 70 vs base 50) = %v, want %v (the candidate's effective, not its base, is compared)", got, want)
	}
}

func TestPreemptLowestVictimFirst(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	running := []Running{
		{Task: "f1", Slot: 0, Class: "fix", StartedAt: t0.Add(-60 * time.Second)},
		{Task: "b1", Slot: 1, Class: "build", StartedAt: t0.Add(-60 * time.Second)},
	}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1, Running: true}, {ID: 2}}
	want := []Preemption{{Candidate: "c1", Slot: 1, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(fix and build running) = %v, want %v (the lowest base is the victim)", got, want)
	}
}

func TestPreemptVictimTieMostRecentStart(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	running := []Running{
		{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)},
		{Task: "b2", Slot: 1, Class: "build", StartedAt: t0.Add(-120 * time.Second)},
	}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1, Running: true}, {ID: 2}}
	want := []Preemption{{Candidate: "c1", Slot: 0, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(two builds, 60s and 120s in) = %v, want %v (the most recently started)", got, want)
	}
}

func TestPreemptOneVictimOnce(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{
		{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}},
		{Task: Task{ID: "c2", Class: "chat", ReadySince: t0}},
	}
	running := []Running{{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	want := []Preemption{{Candidate: "c1", Slot: 0, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(two chats, one build) = %v, want %v (a victim is chosen once)", got, want)
	}
}

func TestPreemptBudgetSuspends(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	// Two recorded on slot 0 exhaust its budget: nothing preempts there.
	s := Swaps{0: {t0.Add(-1 * time.Minute), t0.Add(-2 * time.Minute)}}
	running := []Running{{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}}
	if got := Preempt(pq, t0, ready, running, slots, s); got != nil {
		t.Errorf("Preempt(slot 0 budget exhausted) = %v, want nil", got)
	}
	// Slot 1 has nothing recorded: allowed.
	running = []Running{{Task: "b2", Slot: 1, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	want := []Preemption{{Candidate: "c1", Slot: 1, Victim: "b2", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(slot 1 budget free) = %v, want %v", got, want)
	}
}

func TestPreemptBudgetPerSlotChoice(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	p := pq
	p.SwapBudget = 1
	s := Swaps{0: {t0.Add(-1 * time.Minute)}}
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	running := []Running{
		{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)},
		{Task: "b2", Slot: 2, Class: "build", StartedAt: t0.Add(-60 * time.Second)},
	}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}, {ID: 2, Running: true}}
	// Slot 0's single swap is spent; slot 2's is not: the victim is on 2.
	want := []Preemption{{Candidate: "c1", Slot: 2, Victim: "b2", Reserved: false}}
	if got := Preempt(p, t0, ready, running, slots, s); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(budget 1, spent on slot 0) = %v, want %v (the victim is on slot 2)", got, want)
	}
}

func TestPreemptReservedIgnoresBudget(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	// Slot 1 is the reserved slot (threshold 90); the build there was lent
	// in and has run only 5 s. Slot 1's budget is exhausted, but lent work
	// yields to qualifying work anyway.
	running := []Running{{Task: "b1", Slot: 1, Class: "build", StartedAt: t0.Add(-5 * time.Second), Preemptible: true}}
	slots := []Slot{{ID: 0}, {ID: 1, Running: true, Preemptible: true}}
	s := Swaps{1: {t0.Add(-1 * time.Minute), t0.Add(-2 * time.Minute)}}
	want := []Preemption{{Candidate: "c1", Slot: 1, Victim: "b1", Reserved: true}}
	if got := Preempt(pq, t0, ready, running, slots, s); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(lent victim, exhausted budget) = %v, want %v (reserved ignores the budget)", got, want)
	}
}

func TestPreemptReservedNotLentUsesBudget(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{{Task: Task{ID: "c1", Class: "chat", ReadySince: t0}}}
	// The build on the reserved slot 1 was not lent in: the normal rules
	// apply, and the result is not Reserved.
	running := []Running{{Task: "b1", Slot: 1, Class: "build", StartedAt: t0.Add(-60 * time.Second)}}
	slots := []Slot{{ID: 0}, {ID: 1, Running: true}}
	want := []Preemption{{Candidate: "c1", Slot: 1, Victim: "b1", Reserved: false}}
	if got := Preempt(pq, t0, ready, running, slots, Swaps{}); !reflect.DeepEqual(got, want) {
		t.Errorf("Preempt(non-lent victim on a reserved slot) = %v, want %v", got, want)
	}
	// ...and the budget limits it: exhausted, nothing preempts.
	s := Swaps{1: {t0.Add(-1 * time.Minute), t0.Add(-2 * time.Minute)}}
	if got := Preempt(pq, t0, ready, running, slots, s); got != nil {
		t.Errorf("Preempt(non-lent victim, exhausted budget) = %v, want nil", got)
	}
}

func TestPreemptDeterministicNoMutate(t *testing.T) {
	t.Skip("enabled by card m5-3c")
	ready := []Candidate{
		{Task: Task{ID: "c2", Class: "chat", ReadySince: t0}},
		{Task: Task{ID: "c1", Class: "chat", ReadySince: t0.Add(-5 * time.Minute)}, WarmKV: true},
		{Task: Task{ID: "f1", Class: "fix", ReadySince: t0}},
	}
	running := []Running{
		{Task: "b1", Slot: 0, Class: "build", StartedAt: t0.Add(-60 * time.Second)},
		{Task: "b2", Slot: 1, Class: "build", StartedAt: t0.Add(-120 * time.Second)},
		{Task: "b3", Slot: 2, Class: "build", StartedAt: t0.Add(-60 * time.Second), Preemptible: true},
	}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1, Running: true}, {ID: 2, Running: true, Preemptible: true}}
	s := Swaps{0: {t0.Add(-2 * time.Minute)}, 2: {t0.Add(-11 * time.Minute)}}

	ready0 := make([]Candidate, len(ready))
	copy(ready0, ready)
	running0 := make([]Running, len(running))
	copy(running0, running)
	slots0 := make([]Slot, len(slots))
	copy(slots0, slots)
	s0 := copySwaps(s)

	var first []Preemption
	for i := 0; i < 100; i++ {
		got := Preempt(pq, t0, ready, running, slots, s)
		if i == 0 {
			first = got
		} else if !reflect.DeepEqual(got, first) {
			t.Fatalf("call %d = %v, want the same as the first %v", i, got, first)
		}
	}
	if !reflect.DeepEqual(ready, ready0) {
		t.Errorf("Preempt modified ready: now %v, was %v", ready, ready0)
	}
	if !reflect.DeepEqual(running, running0) {
		t.Errorf("Preempt modified running: now %v, was %v", running, running0)
	}
	if !reflect.DeepEqual(slots, slots0) {
		t.Errorf("Preempt modified slots: now %v, was %v", slots, slots0)
	}
	if !reflect.DeepEqual(s, s0) {
		t.Errorf("Preempt modified the Swaps map: now %v, was %v", s, s0)
	}
}
