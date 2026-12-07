package sched

import (
	"reflect"
	"testing"
)

// These tests were written first (card M5.4b) and are skipped until card
// M5.4c implements the context budget. pctx is the budget under test: a
// shared pool of 1000 tokens with 100 of headroom (capacity 900) and a
// 50-token reply reserve, on top of what sched_test.go uses (p0).

var pctx = func() Params {
	p := p0
	p.SharedContext = true
	p.ContextTokens = 1000
	p.ContextHeadroom = 100
	p.ReplyReserve = 50
	return p
}()

// TestCapacity: the pool minus the headroom; unshared is unlimited.
func TestCapacity(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	if got := Capacity(pctx); got != 900 {
		t.Errorf("Capacity = %d, want 900", got)
	}
	p := pctx
	p.SharedContext = false
	if got := Capacity(p); got != -1 {
		t.Errorf("unshared Capacity = %d, want -1", got)
	}
}

// TestNeed: the prompt plus the reply reserve; a negative prompt is 0.
func TestNeed(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	if got := Need(pctx, 400); got != 450 {
		t.Errorf("Need(400) = %d, want 450", got)
	}
	if got := Need(pctx, -5); got != 50 {
		t.Errorf("Need(-5) = %d, want 50", got)
	}
}

// TestAdmitFitsNoErase: need 450, used 300, 750 <= 900: OK, no Erase.
func TestAdmitFitsNoErase(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{{Slot: 0, Tokens: 300, LastUsed: 1}}
	f := Admit(pctx, kv, 1, 400)
	if !f.OK || f.Refuse || len(f.Erase) != 0 {
		t.Errorf("Admit = %+v, want OK with no Erase", f)
	}
}

// TestAdmitErasesLRUIdle: used 800, 800+450 > 900: erase the idle slot
// with the smallest LastUsed (slot 0, 500) — 750 fits, so only [0].
func TestAdmitErasesLRUIdle(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{
		{Slot: 0, Tokens: 500, LastUsed: 1},
		{Slot: 1, Tokens: 300, LastUsed: 2},
	}
	f := Admit(pctx, kv, 2, 400)
	if !f.OK || f.Refuse || !reflect.DeepEqual(f.Erase, []int{0}) {
		t.Errorf("Admit = %+v, want OK Erase [0]", f)
	}
}

// TestAdmitErasesOnlyAsNeeded: erasure stops as soon as the room fits.
func TestAdmitErasesOnlyAsNeeded(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	// Prompt 100 (need 150): 800+150 > 900, erase slot 0 (500);
	// 300+150 fits, so only [0].
	kv := []KV{
		{Slot: 0, Tokens: 500, LastUsed: 1},
		{Slot: 1, Tokens: 300, LastUsed: 2},
	}
	f := Admit(pctx, kv, 2, 100)
	if !f.OK || f.Refuse || !reflect.DeepEqual(f.Erase, []int{0}) {
		t.Errorf("small prompt: Admit = %+v, want OK Erase [0]", f)
	}

	// Prompt 300 (need 350, used 800): erase 0 (700+350 > 900), then 1
	// (600+350 = 950 > 900), then 2: Erase [0 1 2].
	kv = []KV{
		{Slot: 0, Tokens: 100, LastUsed: 1},
		{Slot: 1, Tokens: 100, LastUsed: 2},
		{Slot: 2, Tokens: 600, LastUsed: 3},
	}
	f = Admit(pctx, kv, 3, 300)
	if !f.OK || f.Refuse || !reflect.DeepEqual(f.Erase, []int{0, 1, 2}) {
		t.Errorf("big prompt: Admit = %+v, want OK Erase [0 1 2]", f)
	}
}

// TestAdmitNeverErasesRunning: slot 0 runs (700) and is never erased;
// erasing idle slot 1 still leaves 700+350 > 900: wait, Erase nil.
func TestAdmitNeverErasesRunning(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{
		{Slot: 0, Tokens: 700, Running: true, LastUsed: 1},
		{Slot: 1, Tokens: 100, LastUsed: 2},
	}
	f := Admit(pctx, kv, 2, 300)
	if f.OK || f.Refuse || f.Erase != nil {
		t.Errorf("Admit = %+v, want wait (OK false, Refuse false, Erase nil)", f)
	}
}

// TestAdmitRefusesTooBig: prompt 900 (need 950 > 900) can never fit,
// even with idle slots present: Refuse, no Erase.
func TestAdmitRefusesTooBig(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{
		{Slot: 0, Tokens: 500, LastUsed: 1},
		{Slot: 1, Tokens: 300, LastUsed: 2},
	}
	f := Admit(pctx, kv, 2, 900)
	if !f.Refuse || f.OK || f.Erase != nil {
		t.Errorf("Admit = %+v, want Refuse with no Erase", f)
	}
}

