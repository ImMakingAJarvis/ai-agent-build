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
// copied into a new map, so mutating the returned Params never touches
// the config, and AgingPerMinute and ReservationFloor are taken over
// unchanged.
func FromConfig(c config.Config) Params {
	priorities := make(map[string]int, len(c.Sched.Priorities))
	for class, base := range c.Sched.Priorities {
		priorities[class] = base
	}
	return Params{
		Priorities:       priorities,
		AgingPerMinute:   c.Sched.AgingPerMinute,
		ReservationFloor: c.Sched.ReservationFloor,
	}
}

// Table renders the scheduling state at now for the ready list: one line
// per task, best first in Decide's order (freeSlots = len(ready), so
// every task gets a line) as '<id> <class> base=<n> effective=<x.x>'
// with one decimal, then a final line 'cap=<n> aging_per_minute=<x>'.
// An empty ready list yields just the final line.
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
	fmt.Fprintf(&b, "cap=%d aging_per_minute=%.1f\n", Cap(p), p.AgingPerMinute)
	return b.String()
}
