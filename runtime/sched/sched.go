// Package sched is the pure scheduling decision for queued work (epic
// ELR-1, card M5.1b). It is deliberately free of I/O, clock reads and
// goroutines: time is always passed in as now, so tests can drive a
// simulated clock. Card M5.1c implements the bodies; M5.1b pins the API
// and the tests first.
package sched

import (
	"sort"
	"time"
)

// Params carries the scheduling knobs; it has the same meaning as
// config.Sched (card M5.1a): Priorities is the base priority per class,
// AgingPerMinute adds to a task's priority for every minute it has been
// ready, and ReservationFloor is the lowest reservation threshold — the
// aging cap is ReservationFloor - 1, so aged work never climbs into the
// reserved band. PriorityGap, MinRunMs, SwapBudget and SwapWindowMs are
// the anti-thrash preemption knobs (cards M5.3a/M5.3b). SharedContext,
// ContextTokens, ContextHeadroom and ReplyReserve are the context budget
// knobs (card M5.4b): with SharedContext on, every slot's KV cache draws
// on one pool of ContextTokens - ContextHeadroom tokens, and a tick needs
// its prompt plus ReplyReserve for its reply.
type Params struct {
	Priorities       map[string]int
	AgingPerMinute   float64
	ReservationFloor int
	Reservations     []Reservation
	PriorityGap      int
	MinRunMs         int
	SwapBudget       int
	SwapWindowMs     int
	SharedContext    bool
	ContextTokens    int
	ContextHeadroom  int
	ReplyReserve     int
}

// Task is one schedulable unit. Class is a key of Params.Priorities; an
// unknown class counts as "background". ReadySince is when the task last
// became ready. Pin is the owner's manual place in the ready queue
// (card m5-6a): 0 = not pinned, n>0 = the owner put it at position n
// (lower first); a pinned task goes before every unpinned one (Decide
// honours it from card m5-6b).
type Task struct {
	ID         string
	Class      string
	Waiting    bool
	ReadySince time.Time
	Pin        int
}

// Base returns the base priority of class; an unknown class counts as
// "background", and 0 if there is no "background" entry either.
func Base(p Params, class string) int {
	if v, ok := p.Priorities[class]; ok {
		return v
	}
	return p.Priorities["background"]
}

// Cap is the highest priority aging may reach: Floor() - 1.
func Cap(p Params) int { return p.Floor() - 1 }

// Effective is the task's priority at now: base plus AgingPerMinute per
// whole-or-fractional minute since ReadySince, never above Cap for
// aging; a class whose base is already above Cap keeps its base
// unchanged (aging never lowers a priority). now before ReadySince
// counts as zero minutes.
func Effective(p Params, t Task, now time.Time) float64 {
	base := float64(Base(p, t.Class))
	c := float64(Cap(p))
	if base >= c {
		return base
	}
	v := base + p.AgingPerMinute*now.Sub(t.ReadySince).Minutes()
	if v < base {
		v = base
	}
	if v > c {
		v = c
	}
	return v
}

// Decide picks the tasks to start now, best first: at most freeSlots IDs
// with the pinned tasks (Pin > 0) first — Pin ascending, ties by ID
// ascending — then every unpinned task sorted by Effective descending,
// ties by earlier ReadySince then ID ascending; freeSlots <= 0 returns
// nil. Effective ignores Pin. It does not modify ready.
func Decide(p Params, now time.Time, ready []Task, freeSlots int) []string {
	if freeSlots <= 0 {
		return nil
	}
	tasks := make([]Task, len(ready))
	copy(tasks, ready)
	sort.SliceStable(tasks, func(i, j int) bool {
		pinned := func(t Task) bool { return t.Pin > 0 }
		if pinned(tasks[i]) != pinned(tasks[j]) {
			return pinned(tasks[i])
		}
		if pinned(tasks[i]) { // both pinned: Pin ascending, then ID
			if tasks[i].Pin != tasks[j].Pin {
				return tasks[i].Pin < tasks[j].Pin
			}
			return tasks[i].ID < tasks[j].ID
		}
		ei := Effective(p, tasks[i], now)
		ej := Effective(p, tasks[j], now)
		if ei != ej {
			return ei > ej
		}
		if !tasks[i].ReadySince.Equal(tasks[j].ReadySince) {
			return tasks[i].ReadySince.Before(tasks[j].ReadySince)
		}
		return tasks[i].ID < tasks[j].ID
	})
	if freeSlots > len(tasks) {
		freeSlots = len(tasks)
	}
	ids := make([]string, 0, freeSlots)
	for _, t := range tasks[:freeSlots] {
		ids = append(ids, t.ID)
	}
	return ids
}