// TestAdmitOwnSlotNotCounted: the target slot's own warm cache (800) is
// not counted; used 0, need 850: OK, no Erase.
func TestAdmitOwnSlotNotCounted(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{{Slot: 0, Tokens: 800, LastUsed: 1}}
	f := Admit(pctx, kv, 0, 800)
	if !f.OK || f.Refuse || len(f.Erase) != 0 {
		t.Errorf("Admit = %+v, want OK with no Erase", f)
	}
}

// TestAdmitUnsharedAlwaysOK: with no shared pool every admission fits,
// no matter how full the slots are.
func TestAdmitUnsharedAlwaysOK(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	p := pctx
	p.SharedContext = false
	kv := []KV{
		{Slot: 0, Tokens: 900, LastUsed: 1},
		{Slot: 1, Tokens: 900, LastUsed: 2},
	}
	f := Admit(p, kv, 2, 100000)
	if !f.OK || f.Refuse || len(f.Erase) != 0 {
		t.Errorf("Admit = %+v, want OK with no Erase", f)
	}
}

// TestBudgetSequentialAccounting: A runs and takes slot 0 (500); B needs
// 550 with used 500, 1050 > 900 and nothing idle: B Deferred, Run [A].
func TestBudgetSequentialAccounting(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{
		{Slot: 0, Tokens: 0, LastUsed: 1},
		{Slot: 1, Tokens: 0, LastUsed: 2},
	}
	as := []Assignment{
		{Task: "A", Slot: 0},
		{Task: "B", Slot: 1},
	}
	plan := Budget(pctx, kv, as, map[string]int{"A": 500, "B": 500})
	if len(plan.Run) != 1 || plan.Run[0].Task != "A" {
		t.Errorf("Run = %+v, want [A]", plan.Run)
	}
	if len(plan.Deferred) != 1 || plan.Deferred[0] != "B" {
		t.Errorf("Deferred = %v, want [B]", plan.Deferred)
	}
	if len(plan.Refused) != 0 || len(plan.Erase) != 0 {
		t.Errorf("Refused = %v Erase = %v, want empty", plan.Refused, plan.Erase)
	}
}

// TestBudgetErasesOnceAcrossAssignments: slot 0 idle 600. Small prompts:
// 600+150 fits, then 600+100+150 = 850 fits, no erase. Bigger prompts:
// A erases nothing (600+250 = 850); B needs 250 with used 800, Erase [0]
// — listed once in Plan.Erase.
func TestBudgetErasesOnceAcrossAssignments(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{
		{Slot: 0, Tokens: 600, LastUsed: 1},
		{Slot: 1, Tokens: 0, LastUsed: 2},
		{Slot: 2, Tokens: 0, LastUsed: 3},
	}
	as := []Assignment{
		{Task: "A", Slot: 1},
		{Task: "B", Slot: 2},
	}

	plan := Budget(pctx, kv, as, map[string]int{"A": 100, "B": 100})
	if len(plan.Run) != 2 || len(plan.Erase) != 0 {
		t.Errorf("small prompts: Run = %+v Erase = %v, want both run, no Erase", plan.Run, plan.Erase)
	}

	plan = Budget(pctx, kv, as, map[string]int{"A": 200, "B": 200})
	if len(plan.Run) != 2 || !reflect.DeepEqual(plan.Erase, []int{0}) {
		t.Errorf("big prompts: Run = %+v Erase = %v, want both run, Erase [0] once", plan.Run, plan.Erase)
	}
}

// TestBudgetRefusedAndNoMutate: an assignment that can never fit goes to
// Refused, not Deferred; 100 runs give the same result and kv, as and
// prompt are left untouched.
func TestBudgetRefusedAndNoMutate(t *testing.T) {
	t.Skip("enabled by card m5-4c")

	kv := []KV{{Slot: 0, Tokens: 500, LastUsed: 1}}
	kv0 := append([]KV(nil), kv...)
	as := []Assignment{{Task: "A", Slot: 1}}
	as0 := append([]Assignment(nil), as...)
	prompt := map[string]int{"A": 900}
	prompt0 := map[string]int{"A": 900}

	want := Budget(pctx, kv, as, prompt)
	if len(want.Run) != 0 || len(want.Deferred) != 0 || len(want.Erase) != 0 {
		t.Errorf("plan = %+v, want only Refused", want)
	}
	if len(want.Refused) != 1 || want.Refused[0] != "A" {
		t.Fatalf("Refused = %v, want [A]", want.Refused)
	}
	for i := 0; i < 100; i++ {
		if got := Budget(pctx, kv, as, prompt); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d = %+v, want %+v", i, got, want)
		}
	}
	if !reflect.DeepEqual(kv, kv0) {
		t.Errorf("kv mutated: %+v", kv)
	}
	if !reflect.DeepEqual(as, as0) {
		t.Errorf("as mutated: %+v", as)
	}
	if !reflect.DeepEqual(prompt, prompt0) {
		t.Errorf("prompt mutated: %v", prompt)
	}
}
