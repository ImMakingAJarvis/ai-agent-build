// Package lease is a small capacity ledger: a book of leases on a fixed
// number of units, one 4090 meaning a capacity of 1 (ELR-1, M8.4d, card
// m8-4d). A tool marked NeedsGPU takes a lease before it runs (card
// m8-4e); the ledger decides who gets a unit and in what order.
//
// The Ledger grants units in FIFO wait order: an Acquire that finds a
// free unit takes it at once, and an Acquire that finds the capacity
// full joins a wait queue and blocks until a release hands its unit
// over to it or its context ends. A release frees exactly one unit of
// its name and, under the mutex, hands the freed unit to the oldest
// waiter, so a newcomer can never jump the queue. A second call to a
// release is a no-op, and the same name may hold two units at once.
//
// The ledger is a book of leases, not a memory budget: it tracks no
// sizes and evicts nothing. When the unified memory ledger
// (runtime/ledger, M7.3) grows a GPU capacity, the two can be folded
// together; that interplay is out of scope here.
package lease

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// ErrCapacity is returned by New when capacity is not a positive
// number. A capacity-0 ledger is meaningless: "no lease" is expressed
// by not building one (config's gpu_lease_capacity 0).
var ErrCapacity = errors.New("lease: capacity must be at least 1")

// Ledger is the book of leases on its capacity units.
type Ledger struct {
	mu       sync.Mutex
	capacity int
	holders  []string // one name per held unit, in grant order
	waiters  []*waiter
}

// waiter is one Acquire blocked on a unit. ch is closed when a release
// hands the unit over to it — the waiter is dequeued under the mutex
// at the same moment, so the closure of ch means "the unit is yours".
type waiter struct {
	name string
	ch   chan struct{}
}

// New returns a Ledger with capacity units. capacity must be positive.
func New(capacity int) (*Ledger, error) {
	if capacity <= 0 {
		return nil, fmt.Errorf("lease: New(%d): %w", capacity, ErrCapacity)
	}
	return &Ledger{capacity: capacity}, nil
}

// Acquire takes one unit of capacity for name, in FIFO wait order.
// With a free unit it returns at once; with the capacity full it
// blocks until a release hands its unit over or ctx is done, and then
// returns an error wrapping ctx.Err(). The returned release frees
// exactly one of name's units and wakes the next waiter; calling it a
// second time is a no-op. The same name may hold two units.
//
// If ctx ends at the same moment a release reaches this waiter, the
// lease is returned anyway — the unit has already been granted, and
// the caller can hand it back with release.
func (l *Ledger) Acquire(ctx context.Context, name string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("lease: %s: %w", name, err)
	}
	l.mu.Lock()
	if len(l.holders) < l.capacity {
		l.holders = append(l.holders, name)
		l.mu.Unlock()
		return l.release(name), nil
	}
	w := &waiter{name: name, ch: make(chan struct{})}
	l.waiters = append(l.waiters, w)
	l.mu.Unlock()

	select {
	case <-w.ch:
	case <-ctx.Done():
	}

	// The mutex is the arbiter of the race between a release reaching
	// this waiter and ctx ending: release dequeues the waiter before it
	// closes ch, so if this waiter is still queued, nothing was granted.
	l.mu.Lock()
	stillWaiting := false
	for i, x := range l.waiters {
		if x == w {
			stillWaiting = true
			l.waiters = append(l.waiters[:i], l.waiters[i+1:]...)
			break
		}
	}
	l.mu.Unlock()
	if stillWaiting {
		// ctx ended before a release reached this waiter: it gave up
		// the queue, took no unit, and the ledger is left as it was
		// found (apart from the waiter leaving).
		return nil, fmt.Errorf("lease: %s: %w", name, ctx.Err())
	}
	return l.release(name), nil
}

// release builds the closure Acquire returns: it frees exactly one of
// name's units and hands the freed unit to the oldest waiter, which
// holds it from this moment on. A second call is a no-op.
func (l *Ledger) release(name string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			for i, h := range l.holders {
				if h == name {
					l.holders = append(l.holders[:i], l.holders[i+1:]...)
					break
				}
			}
			if len(l.waiters) > 0 {
				w := l.waiters[0]
				l.waiters = l.waiters[1:]
				l.holders = append(l.holders, w.name)
				close(w.ch)
			}
		})
	}
}

// Holders returns the names of the current holders, sorted. A name
// that holds two units appears twice.
func (l *Ledger) Holders() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.holders))
	copy(out, l.holders)
	sort.Strings(out)
	return out
}

// Waiters returns how many Acquires are blocked on a unit.
func (l *Ledger) Waiters() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.waiters)
}