// --- Reserved capacity and lending (cards M5.2b/M5.2c).
//
// Floor is the smallest MinPriority in Reservations (ReservationFloor
// when the list is empty) and Cap is Floor - 1, so aged work never climbs
// into the reserved band. ReservedSlots gives the highest MinPriority
// thresholds to the highest slot IDs. Assign fills idle slots in Decide
// order: a task that qualifies for an idle reserved slot takes the
// highest-threshold one it qualifies for, else the lowest-ID idle
// unreserved slot; with no idle unreserved slot, a task that qualifies
// for nothing may be lent the lowest-ID idle reserved slot (Preemptible)
// only while no task in ready qualifies for its threshold. Reclaim names
// the lent slots that a qualifying ready task without an idle slot is
// waiting for.

// Reservation reserves capacity for work at or above MinPriority; Slots is
// how many slots it spans.
type Reservation struct {
	Slots       int
	MinPriority int
}

// Slot is one scheduling slot. Running: a task occupies it; Preemptible:
// that task was lent in (see Assign), so Reclaim may take the slot back.
type Slot struct {
	ID          int
	Running     bool
	Preemptible bool
}

// Assignment is one task given to one slot by Assign.
type Assignment struct {
	Task        string
	Slot        int
	Preemptible bool
}

// Floor is the smallest MinPriority in Reservations, or ReservationFloor
// when the list is empty. Cap (M5.1b) becomes Floor - 1.
func (p Params) Floor() int {
	if len(p.Reservations) == 0 {
		return p.ReservationFloor
	}
	f := p.Reservations[0].MinPriority
	for _, r := range p.Reservations[1:] {
		if r.MinPriority < f {
			f = r.MinPriority
		}
	}
	return f
}

// ReservedSlots expands Reservations into one threshold per slot (slot ID
// -> threshold), highest MinPriority first, onto the slots with the
// highest IDs; unreserved slots are absent, and more reserved than slots
// are ignored.
func ReservedSlots(p Params, slots []Slot) map[int]int {
	out := map[int]int{}
	if len(p.Reservations) == 0 || len(slots) == 0 {
		return out
	}
	// Expand each reservation into one threshold per slot it spans.
	var th []int
	for _, r := range p.Reservations {
		for i := 0; i < r.Slots; i++ {
			th = append(th, r.MinPriority)
		}
	}
	// Highest threshold first.
	sort.Sort(sort.Reverse(sort.IntSlice(th)))
	// Highest slot ID first.
	ids := make([]int, len(slots))
	for i, s := range slots {
		ids[i] = s.ID
	}
	sort.Sort(sort.Reverse(sort.IntSlice(ids)))
	// Pair the highest threshold onto the highest ID; extra thresholds
	// beyond the slot count are ignored.
	n := len(th)
	if n > len(ids) {
		n = len(ids)
	}
	for i := 0; i < n; i++ {
		out[ids[i]] = th[i]
	}
	return out
}

// Qualifies reports whether t reaches threshold at now:
// Effective(p, t, now) >= threshold.
func Qualifies(p Params, t Task, now time.Time, threshold int) bool {
	return Effective(p, t, now) >= float64(threshold)
}

