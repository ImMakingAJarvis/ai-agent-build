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
