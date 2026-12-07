package sched

import (
	"reflect"
	"testing"
	"time"
)

// These tests were written first (card M5.2b) and skipped until card
// M5.2c implements Floor, ReservedSlots, Qualifies, Assign and Reclaim.
// They pin the reserved-capacity and lending rules; as in sched_test.go
// every test drives the simulated clock from the fixed base time t0.

// pl is p0 (sched_test.go) plus one reservation: one slot at minimum
// priority 90, which lands on the highest slot ID (ReservedSlots rule).
var pl = Params{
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
}

func TestFloorFromReservations(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	p := pl
	p.Reservations = []Reservation{{1, 100}, {1, 90}}
	if got := p.Floor(); got != 90 {
		t.Errorf("Floor() = %d, want 90 (smallest MinPriority)", got)
	}
	pe := p0 // no reservations
	pe.ReservationFloor = 80
	if got := pe.Floor(); got != 80 {
		t.Errorf("Floor() with no reservations = %d, want 80 (ReservationFloor)", got)
	}
	if got := Cap(pe); got != 79 {
		t.Errorf("Cap() = %d, want 79 (Floor 80 - 1)", got)
	}
}

func TestReservedSlotsHighestIDs(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	slots := []Slot{{ID: 0}, {ID: 1}, {ID: 2}}
	if got := ReservedSlots(pl, slots); !reflect.DeepEqual(got, map[int]int{2: 90}) {
		t.Errorf("ReservedSlots(slots 0,1,2, [{1,90}]) = %v, want {2:90} (highest ID)", got)
	}
	p := pl
	p.Reservations = []Reservation{{1, 100}, {1, 90}}
	if got := ReservedSlots(p, slots); !reflect.DeepEqual(got, map[int]int{2: 100, 1: 90}) {
		t.Errorf("ReservedSlots(slots 0,1,2, [{1,100},{1,90}]) = %v, want {2:100,1:90} (highest first)", got)
	}
}

func TestQualifies(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	chat := Task{ID: "c1", Class: "chat", ReadySince: t0}
	if !Qualifies(pl, chat, t0, 90) {
		t.Errorf("Qualifies(fresh chat, 90) = false, want true (base 90 reaches the threshold)")
	}
	fix := Task{ID: "f1", Class: "fix", ReadySince: t0}
	if Qualifies(pl, fix, t0, 90) {
		t.Errorf("Qualifies(fresh fix, 90) = true, want false (base 70 < 90)")
	}
	aged := Task{ID: "g1", Class: "background", ReadySince: t0}
	now := t0.Add(1000 * time.Minute)
	if Qualifies(pl, aged, now, 90) {
		t.Errorf("Qualifies(background aged 1000m = 89, 90) = true, want false (capped under the floor)")
	}
}

func TestAssignQualifyingPrefersReserved(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{
		{ID: "c1", Class: "chat", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0},
	}
	slots := []Slot{{ID: 0}, {ID: 1}} // 1 reserved at 90
	want := []Assignment{
		{Task: "c1", Slot: 1, Preemptible: false},
		{Task: "f1", Slot: 0, Preemptible: false},
	}
	if got := Assign(pl, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Assign() = %v, want %v (chat qualifies for 90 -> reserved 1; fix -> unreserved 0)", got, want)
	}
}

func TestAssignLendIdleReserved(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{{ID: "b1", Class: "build", ReadySince: t0}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}} // 1 reserved at 90, idle
	want := []Assignment{{Task: "b1", Slot: 1, Preemptible: true}}
	if got := Assign(pl, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Assign() = %v, want %v (no idle unreserved slot, nothing qualifies for 90 -> lend)", got, want)
	}
}

func TestAssignNoLendWhileQualifyingReady(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{
		{ID: "c1", Class: "chat", ReadySince: t0},
		{ID: "b1", Class: "build", ReadySince: t0},
	}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1}} // 1 reserved at 90, idle
	want := []Assignment{{Task: "c1", Slot: 1, Preemptible: false}}
	if got := Assign(pl, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Assign() = %v, want %v (chat takes reserved 1; build waits, no lend while a qualifier is ready)", got, want)
	}
}

