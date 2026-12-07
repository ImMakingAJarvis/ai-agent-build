// FromConfig and Table (card M5.1d): one place turns the runtime config
// into sched.Params, so the loop and later cards never read the config's
// sched keys directly.
package sched

import (
	"fmt"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// FromConfig builds Params from a config's sched section: Priorities is
// copied into a new map and Reservations into a new slice, so mutating
// the returned Params never touches the config; AgingPerMinute is taken
// over unchanged and ReservationFloor is set to Sched.Floor(), so the
// Params' floor (M5.2c) is the same as the config's. The anti-thrash
// preemption keys (M5.3a) and the context budget keys (M5.4a) are copied
// straight over (cards M5.3d, M5.4d), so this is the one place the
// config's sched keys reach Params.
func FromConfig(c config.Config) Params {
	priorities := make(map[string]int, len(c.Sched.Priorities))
	for class, base := range c.Sched.Priorities {
		priorities[class] = base
	}
	reservations := make([]Reservation, 0, len(c.Sched.Reservations))
	for _, r := range c.Sched.Reservations {
		reservations = append(reservations, Reservation{Slots: r.Slots, MinPriority: r.MinPriority})
	}
	return Params{
		Priorities:       priorities,
		AgingPerMinute:   c.Sched.AgingPerMinute,
		ReservationFloor: c.Sched.Floor(),
		Reservations:     reservations,
		PriorityGap:      c.Sched.PriorityGap,
		MinRunMs:         c.Sched.MinRunMs,
		SwapBudget:       c.Sched.SwapBudget,
		SwapWindowMs:     c.Sched.SwapWindowMs,
		SharedContext:    c.Sched.SharedContext,
		ContextTokens:    c.Sched.ContextTokens,
		ContextHeadroom:  c.Sched.ContextHeadroom,
		ReplyReserve:     c.Sched.ReplyReserve,
	}
}

// Table renders the scheduling state at now for the ready list: one line
// per task, best first in Decide's order (freeSlots = len(ready), so
// every task gets a line) as '<id> <class> base=<n> effective=<x.x>'
// with one decimal, then 'cap=<n> aging_per_minute=<x>
// reservations=<slots>@<min_priority>,...' — the reservations in list
// order, or 'none' when the list is empty — and finally
// 'preempt gap=<n> min_run_ms=<n> swap_budget=<n>/<swap_window_ms>ms'
// (card M5.3d) and finally 'context shared=<true|false> tokens=<n>
// headroom=<n> reply_reserve=<n> capacity=<n>' (card M5.4d) — capacity
// is Capacity(p), so -1 when the shared context is off. An empty ready
// list yields just the last three lines.
func (p Params) Table(now time.Time, ready []Task) string {
	byID := make(map[string]Task, len(ready))
	for _, t := range ready {
		byID[t.ID] = t
	}
	var b strings.Builder
	for _, id := range Decide(p, now, ready, len(ready)) {
		t := byID[id]
		fmt.Fprintf(&b, "%s %s base=%d effective=%.1f\n",
			t.ID, t.Class, Base(p, t.Class), Effective(p, t, now))
	}
	fmt.Fprintf(&b, "cap=%d aging_per_minute=%.1f reservations=%s\n",
		Cap(p), p.AgingPerMinute, reservationsText(p))
	fmt.Fprintf(&b, "preempt gap=%d min_run_ms=%d swap_budget=%d/%dms\n",
		p.PriorityGap, p.MinRunMs, p.SwapBudget, p.SwapWindowMs)
	fmt.Fprintf(&b, "context shared=%v tokens=%d headroom=%d reply_reserve=%d capacity=%d\n",
		p.SharedContext, p.ContextTokens, p.ContextHeadroom, p.ReplyReserve, Capacity(p))
	return b.String()
}

// reservationsText renders Reservations as '<slots>@<min_priority>'
// entries joined by commas, or "none" when the list is empty.
func reservationsText(p Params) string {
	if len(p.Reservations) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(p.Reservations))
	for _, r := range p.Reservations {
		parts = append(parts, fmt.Sprintf("%d@%d", r.Slots, r.MinPriority))
	}
	return strings.Join(parts, ",")
}
