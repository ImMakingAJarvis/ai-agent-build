package sched

import (
	"reflect"
	"testing"
	"time"
)

// These tests are written first (card M5.1b) and skipped until card M5.1c
// implements the package: each starts with the skip, so they compile now
// and run as-is once unskipped. The package is pure, so every test drives
// a simulated clock from the fixed base time t0 — no test reads the real
// wall clock.

var (
	t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	p0 = Params{
		Priorities: map[string]int{
			"voice":      100,
			"chat":       90,
			"fix":        70,
			"build":      50,
			"background": 20,
		},
		AgingPerMinute:   1,
		ReservationFloor: 90,
	}
)

func TestBaseDefaultMap(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	want := map[string]int{
		"voice":      100,
		"chat":       90,
		"fix":        70,
		"build":      50,
		"background": 20,
	}
	for class, base := range want {
		if got := Base(p0, class); got != base {
			t.Errorf("Base(%q) = %d, want %d", class, got, base)
		}
	}
	if got := Base(p0, "weird"); got != 20 {
		t.Errorf("Base(\"weird\") = %d, want 20 (unknown class = background)", got)
	}
}

func TestCap(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	if got := Cap(p0); got != 89 {
		t.Errorf("Cap() = %d, want 89 (ReservationFloor 90 - 1)", got)
	}
}

func TestEffectiveNoWait(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	tk := Task{ID: "b1", Class: "build", ReadySince: t0}
	if got := Effective(p0, tk, t0); got != 50 {
		t.Errorf("Effective(build, waited 0m) = %v, want 50", got)
	}
}

func TestEffectiveAges(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	tk := Task{ID: "b1", Class: "build", ReadySince: t0}
	if got := Effective(p0, tk, t0.Add(10*time.Minute)); got != 60 {
		t.Errorf("Effective(build, waited 10m) = %v, want 60", got)
	}
	if got := Effective(p0, tk, t0.Add(90*time.Second)); got != 51.5 {
		t.Errorf("Effective(build, waited 90s) = %v, want 51.5 (fractional minutes)", got)
	}
}

func TestEffectiveCapped(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	tk := Task{ID: "g1", Class: "background", ReadySince: t0}
	if got := Effective(p0, tk, t0.Add(1000*time.Minute)); got != 89 {
		t.Errorf("Effective(background, waited 1000m) = %v, want 89 (the cap, never >= 90)", got)
	}
}

func TestEffectiveBaseAboveCapUnchanged(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	for _, tc := range []struct {
		class string
		want  float64
	}{
		{"voice", 100},
		{"chat", 90},
	} {
		tk := Task{ID: tc.class, Class: tc.class, ReadySince: t0}
		if got := Effective(p0, tk, t0.Add(500*time.Minute)); got != tc.want {
			t.Errorf("Effective(%s, waited 500m) = %v, want %v (base above Cap stays unchanged)", tc.class, got, tc.want)
		}
	}
}

func TestEffectiveClockSkew(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	tk := Task{ID: "b1", Class: "build", ReadySince: t0}
	if got := Effective(p0, tk, t0.Add(-5*time.Minute)); got != 50 {
		t.Errorf("Effective(build, now before ReadySince) = %v, want 50 (counts as zero minutes)", got)
	}
}

func TestAgingNeverReachesChat(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	now := t0.Add(1000 * time.Minute)
	ready := []Task{
		{ID: "g1", Class: "background", ReadySince: t0}, // aged 1000m: 20 + 1000 -> 89
		{ID: "c1", Class: "chat", ReadySince: now},      // fresh: 90
	}
	got := Decide(p0, now, ready, 2)
	want := []string{"c1", "g1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %v, want %v (aged background 89 still loses to fresh chat 90)", got, want)
	}
}

func TestDecideOrder(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	ready := []Task{
		{ID: "f1", Class: "fix", ReadySince: t0},
		{ID: "b1", Class: "build", ReadySince: t0},
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "g1", Class: "background", ReadySince: t0},
	}
	got := Decide(p0, t0, ready, 4)
	want := []string{"v1", "f1", "b1", "g1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %v, want %v (all fresh, best first)", got, want)
	}
}

