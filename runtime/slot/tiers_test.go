// Tests for the Tiers hook the slot manager calls around the engine's
// snapshot calls (ELR-1, M7.1f, tests first): the manager asks a tier
// store before it restores and tells it after it saves. The slot
// package does not import the store; Config.Tiers is declared here and
// wired by card m7-1g.
//
// Every test below starts with a skip enabled by card m7-1g, except
// TestNilTiersUnchanged, which pins that a Config without Tiers
// (nil) behaves exactly as today and runs on the current code.
//
// The fake Tiers records its calls on an event log shared with a thin
// logging wrapper around the fake engine, so a test can assert the
// exact order of the manager's engine and tier calls (card m7-1f).
package slot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// eventLog is the shared ordered log of the events a test records: the
// fakeTiers' calls, the manager's slot-level engine calls (through
// logEngine) and the hooks the test wires (OnSave), in the order they
// happened (card m7-1f).
type eventLog struct {
	mu   sync.Mutex
	seen []string
}

func newEventLog() *eventLog { return &eventLog{} }

// add records one event, in order.
func (l *eventLog) add(ev string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, ev)
}

// all returns the recorded events, in order.
func (l *eventLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.seen...)
}

// indexIn returns the last position of ev in s, -1 if absent.
func indexIn(s []string, ev string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ev {
			return i
		}
	}
	return -1
}

// fakeTiers is the Tiers the tests wire into Config: it records each
// call on its event log in the order it was made, and Ensure returns
// ensureErr (nil = success) (card m7-1f).
type fakeTiers struct {
	log       *eventLog
	ensureErr error
}

func newFakeTiers(l *eventLog) *fakeTiers { return &fakeTiers{log: l} }

func (f *fakeTiers) Written(name string) { f.log.add("Written:" + name) }

func (f *fakeTiers) Ensure(name string) error {
	f.log.add("Ensure:" + name)
	return f.ensureErr
}

// logEngine is a thin engine.Engine wrapper that logs the manager's
// slot-level engine calls (SaveSlot, RestoreSlot, EraseSlot) on an
// event log before delegating, so a test can assert their order
// against the tier calls (card m7-1f).
type logEngine struct {
	eng engine.Engine
	log *eventLog
}

func (e *logEngine) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	return e.eng.Chat(ctx, req)
}

func (e *logEngine) Info(ctx context.Context) (engine.ModelInfo, error) {
	return e.eng.Info(ctx)
}

func (e *logEngine) Caps() engine.Caps { return e.eng.Caps() }

func (e *logEngine) Slots(ctx context.Context) ([]engine.SlotState, error) {
	return e.eng.Slots(ctx)
}

func (e *logEngine) SaveSlot(ctx context.Context, slot int, name string) (engine.SnapshotMeta, error) {
	e.log.add("SaveSlot:" + name)
	return e.eng.SaveSlot(ctx, slot, name)
}

func (e *logEngine) RestoreSlot(ctx context.Context, slot int, name string) error {
	e.log.add("RestoreSlot:" + name)
	return e.eng.RestoreSlot(ctx, slot, name)
}

func (e *logEngine) EraseSlot(ctx context.Context, slot int) error {
	e.log.add("EraseSlot")
	return e.eng.EraseSlot(ctx, slot)
}

func (e *logEngine) Health(ctx context.Context) error { return e.eng.Health(ctx) }

var _ engine.Engine = (*logEngine)(nil)