// Assign gives the idle slots to the ready tasks, taken in Decide order: a
// task that qualifies for an idle reserved slot takes the highest-
// threshold one it qualifies for, else the lowest-ID idle unreserved
// slot; with no idle unreserved slot it may be lent an idle reserved slot
// (lowest ID first, Preemptible true) only while no task in ready
// qualifies for that slot's threshold. Tasks with no slot are absent.
// It works on a sorted copy of slots and never modifies its inputs.
func Assign(p Params, now time.Time, ready []Task, slots []Slot) []Assignment {
	sorted := make([]Slot, len(slots))
	copy(sorted, slots)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	reserved := ReservedSlots(p, slots)

	byID := make(map[string]Task, len(ready))
	for _, t := range ready {
		byID[t.ID] = t
	}
	occupied := make(map[int]bool, len(slots))
	for _, s := range sorted {
		if s.Running {
			occupied[s.ID] = true
		}
	}

	var out []Assignment
	for _, id := range Decide(p, now, ready, len(ready)) {
		t := byID[id]

		// The idle reserved slot with the highest threshold t qualifies
		// for (lowest ID wins a tie, slots are walked in ID order).
		bestSlot, bestTh := -1, -1
		for _, s := range sorted {
			if occupied[s.ID] {
				continue
			}
			th, isReserved := reserved[s.ID]
			if isReserved && Qualifies(p, t, now, th) && th > bestTh {
				bestSlot, bestTh = s.ID, th
			}
		}
		if bestSlot != -1 {
			occupied[bestSlot] = true
			out = append(out, Assignment{Task: id, Slot: bestSlot})
			continue
		}

		// Else the lowest-ID idle unreserved slot.
		if u := pickUnreserved(sorted, reserved, occupied); u != -1 {
			occupied[u] = true
			out = append(out, Assignment{Task: id, Slot: u})
			continue
		}

		// Lend: the lowest-ID idle reserved slot whose threshold no task
		// in ready qualifies for.
		for _, s := range sorted {
			if occupied[s.ID] {
				continue
			}
			th, isReserved := reserved[s.ID]
			if !isReserved {
				continue
			}
			waiting := false
			for _, r := range ready {
				if Qualifies(p, r, now, th) {
					waiting = true
					break
				}
			}
			if !waiting {
				occupied[s.ID] = true
				out = append(out, Assignment{Task: id, Slot: s.ID, Preemptible: true})
				break
			}
		}
	}
	return out
}

// pickUnreserved returns the lowest-ID slot of sorted that is not occupied
// and not reserved, or -1.
func pickUnreserved(sorted []Slot, reserved map[int]int, occupied map[int]bool) int {
	for _, s := range sorted {
		if !occupied[s.ID] {
			if _, isReserved := reserved[s.ID]; !isReserved {
				return s.ID
			}
		}
	}
	return -1
}

// Reclaim returns the IDs (ascending) of the reserved slots that are
// Running and Preemptible and whose lent task must be taken back now: some
// ready task qualifies for the slot's threshold and no idle slot would
// take that task.
func Reclaim(p Params, now time.Time, ready []Task, slots []Slot) []int {
	reserved := ReservedSlots(p, slots)

	// The ready tasks that an idle slot would take (per Assign); Assign
	// only ever fills idle slots, so a task without an assignment is one
	// no idle slot takes.
	taken := make(map[string]bool, len(ready))
	for _, a := range Assign(p, now, ready, slots) {
		taken[a.Task] = true
	}

	var out []int
	for _, s := range slots {
		if !s.Running || !s.Preemptible {
			continue
		}
		th, isReserved := reserved[s.ID]
		if !isReserved {
			continue
		}
		for _, t := range ready {
			if Qualifies(p, t, now, th) && !taken[t.ID] {
				out = append(out, s.ID)
				break
			}
		}
	}
	sort.Ints(out)
	return out
}
