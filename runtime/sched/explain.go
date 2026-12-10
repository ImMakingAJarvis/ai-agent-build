package sched

import (
	"fmt"
	"time"
)

// Entry is one ready task's place in the order, in words (card m5-6a).
// Position starts at 1; Starts: Position <= freeSlots.
type Entry struct {
	ID        string  `json:"id"`
	Position  int     `json:"position"`
	Class     string  `json:"class"`
	Base      int     `json:"base"`
	Effective float64 `json:"effective"`
	Pin       int     `json:"pin"`
	Starts    bool    `json:"starts"`
	Reason    string  `json:"reason"`
}

// Explain reports, for each ready task, where it stands in the ready
// order and why: one Entry per ready task, in the order Decide would
// start them (Decide honours Pin, card m5-6b). It does not modify
// ready. The Reason follows card m5-6a's rules: part1 is the pin or
// priority (with the aging and cap parts), part2 the place —
// "first in line" or "behind <previous ID>: <cause>" — and part3
// whether the task starts now.
func Explain(p Params, now time.Time, ready []Task, freeSlots int) []Entry {
	// The order Decide would start them in, every ready task.
	ids := Decide(p, now, ready, len(ready))
	byID := make(map[string]Task, len(ready))
	for _, t := range ready {
		byID[t.ID] = t
	}
	out := make([]Entry, 0, len(ready))
	for i, id := range ids {
		t := byID[id]
		pos := i + 1
		reason := explainPart1(p, now, t)
		if pos == 1 {
			reason += "; first in line"
		} else {
			reason += "; behind " + ids[i-1] + ": " + explainCause(p, now, byID[ids[i-1]], t)
		}
		if pos <= freeSlots {
			reason += "; starts now"
		} else {
			reason += "; waits for a free slot"
		}
		out = append(out, Entry{
			ID:        id,
			Position:  pos,
			Class:     t.Class,
			Base:      Base(p, t.Class),
			Effective: Effective(p, t, now),
			Pin:       t.Pin,
			Starts:    pos <= freeSlots,
			Reason:    reason,
		})
	}
	return out
}

// explainPart1 is the pin or priority part of a Reason (card m5-6a):
// "pinned at position <Pin>" for a pinned task, else "<class> priority
// <base>" with the aging and cap parts; an unknown class prints the
// class as given plus " (unknown class, counts as background)".
func explainPart1(p Params, now time.Time, t Task) string {
	if t.Pin > 0 {
		return fmt.Sprintf("pinned at position %d", t.Pin)
	}
	cls := t.Class
	if _, ok := p.Priorities[cls]; !ok {
		cls += " (unknown class, counts as background)"
	}
	base := Base(p, t.Class)
	aging := Effective(p, t, now) - float64(base)
	if aging < 0.05 {
		return fmt.Sprintf("%s priority %d", cls, base)
	}
	reason := fmt.Sprintf("%s priority %d + %s aging (%d min waiting)",
		cls, base, fmt.Sprintf("%.1f", aging), int(now.Sub(t.ReadySince).Minutes()))
	if base < Cap(p) && float64(base)+p.AgingPerMinute*now.Sub(t.ReadySince).Minutes() >= float64(Cap(p)) {
		reason += fmt.Sprintf(" (aging capped at %d)", Cap(p))
	}
	return reason
}

// explainCause is the cause part of "behind <previous ID>: <cause>"
// (card m5-6a), comparing this task with the one directly before it in
// the order.
func explainCause(p Params, now time.Time, prev, t Task) string {
	if prev.Pin > 0 && t.Pin == 0 {
		return "pinned ahead"
	}
	if prev.Pin > 0 {
		return "pinned earlier"
	}
	pe, te := Effective(p, prev, now), Effective(p, t, now)
	if pe > te {
		return "higher priority"
	}
	if pe == te && prev.ReadySince.Before(t.ReadySince) {
		return "waiting longer"
	}
	return "tie broken by id"
}