// TestEvictionCallsWritten: evicting a warm job whose cache holds at
// least SnapshotMinTokens saves its snapshot and tells the tier store:
// SaveSlot then Written("W.bin"), in that order, and OnSave still
// fires (card m7-1f, enabled by card m7-1g).
func TestEvictionCallsWritten(t *testing.T) {
	t.Skip("enabled by card m7-1g")
	eng := fake.New(1)
	log := newEventLog()
	tiers := newFakeTiers(log)
	jobs := newMemJobs()
	m := New(Config{
		Slots:             []int{0},
		SnapshotMinTokens: 1000,
		OnSave:            func() { log.add("OnSave") },
		Tiers:             tiers,
	}, &logEngine{eng: eng, log: log}, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "W")
	if err != nil {
		t.Fatalf("Acquire(W): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "W", 4000, 1000) // W's 5000 tokens
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B") // evicts W's savable cache
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	if lb.Slot != 0 {
		t.Fatalf("Acquire(B): Slot = %d, want 0", lb.Slot)
	}

	got := log.all()
	iSave := indexIn(got, "SaveSlot:W.bin")
	iWritten := indexIn(got, "Written:W.bin")
	if iSave < 0 || iWritten < 0 {
		t.Fatalf("events %v, want both SaveSlot:W.bin and Written:W.bin", got)
	}
	if iWritten <= iSave {
		t.Errorf("events %v: Written:W.bin must come after SaveSlot:W.bin", got)
	}
	if indexIn(got, "OnSave") < 0 {
		t.Errorf("events %v: OnSave did not fire", got)
	}
	saved := eng.Saved()
	if saved["W.bin"] != 5000 {
		t.Errorf("engine saved %v, want W.bin with 5000 tokens", saved)
	}
}

// TestSmallCacheNoWritten: evicting a warm job below
// SnapshotMinTokens saves nothing and does not call Written
// (card m7-1f, enabled by card m7-1g).
func TestSmallCacheNoWritten(t *testing.T) {
	t.Skip("enabled by card m7-1g")
	eng := fake.New(1)
	log := newEventLog()
	tiers := newFakeTiers(log)
	jobs := newMemJobs()
	m := New(Config{
		Slots:             []int{0},
		SnapshotMinTokens: 1000,
		Tiers:             tiers,
	}, &logEngine{eng: eng, log: log}, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "S")
	if err != nil {
		t.Fatalf("Acquire(S): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "S", 400, 100) // S's 500 tokens
	m.Release(l, 500)

	if _, err := m.Acquire(ctx, "B"); err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}

	got := log.all()
	if i := indexIn(got, "Written:S.bin"); i >= 0 {
		t.Errorf("events %v: Written called for a below-minimum cache", got)
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
}

// TestRestoreCallsEnsureFirst: a job whose snapshot's fingerprint
// matches the engine's model is restored, and the manager asks the
// tier store first: Ensure("A.bin") then RestoreSlot, with Restored
// true (card m7-1f, enabled by card m7-1g).
func TestRestoreCallsEnsureFirst(t *testing.T) {
	t.Skip("enabled by card m7-1g")
	eng := fake.New(1)
	log := newEventLog()
	tiers := newFakeTiers(log)
	jobs := newMemJobs()
	m := New(Config{
		Slots:             []int{0},
		SnapshotMinTokens: 1000,
		Tiers:             tiers,
	}, &logEngine{eng: eng, log: log}, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if !l2.Restored {
		t.Errorf("second Acquire(A): Restored = false, want true")
	}

	got := log.all()
	iEnsure := indexIn(got, "Ensure:A.bin")
	iRestore := indexIn(got, "RestoreSlot:A.bin")
	if iEnsure < 0 || iRestore < 0 {
		t.Fatalf("events %v, want both Ensure:A.bin and RestoreSlot:A.bin", got)
	}
	if iEnsure >= iRestore {
		t.Errorf("events %v: Ensure:A.bin must come before RestoreSlot:A.bin", got)
	}
	tok, _ := eng.SlotTokens(l2.Slot)
	if tok != 5000 {
		t.Errorf("engine slot %d holds %d tokens, want 5000 (A.bin restored)", l2.Slot, tok)
	}
}

// TestEnsureMissingFallsBackToPrefill: Ensure returns an error
// wrapping fs.ErrNotExist (no tier has the snapshot): the manager does
// not restore, clears the job's snapshot ref with SetSnapshot(job,
// "", "", 0), erases the slot, and Acquire returns the lease with a
// nil error (card m7-1f, enabled by card m7-1g).
func TestEnsureMissingFallsBackToPrefill(t *testing.T) {
	t.Skip("enabled by card m7-1g")
	eng := fake.New(1)
	log := newEventLog()
	tiers := newFakeTiers(log)
	tiers.ensureErr = fmt.Errorf("fakeTiers: %w", fs.ErrNotExist)
	jobs := newMemJobs()
	m := New(Config{
		Slots:             []int{0},
		SnapshotMinTokens: 1000,
		Tiers:             tiers,
	}, &logEngine{eng: eng, log: log}, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v, want nil (fall back to a fresh prefill)", err)
	}
	if l2 != (Lease{JobID: "A", Slot: 0}) {
		t.Errorf("second Acquire(A) = %+v, want %+v (cold, not restored)", l2, Lease{JobID: "A", Slot: 0})
	}

	got := log.all()
	if i := indexIn(got, "RestoreSlot:A.bin"); i >= 0 {
		t.Errorf("events %v: RestoreSlot called although no tier has A.bin", got)
	}
	if i := indexIn(got, "EraseSlot"); i < 0 {
		t.Errorf("events %v: the slot was not erased for the fresh prefill", got)
	}
	key, _ := eng.SlotKey(l2.Slot)
	tok, _ := eng.SlotTokens(l2.Slot)
	if key != "" || tok != 0 {
		t.Errorf("engine slot %d holds %q/%d, want empty (erased)", l2.Slot, key, tok)
	}
	file, fp, tokens := jobs.snapshotOf("A")
	if file != "" || fp != "" || tokens != 0 {
		t.Errorf("jobs snapshot for A = (%q, %q, %d), want cleared", file, fp, tokens)
	}
}

// TestEnsureOtherErrorFails: Ensure returns an error that does not
// wrap fs.ErrNotExist: Acquire returns that error and the slot's
// holder stays empty (card m7-1f, enabled by card m7-1g).
func TestEnsureOtherErrorFails(t *testing.T) {
	t.Skip("enabled by card m7-1g")
	eng := fake.New(1)
	log := newEventLog()
	tiers := newFakeTiers(log)
	tiers.ensureErr = errors.New("fakeTiers: disk on fire")
	jobs := newMemJobs()
	m := New(Config{
		Slots:             []int{0},
		SnapshotMinTokens: 1000,
		Tiers:             tiers,
	}, &logEngine{eng: eng, log: log}, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	_, err = m.Acquire(ctx, "A")
	if err != tiers.ensureErr {
		t.Fatalf("Acquire(A) again: err = %v, want the Ensure error %v", err, tiers.ensureErr)
	}

	res := m.Resident()
	if len(res) != 1 {
		t.Fatalf("Resident() = %+v, want one slot", res)
	}
	if res[0].Running {
		t.Errorf("Resident()[0] = %+v: the slot's holder must stay empty after a failed Acquire", res[0])
	}
}

// TestStaleFingerprintSkipsEnsure: a job whose snapshot's fingerprint
// does not match the engine's model is not restored, and the manager
// does not ask the tier store: Ensure is never called (card m7-1f,
// enabled by card m7-1g).
func TestStaleFingerprintSkipsEnsure(t *testing.T) {
	t.Skip("enabled by card m7-1g")
	eng := fake.New(1)
	log := newEventLog()
	tiers := newFakeTiers(log)
	jobs := newMemJobs()
	m := New(Config{
		Slots:             []int{0},
		SnapshotMinTokens: 1000,
		Tiers:             tiers,
	}, &logEngine{eng: eng, log: log}, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	eng.SetInfo(engine.ModelInfo{ID: "fake", ContextTokens: 32768}) // the model changed

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if l2.Restored {
		t.Errorf("second Acquire(A): Restored = true, want false (stale fingerprint)")
	}

	got := log.all()
	for _, ev := range got {
		if strings.HasPrefix(ev, "Ensure:") {
			t.Errorf("events %v: Ensure called although the fingerprint is stale", got)
			break
		}
	}
	file, fp, _ := jobs.snapshotOf("A")
	if file != "" || fp != "" {
		t.Errorf("jobs snapshot for A = (%q, %q), want cleared", file, fp)
	}
}

// TestNilTiersUnchanged: a Config without Tiers (nil) behaves exactly
// as before the hook existed: a savable eviction is saved and
// recorded, and the next Acquire restores the snapshot. This test is
// not skipped: it runs on the current code and must keep passing
// (card m7-1f).
func TestNilTiersUnchanged(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if !l2.Restored {
		t.Errorf("second Acquire(A): Restored = false, want true")
	}

	saved := eng.Saved()
	if len(saved) != 1 || saved["A.bin"] != 5000 {
		t.Errorf("engine saved %v, want exactly A.bin with 5000 tokens", saved)
	}
	file, fp, tokens := jobs.snapshotOf("A")
	wantFP := fingerprintOf(t, eng)
	if file != "A.bin" || fp != wantFP || tokens != 5000 {
		t.Errorf("jobs snapshot for A = (%q, %q, %d), want (%q, %q, 5000)", file, fp, tokens, "A.bin", wantFP)
	}
	key, _ := eng.SlotKey(l2.Slot)
	tok, _ := eng.SlotTokens(l2.Slot)
	if key != "A" || tok != 5000 {
		t.Errorf("engine slot %d holds %q/%d, want %q/5000 (A.bin restored)", l2.Slot, key, tok, "A")
	}
}
