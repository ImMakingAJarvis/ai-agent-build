package host

import (
	"sync"
	"time"
)

// Breaker window (docs/work-board/plugins-plan.md, "Breaker"): 5
// failures within 10 minutes trips the plugin; a tripped plugin behaves
// as disabled until its stored config changes or the host restarts
// (the breaker lives in memory, so a restart resets it for free).
const (
	breakerLimit  = 5
	breakerWindow = 10 * time.Minute
)

// breaker is the per-plugin failure breaker. record adds one failure
// and reports whether it tripped the breaker — exactly once per trip —
// so the host emits exactly one Publish and one Notify per trip.
type breaker struct {
	mu    sync.Mutex
	now   func() time.Time
	fails []time.Time
	open  bool
}

func newBreaker(now func() time.Time) *breaker {
	if now == nil {
		now = time.Now
	}
	return &breaker{now: now}
}

// record adds one failure at now and returns true if this failure is
// the one that tripped the breaker (failures at or after the trip do
// not re-trigger it).
func (b *breaker) record() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		return false
	}
	now := b.now()
	cutoff := now.Add(-breakerWindow)
	kept := b.fails[:0]
	for _, t := range b.fails {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	b.fails = append(kept, now)
	if len(b.fails) >= breakerLimit {
		b.open = true
		return true
	}
	return false
}

// isTripped reports whether the breaker is currently open.
func (b *breaker) isTripped() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.open
}

// reset clears the window and the trip (a stored-config change).
func (b *breaker) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = nil
	b.open = false
}
