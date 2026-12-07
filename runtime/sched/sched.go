// Package sched is the pure scheduling decision for queued work (epic
// ELR-1, card M5.1b). It is deliberately free of I/O, clock reads and
// goroutines: time is always passed in as now, so tests can drive a
// simulated clock. Card M5.1c implements the bodies; M5.1b pins the API
// and the tests first.
package sched

import "time"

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
// "background". (M5.1c implements it.)
func Base(p Params, class string) int { return 0 }

// Cap is the highest priority aging may reach: ReservationFloor - 1.
// (M5.1c implements it.)
func Cap(p Params) int { return 0 }

// Effective is the task's priority at now: base plus AgingPerMinute per
// whole-or-fractional minute since ReadySince, never above Cap for
// aging; a class whose base is already above Cap keeps its base
// unchanged (aging never lowers a priority). now before ReadySince
// counts as zero minutes. (M5.1c implements it.)
func Effective(p Params, t Task, now time.Time) float64 { return 0 }

// Decide picks the tasks to start now, best first: at most freeSlots IDs
// sorted by Effective descending, ties by earlier ReadySince then ID
// ascending; freeSlots <= 0 returns nil. It does not modify ready.
// (M5.1c implements it.)
func Decide(p Params, now time.Time, ready []Task, freeSlots int) []string { return nil }
