package sched

import "time"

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
// start them (card m5-6b makes Decide honour Pin). It does not modify
// ready. Stub: the API and the reason rules are pinned by card m5-6a's
// tests (explain_test.go); card m5-6b implements it, with imports
// staying within fmt, sort and time.
func Explain(p Params, now time.Time, ready []Task, freeSlots int) []Entry {
	return nil
}
