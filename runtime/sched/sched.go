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
// reserved band.
type Params struct {
	Priorities       map[string]int
	AgingPerMinute   float64
	ReservationFloor int
	Reservations     []Reservation
}

// Task is one schedulable unit. Class is a key of Params.Priorities; an
// unknown class counts as "background". ReadySince is when the task last
// became ready.
type Task struct {
	ID         string
	Class      string
	Waiting    bool
	ReadySince time.Time
}

// Base returns the base priority of class; an unknown class counts as
// "background", and 0 if there is no "background" entry either.
func Base(p Params, class string) int {
	if v, ok := p.Priorities[class]; ok {
		return v
	}
	return p.Priorities["background"]
}

// Cap is the highest priority aging may reach: ReservationFloor - 1.
func Cap(p Params) int { return p.ReservationFloor - 1 }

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
// sorted by Effective descending, ties by earlier ReadySince then ID
// ascending; freeSlots <= 0 returns nil. It does not modify ready.
func Decide(p Params, now time.Time, ready []Task, freeSlots int) []string {
	if freeSlots <= 0 {
		return nil
	}
	tasks := make([]Task, len(ready))
	copy(tasks, ready)
	sort.SliceStable(tasks, func(i, j int) bool {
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

// --- Reserved capacity and lending (card M5.2b).
//
// Stubs only: the bodies are implemented by card M5.2c. The skipped tests
// in lend_test.go pin the rules M5.2c must follow: Floor is the smallest
// MinPriority in Reservations (ReservationFloor when empty) and Cap
// becomes Floor - 1; ReservedSlots gives the highest MinPriority to the
// highest slot IDs; Qualifies compares Effective against a threshold;
// Assign fills idle slots in Decide order and only lends a reserved slot
// while no ready task qualifies for its threshold; Reclaim takes back lent
// slots when a qualifying task has no idle slot of its own.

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
func (p Params) Floor() int { return 0 }

// ReservedSlots expands Reservations into one threshold per slot (slot ID
// -> threshold), highest MinPriority first, onto the slots with the
// highest IDs; unreserved slots are absent, and more reserved than slots
// are ignored.
func ReservedSlots(p Params, slots []Slot) map[int]int { return nil }

// Qualifies reports whether t reaches threshold at now:
// Effective(p, t, now) >= threshold.
func Qualifies(p Params, t Task, now time.Time, threshold int) bool { return false }

// Assign gives the idle slots to the ready tasks, taken in Decide order: a
// task that qualifies for an idle reserved slot takes the highest-
// threshold one it qualifies for, else the lowest-ID idle unreserved
// slot; with no idle unreserved slot it may be lent an idle reserved slot
// (lowest ID first, Preemptible true) only while no task in ready
// qualifies for that slot's threshold. Tasks with no slot are absent.
func Assign(p Params, now time.Time, ready []Task, slots []Slot) []Assignment { return nil }

// Reclaim returns the IDs (ascending) of the reserved slots that are
// Running and Preemptible and whose lent task must be taken back now: some
// ready task qualifies for the slot's threshold and no idle slot would
// take that task.
func Reclaim(p Params, now time.Time, ready []Task, slots []Slot) []int { return nil }