func TestDecideAgedBeatsFresh(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	now := t0.Add(30 * time.Minute)
	ready := []Task{
		{ID: "b1", Class: "build", ReadySince: t0}, // 50 + 30 = 80
		{ID: "f1", Class: "fix", ReadySince: now},  // 70
	}
	got := Decide(p0, now, ready, 2)
	want := []string{"b1", "f1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %v, want %v (build aged 30m = 80 beats fresh fix 70)", got, want)
	}
}

func TestDecideTieBreak(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	now := t0.Add(20 * time.Minute)
	// Equal effective priority (70): earlier ReadySince goes first.
	ready := []Task{
		{ID: "f1", Class: "fix", ReadySince: now},  // 70, ready at now
		{ID: "b1", Class: "build", ReadySince: t0}, // 50 + 20 = 70, ready earlier
	}
	got := Decide(p0, now, ready, 2)
	want := []string{"b1", "f1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %v, want %v (tie: earlier ReadySince first)", got, want)
	}
	// Full tie (same effective, same ReadySince): ID ascending.
	ready2 := []Task{
		{ID: "b2", Class: "build", ReadySince: t0}, // 50 + 20 = 70
		{ID: "b1", Class: "build", ReadySince: t0}, // 50 + 20 = 70
	}
	got2 := Decide(p0, now, ready2, 2)
	want2 := []string{"b1", "b2"}
	if !reflect.DeepEqual(got2, want2) {
		t.Errorf("Decide() = %v, want %v (full tie: ID ascending)", got2, want2)
	}
}

func TestDecideSlotsLimit(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	ready := []Task{
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "c1", Class: "chat", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0},
	}
	got := Decide(p0, t0, ready, 2)
	want := []string{"v1", "c1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide(freeSlots=2) = %v, want %v (first 2 of 3, best first)", got, want)
	}
	if got := Decide(p0, t0, ready, 0); got != nil {
		t.Errorf("Decide(freeSlots=0) = %v, want nil", got)
	}
	if got := Decide(p0, t0, ready, -1); got != nil {
		t.Errorf("Decide(freeSlots=-1) = %v, want nil", got)
	}
}

func TestDecideDoesNotMutate(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	ready := []Task{
		{ID: "g1", Class: "background", ReadySince: t0},
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "b1", Class: "build", ReadySince: t0},
	}
	before := make([]Task, len(ready))
	copy(before, ready)
	Decide(p0, t0, ready, 3)
	if !reflect.DeepEqual(before, ready) {
		t.Errorf("Decide() mutated ready: before %v, after %v", before, ready)
	}
}

func TestDecideSimulatedClock(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	tk := Task{ID: "b1", Class: "build", ReadySince: t0}
	prev := Effective(p0, tk, t0)
	for i := 1; i <= 200; i++ {
		now := t0.Add(time.Duration(i) * time.Minute)
		got := Effective(p0, tk, now)
		if got < prev {
			t.Fatalf("Effective decreased at %d min: %v < %v", i, got, prev)
		}
		prev = got
	}
	if prev != 89 {
		t.Errorf("Effective after 200 min = %v, want 89 (non-decreasing, ended at the cap)", prev)
	}
}

func TestDecideDeterministic(t *testing.T) {
	t.Skip("enabled by card m5-1c")
	now := t0.Add(10 * time.Minute)
	ready := []Task{
		{ID: "g1", Class: "background", ReadySince: t0.Add(5 * time.Minute)},
		{ID: "v1", Class: "voice", ReadySince: t0},
		{ID: "f1", Class: "fix", ReadySince: t0.Add(3 * time.Minute)},
		{ID: "b1", Class: "build", ReadySince: t0.Add(7 * time.Minute)},
		{ID: "c1", Class: "chat", ReadySince: t0.Add(2 * time.Minute)},
	}
	first := Decide(p0, now, ready, 3)
	for i := 0; i < 100; i++ {
		if got := Decide(p0, now, ready, 3); !reflect.DeepEqual(got, first) {
			t.Fatalf("Decide() not deterministic at iteration %d: %v != %v", i, got, first)
		}
	}
}
