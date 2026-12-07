// Context budget (card M5.4b, tests first): how much KV context a tick
// needs and which idle slots must be erased to make room in the shared
// pool (--kv-unified, docs/runtime/measurements.md M0). Card M5.4c
// implements the bodies; these stubs and the skipped tests in
// budget_test.go pin the API. As the rest of the package, it is pure:
// no I/O, no clock reads, no goroutines.
package sched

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
func Capacity(p Params) int { return 0 }

// Need is the context a tick of promptTokens consumes: the prompt plus
// the reply reserve (a prompt below 0 counts as 0).
func Need(p Params, promptTokens int) int { return 0 }

// Admit decides whether an assignment may start in slot given what the
// slots hold (kv); the target slot's own cache is not counted.
func Admit(p Params, kv []KV, slot int, promptTokens int) Fit { return Fit{} }

// Budget admits the assignments as in order against a working copy of kv
// — every admission accounts for the slots earlier assignments take —
// and returns what runs, what is erased, what waits and what is refused.
// It never modifies its inputs.
func Budget(p Params, kv []KV, as []Assignment, prompt map[string]int) Plan { return Plan{} }
