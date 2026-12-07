package sched

import (
	"reflect"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

func TestFromConfigDefaults(t *testing.T) {
	c := config.Default()
	p := FromConfig(c)
	want := map[string]int{
		"voice":      100,
		"chat":       90,
		"fix":        70,
		"build":      50,
		"background": 20,
	}
	for class, base := range want {
		if got := Base(p, class); got != base {
			t.Errorf("Base(%q) = %d, want %d (config default)", class, got, base)
		}
	}
	if got := Cap(p); got != 89 {
		t.Errorf("Cap() = %d, want 89 (default reservation floor 90 - 1)", got)
	}
	if got := p.AgingPerMinute; got != 0.5 {
		t.Errorf("AgingPerMinute = %v, want 0.5 (config default)", got)
	}
}

func TestFromConfigCopiesMap(t *testing.T) {
	c := config.Default()
	p := FromConfig(c)
	p.Priorities["voice"] = 1
	p.Priorities["newclass"] = 5
	delete(p.Priorities, "build")
	if got := c.Sched.Priorities["voice"]; got != 100 {
		t.Errorf("config voice = %d after mutating the Params map, want 100", got)
	}
	if _, ok := c.Sched.Priorities["build"]; !ok {
		t.Error("config lost \"build\" after deleting it from the Params map")
	}
	if _, ok := c.Sched.Priorities["newclass"]; ok {
		t.Error("config gained \"newclass\" after adding it to the Params map")
	}
	if got := len(c.Sched.Priorities); got != 5 {
		t.Errorf("config has %d classes after mutating the Params map, want 5", got)
	}
}

func TestTableOrderAndFormat(t *testing.T) {
	now := t0.Add(30 * time.Minute)
	// Given out of order on purpose: the lines must come back in
	// Decide's order, best first.
	ready := []Task{
		{ID: "b1", Class: "build", ReadySince: t0},                     // 50 + 30 = 80
		{ID: "g1", Class: "background", ReadySince: t0},                // 20 + 30 = 50
		{ID: "f1", Class: "fix", ReadySince: t0.Add(10 * time.Minute)}, // 70 + 20 = 90 -> 89
	}
	want := "f1 fix base=70 effective=89.0\n" +
		"b1 build base=50 effective=80.0\n" +
		"g1 background base=20 effective=50.0\n" +
		"cap=89 aging_per_minute=1.0 reservations=none\n" +
		"preempt gap=0 min_run_ms=0 swap_budget=0/0ms\n" +
		"context shared=false tokens=0 headroom=0 reply_reserve=0 capacity=-1\n"
	if got := p0.Table(now, ready); got != want {
		t.Errorf("Table() =\n%s\nwant\n%s", got, want)
	}
}

func TestFromConfigReservations(t *testing.T) {
	c := config.Default()
	p := FromConfig(c)
	want := []Reservation{{Slots: 1, MinPriority: 90}}
	if !reflect.DeepEqual(p.Reservations, want) {
		t.Errorf("Reservations = %v, want %v (config default)", p.Reservations, want)
	}
	if got := p.Floor(); got != 90 {
		t.Errorf("Floor() = %d, want 90 (config default)", got)
	}
}

func TestFromConfigCopiesReservations(t *testing.T) {
	c := config.Default()
	p := FromConfig(c)
	p.Reservations[0].MinPriority = 10
	p.Reservations[0].Slots = 7
	if got := c.Sched.Reservations[0].MinPriority; got != 90 {
		t.Errorf("config MinPriority = %d after mutating the Params slice, want 90", got)
	}
	if got := c.Sched.Reservations[0].Slots; got != 1 {
		t.Errorf("config Slots = %d after mutating the Params slice, want 1", got)
	}
	p.Reservations = append(p.Reservations, Reservation{Slots: 1, MinPriority: 80})
	if got := len(c.Sched.Reservations); got != 1 {
		t.Errorf("config has %d reservations after appending to the Params slice, want 1", got)
	}
}

func TestTableReservationsNone(t *testing.T) {
	// p0 has no Reservations: the line says so.
	want := "cap=89 aging_per_minute=1.0 reservations=none\n" +
		"preempt gap=0 min_run_ms=0 swap_budget=0/0ms\n" +
		"context shared=false tokens=0 headroom=0 reply_reserve=0 capacity=-1\n"
	if got := p0.Table(t0, nil); got != want {
		t.Errorf("Table() with no reservations =\n%swant\n%s", got, want)
	}
}

func TestFromConfigPreempt(t *testing.T) {
	c := config.Default()
	p := FromConfig(c)
	if got := p.PriorityGap; got != 20 {
		t.Errorf("PriorityGap = %d, want 20 (config default)", got)
	}
	if got := p.MinRunMs; got != 30000 {
		t.Errorf("MinRunMs = %d, want 30000 (config default)", got)
	}
	if got := p.SwapBudget; got != 3 {
		t.Errorf("SwapBudget = %d, want 3 (config default)", got)
	}
	if got := p.SwapWindowMs; got != 600000 {
		t.Errorf("SwapWindowMs = %d, want 600000 (config default)", got)
	}
}

func TestTablePreemptLine(t *testing.T) {
	// Defaults from the config: the preempt line names the anti-thrash
	// keys (card M5.3d) and the final line the context budget (M5.4d).
	p := FromConfig(config.Default())
	want := "cap=89 aging_per_minute=0.5 reservations=1@90\n" +
		"preempt gap=20 min_run_ms=30000 swap_budget=3/600000ms\n" +
		"context shared=true tokens=131072 headroom=4096 reply_reserve=8192 capacity=126976\n"
	if got := p.Table(t0, nil); got != want {
		t.Errorf("Table() with no ready tasks =\n%swant\n%s", got, want)
	}
}

func TestFromConfigContext(t *testing.T) {
	c := config.Default()
	p := FromConfig(c)
	if !p.SharedContext {
		t.Error("SharedContext = false, want true (config default)")
	}
	if got := p.ContextTokens; got != 131072 {
		t.Errorf("ContextTokens = %d, want 131072 (config default)", got)
	}
	if got := p.ContextHeadroom; got != 4096 {
		t.Errorf("ContextHeadroom = %d, want 4096 (config default)", got)
	}
	if got := p.ReplyReserve; got != 8192 {
		t.Errorf("ReplyReserve = %d, want 8192 (config default)", got)
	}
}

func TestTableContextLine(t *testing.T) {
	// Defaults from the config: the final line names the context budget
	// keys and the pool capacity (card M5.4d).
	p := FromConfig(config.Default())
	want := "cap=89 aging_per_minute=0.5 reservations=1@90\n" +
		"preempt gap=20 min_run_ms=30000 swap_budget=3/600000ms\n" +
		"context shared=true tokens=131072 headroom=4096 reply_reserve=8192 capacity=126976\n"
	if got := p.Table(t0, nil); got != want {
		t.Errorf("Table() with no ready tasks =\n%swant\n%s", got, want)
	}
}

func TestTableContextUnshared(t *testing.T) {
	// SharedContext off: the keys are shown unchanged, but the capacity
	// is -1 — no limit on the pool.
	p := FromConfig(config.Default())
	p.SharedContext = false
	want := "cap=89 aging_per_minute=0.5 reservations=1@90\n" +
		"preempt gap=20 min_run_ms=30000 swap_budget=3/600000ms\n" +
		"context shared=false tokens=131072 headroom=4096 reply_reserve=8192 capacity=-1\n"
	if got := p.Table(t0, nil); got != want {
		t.Errorf("Table() unshared =\n%swant\n%s", got, want)
	}
}
