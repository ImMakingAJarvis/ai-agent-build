// Preemption (card M5.3b, tests first): the rules for taking a slot back
// from a running task. Card M5.3c implements the bodies; these stubs and
// the skipped tests in preempt_test.go pin the API. As the rest of the
// package, it is pure: no I/O, no clock reads, no goroutines — time is
// always passed in as now.
package sched

import "time"

// Candidate is a ready task that Assign (card M5.2b) did not place.
// WarmKV is true when the task's KV cache is still in a free-or-lendable
// slot or restorable cheaply; Resuming is true when it has run before
// (new tasks are false).
type Candidate struct {
	Task     Task
	WarmKV   bool
	Resuming bool
}

// Running is one task occupying a slot. Preemptible is true when it was
// lent into a reserved slot (Assign, card M5.2b).
type Running struct {
	Task        string
	Slot        int
	Class       string
	StartedAt   time.Time
	Preemptible bool
}

// Preemption is one slot taken back: Candidate preempts Victim in Slot.
// Reserved is true when the slot is reserved and the candidate qualifies
// for it; such a preemption ignores the swap budget.
type Preemption struct {
	Candidate string
	Slot      int
	Victim    string
	Reserved  bool
}

// Swaps maps a slot ID to the times of its recent non-reserved
// preemptions (the anti-thrash budget, card M5.3a).
type Swaps map[int][]time.Time

// SwapsLeft is the budget left for slot at now: SwapBudget minus the
// number of times in s[slot] with now-t < SwapWindowMs, never below 0.
func SwapsLeft(p Params, now time.Time, s Swaps, slot int) int { return 0 }

// RecordSwap returns a NEW map (the input is never modified) with now
// appended to s[slot] and every entry older than SwapWindowMs dropped
// from all slots.
func RecordSwap(p Params, now time.Time, s Swaps, slot int) Swaps { return nil }

// Order sorts the candidates best first: Effective descending; ties:
// WarmKV before cold, then Resuming before new, then earlier ReadySince,
// then ID ascending. It does not modify its input.
func Order(p Params, now time.Time, c []Candidate) []Candidate { return nil }

// Preempt picks the preemptions for the ready tasks Assign (M5.2b) did
// not place; the caller passes only those. It walks Order(ready); for
// each candidate it picks a victim among the running tasks not yet
// chosen, eligible when now-StartedAt >= MinRunMs and
// Effective(candidate) >= Base(victim.Class) + PriorityGap — a victim's
// priority is its base (running tasks do not age). Among eligible
// victims it takes the lowest base; ties: the most recently started
// (least work to throw away), then the lowest slot. A victim is chosen
// at most once; a candidate with no eligible victim is skipped. A victim
// whose slot is reserved (M5.2b) at a threshold the candidate qualifies
// for, and which is lent (Preemptible), preempts as Reserved: it is not
// limited by SwapsLeft, does not need the gap, and ignores MinRunMs.
// Everything else is non-reserved: allowed only while SwapsLeft(slot) >
// 0, counting the preemptions already chosen in this call for that
// slot. The result is in candidate order and Preempt never modifies its
// inputs.
func Preempt(p Params, now time.Time, ready []Candidate, running []Running, slots []Slot, s Swaps) []Preemption {
	return nil
}
