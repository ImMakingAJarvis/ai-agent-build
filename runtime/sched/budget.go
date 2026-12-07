// Context budget (card M5.4b, tests first; M5.4c implements the bodies):
// how much KV context a tick needs and which idle slots must be erased
// to make room in the shared pool (--kv-unified, docs/runtime/measurements.md
// M0). As the rest of the package, it is pure: no I/O, no clock reads,
// no goroutines.
package sched

import "sort"

// KV is what one slot's KV cache holds now. Running: a task is mid-tick
// in it (never erased). LastUsed: a counter, larger = more recently used
// (the slot manager's lastReleased, card m5-4e).
type KV struct {
	Slot     int
	Tokens   int
	Running  bool
	LastUsed int64
}

// Fit is the answer to "may this assignment start in its slot?": OK — it
// may start after erasing the Erase slots, in that order; Refuse — it can
// never fit, do not retry; OK false and Refuse false — wait, running
// tasks hold the room.
type Fit struct {
	OK     bool
	Refuse bool
	Erase  []int
}

// Plan is the outcome of admitting a batch of assignments in order: Run
// starts (Erase is the slots to free, in order), Deferred waits for room,
// Refused can never fit.
type Plan struct {
	Run      []Assignment
	Erase    []int
	Deferred []string
	Refused  []string
}

// Capacity is the shared pool's usable size in tokens, or -1 (no limit)
// when SharedContext is off.
func Capacity(p Params) int {
	if !p.SharedContext {
		return -1
	}
	return p.ContextTokens - p.ContextHeadroom
}

// Need is the context a tick of promptTokens consumes: the prompt plus
// the reply reserve (a prompt below 0 counts as 0).
func Need(p Params, promptTokens int) int {
	if promptTokens < 0 {
		promptTokens = 0
	}
	return promptTokens + p.ReplyReserve
}

// Admit decides whether an assignment may start in slot given what the
// slots hold (kv); the target slot's own cache is not counted.
func Admit(p Params, kv []KV, slot int, promptTokens int) Fit {
	capacity := Capacity(p)
	if capacity == -1 {
		return Fit{OK: true}
	}
	need := Need(p, promptTokens)
	if need > capacity {
		return Fit{Refuse: true}
	}
	used := 0
	for _, k := range kv {
		if k.Slot != slot {
			used += k.Tokens
		}
	}
	var erased []int
	gone := make(map[int]bool)
	for used+need > capacity {
		// Candidates: idle slots only — never a running slot, never the
		// target's own cache, never an empty or already-erased one.
		cands := make([]KV, 0, len(kv))
		for _, k := range kv {
			if k.Slot != slot && !k.Running && k.Tokens > 0 && !gone[k.Slot] {
				cands = append(cands, k)
			}
		}
		if len(cands) == 0 {
			// Room is still short and no idle slot is left: wait; the
			// partial erasure list is discarded.
			return Fit{}
		}
		sort.SliceStable(cands, func(i, j int) bool {
			if cands[i].LastUsed != cands[j].LastUsed {
				return cands[i].LastUsed < cands[j].LastUsed
			}
			return cands[i].Slot < cands[j].Slot
		})
		used -= cands[0].Tokens
		erased = append(erased, cands[0].Slot)
		gone[cands[0].Slot] = true
	}
	out := make([]int, len(erased))
	copy(out, erased)
	return Fit{OK: true, Erase: out}
}

// Budget admits the assignments as in order against a working copy of kv
// — every admission accounts for the slots earlier assignments take —
// and returns what runs, what is erased, what waits and what is refused.
// It never modifies its inputs.
func Budget(p Params, kv []KV, as []Assignment, prompt map[string]int) Plan {
	work := make([]KV, len(kv))
	copy(work, kv)
	plan := Plan{}
	for _, a := range as {
		n := prompt[a.Task]
		f := Admit(p, work, a.Slot, n)
		if f.Refuse {
			plan.Refused = append(plan.Refused, a.Task)
			continue
		}
		if !f.OK {
			plan.Deferred = append(plan.Deferred, a.Task)
			continue
		}
		plan.Run = append(plan.Run, a)
		for _, s := range f.Erase {
			dup := false
			for _, e := range plan.Erase {
				if e == s {
					dup = true
					break
				}
			}
			if !dup {
				plan.Erase = append(plan.Erase, s)
			}
		}
		for _, s := range f.Erase {
			for i := range work {
				if work[i].Slot == s {
					work[i].Tokens = 0
				}
			}
		}
		maxUsed := int64(0)
		for _, k := range work {
			if k.LastUsed > maxUsed {
				maxUsed = k.LastUsed
			}
		}
		found := false
		for i := range work {
			if work[i].Slot == a.Slot {
				work[i].Tokens = n
				work[i].Running = true
				work[i].LastUsed = maxUsed + 1
				found = true
				break
			}
		}
		if !found {
			// kv names every configured slot; if the target is absent,
			// add it so later assignments in this plan still see it.
			work = append(work, KV{Slot: a.Slot, Tokens: n, Running: true, LastUsed: maxUsed + 1})
		}
	}
	return plan
}