func TestAssignUnreservedFirst(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{{ID: "f1", Class: "fix", ReadySince: t0}}
	slots := []Slot{{ID: 0}, {ID: 1}} // 1 reserved at 90
	want := []Assignment{{Task: "f1", Slot: 0, Preemptible: false}}
	if got := Assign(pl, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Assign() = %v, want %v (fix does not qualify -> lowest-ID idle unreserved slot)", got, want)
	}
}

func TestAssignSkipsRunningSlots(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{{ID: "c1", Class: "chat", ReadySince: t0}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1, Running: true}}
	if got := Assign(pl, t0, ready, slots); got != nil {
		t.Errorf("Assign() = %v, want nil (all slots running)", got)
	}
}

func TestAssignNoReservations(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "c1", Class: "chat", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0},
	}
	slots := []Slot{{ID: 0}, {ID: 1}}
	want := []Assignment{
		{Task: "v1", Slot: 0, Preemptible: false},
		{Task: "c1", Slot: 1, Preemptible: false},
	}
	if got := Assign(p0, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Assign() = %v, want %v (no reservations: the two best tasks, none lent, fix waits)", got, want)
	}
}

func TestAssignTwoTiers(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	p := pl
	p.Reservations = []Reservation{{1, 100}, {1, 90}}
	ready := []Task{
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "c1", Class: "chat", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0},
	}
	slots := []Slot{{ID: 0}, {ID: 1}, {ID: 2}} // 2 reserved at 100, 1 at 90
	want := []Assignment{
		{Task: "v1", Slot: 2, Preemptible: false},
		{Task: "c1", Slot: 1, Preemptible: false},
		{Task: "f1", Slot: 0, Preemptible: false},
	}
	if got := Assign(p, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Assign() = %v, want %v (two tiers: voice -> 100 slot, chat -> 90 slot, fix unreserved)", got, want)
	}
}

func TestReclaimLentSlot(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{{ID: "c1", Class: "chat", ReadySince: t0}}
	slots := []Slot{{ID: 0, Running: true}, {ID: 1, Running: true, Preemptible: true}}
	want := []int{1}
	if got := Reclaim(pl, t0, ready, slots); !reflect.DeepEqual(got, want) {
		t.Errorf("Reclaim() = %v, want %v (chat qualifies for 90, no idle slot -> lent slot 1 is taken back)", got, want)
	}
}

func TestReclaimNeverTakesOwnSlot(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{{ID: "c1", Class: "chat", ReadySince: t0}}
	slots := []Slot{{ID: 1, Running: true}} // reserved at 90, but its task was not lent in
	if got := Reclaim(pl, t0, ready, slots); got != nil {
		t.Errorf("Reclaim() = %v, want nil (slot 1 not Preemptible: never take a slot back from its own task)", got)
	}
}

func TestReclaimNotNeededWithIdleSlot(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	ready := []Task{{ID: "c1", Class: "chat", ReadySince: t0}}
	slots := []Slot{{ID: 0}, {ID: 1, Running: true, Preemptible: true}}
	if got := Reclaim(pl, t0, ready, slots); got != nil {
		t.Errorf("Reclaim() = %v, want nil (chat would take idle slot 0, so no reclaim is needed)", got)
	}
}

func TestAssignDeterministicNoMutate(t *testing.T) {
	t.Skip("enabled by card m5-2c")
	now := t0.Add(10 * time.Minute)
	ready := []Task{
		{ID: "g1", Class: "background", ReadySince: t0.Add(5 * time.Minute)},
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0.Add(3 * time.Minute)},
		{ID: "b1", Class: "build", ReadySince: t0.Add(7 * time.Minute)},
		{ID: "c1", Class: "chat", ReadySince: t0.Add(2 * time.Minute)},
	}
	slots := []Slot{{ID: 0}, {ID: 1}, {ID: 2}}
	before := make([]Task, len(ready))
	copy(before, ready)
	first := Assign(pl, now, ready, slots)
	for i := 0; i < 100; i++ {
		if got := Assign(pl, now, ready, slots); !reflect.DeepEqual(got, first) {
			t.Fatalf("Assign() not deterministic at iteration %d: %v != %v", i, got, first)
		}
	}
	if !reflect.DeepEqual(before, ready) {
		t.Errorf("Assign() mutated ready: before %v, after %v", before, ready)
	}
}
