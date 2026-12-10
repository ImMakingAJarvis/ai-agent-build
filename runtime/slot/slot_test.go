// Tests for the slot manager (ELR-1, M2.3a, card ELR-21). The
// Resident and EraseWarm tests (card m5-4e) were written before the
// implementation and enabled by card m5-4f. The AcquireChat tests
// (card m5-5b) were written before the implementation and enabled by
// card m5-5c.
// SnapshotMinTokens is 1000 in every test unless said otherwise.
//
// The tests run on the fake engine (runtime/engine/fake) and a small
// in-memory Jobs. A fake slot's KV cache only gains content through a
// scripted Chat or a RestoreSlot, so the tests that assert on what the
// engine saved or restored drive one scripted turn per job: that is what
// makes "the engine restored A.bin" and "no restore call" observable.
package slot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// jobCall is one call the manager made on the Jobs store (card
// m5-5b), so a test can assert which ids it was asked about.
type jobCall struct {
	method string // "Get", "SetSnapshot" or "SetWarmSlot"
	id     string
}

// memJobs is the small in-memory Jobs the tests use: it records each
// job's snapshot and warm slot as the manager writes them, and every
// call it is made (card m5-5b).
type memJobs struct {
	mu    sync.Mutex
	st    map[string]JobState
	warm  map[string]*int
	calls []jobCall
}

func newMemJobs() *memJobs {
	return &memJobs{st: map[string]JobState{}, warm: map[string]*int{}}
}

func (j *memJobs) Get(id string) (JobState, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls = append(j.calls, jobCall{method: "Get", id: id})
	st, ok := j.st[id]
	if !ok {
		return JobState{}, fmt.Errorf("memJobs: no job %q", id)
	}
	return st, nil
}

func (j *memJobs) SetSnapshot(id, file, fingerprint string, tokens int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls = append(j.calls, jobCall{method: "SetSnapshot", id: id})
	st := j.st[id]
	st.ID = id
	st.Snapshot = file
	st.SnapshotFingerprint = fingerprint
	st.Tokens = tokens
	j.st[id] = st
	return nil
}

func (j *memJobs) SetWarmSlot(id string, sp *int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls = append(j.calls, jobCall{method: "SetWarmSlot", id: id})
	j.warm[id] = sp
	return nil
}

// callsFor returns the recorded calls that named id, in the order they
// were made (card m5-5b).
func (j *memJobs) callsFor(id string) []jobCall {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []jobCall
	for _, c := range j.calls {
		if c.id == id {
			out = append(out, c)
		}
	}
	return out
}

// snapshotOf returns the snapshot the manager recorded for the job: the
// file name, the fingerprint it was saved with and the tokens it holds.
func (j *memJobs) snapshotOf(id string) (file, fingerprint string, tokens int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	st := j.st[id]
	return st.Snapshot, st.SnapshotFingerprint, st.Tokens
}

// warmSlotOf returns the slot the manager recorded as warm for the job,
// or nil if it recorded none.
func (j *memJobs) warmSlotOf(id string) *int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.warm[id]
}

// chat runs one scripted turn of key in slot and drains the stream, so
// the fake's slot holds key's prompt+output tokens afterwards.
func chat(t *testing.T, eng *fake.Engine, ctx context.Context, slot int, key string, prompt, output int) {
	t.Helper()
	eng.Script(key, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "ok"},
		PromptTokens: prompt,
		OutputTokens: output,
	})
	s, err := eng.Chat(ctx, engine.ChatRequest{Slot: slot, Messages: []engine.Message{{Role: "user", Content: key}}})
	if err != nil {
		t.Fatalf("Chat(%q): %v", key, err)
	}
	defer s.Close()
	for {
		ch, err := s.Recv()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("Recv(%q): %v", key, err)
		}
		if ch.Err != nil {
			t.Fatalf("Recv(%q): chunk error %v", key, ch.Err)
		}
	}
}

// fingerprintOf is the fingerprint of the model the fake currently reports.
func fingerprintOf(t *testing.T, eng *fake.Engine) string {
	t.Helper()
	info, err := eng.Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	return info.Fingerprint()
}

// TestAcquireCold: one slot, job A never ran: a cold lease in slot 0.
func TestAcquireCold(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)

	l, err := m.Acquire(context.Background(), "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	want := Lease{JobID: "A", Slot: 0}
	if l != want {
		t.Errorf("Acquire(A) = %+v, want %+v (cold)", l, want)
	}
}

// TestAcquireWarm: A acquires, releases with 5000 tokens, acquires
// again: warm again, and the engine saved and restored nothing.
func TestAcquireWarm(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	m.Release(l, 5000)

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if !l2.Warm {
		t.Errorf("second Acquire(A): Warm = false, want true")
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
	tok, _ := eng.SlotTokens(0)
	key, _ := eng.SlotKey(0)
	if key != "" || tok != 0 {
		t.Errorf("engine slot 0 holds %q/%d, want empty (no restore)", key, tok)
	}
}

// TestAcquireBusy: A holds the only slot and never releases it; B gets
// ErrNoSlot.
func TestAcquireBusy(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if l.Slot != 0 {
		t.Fatalf("Acquire(A): Slot = %d, want 0", l.Slot)

	}

	if _, err := m.Acquire(ctx, "B"); !errors.Is(err, ErrNoSlot) {
		t.Errorf("Acquire(B) err = %v, want ErrNoSlot", err)
	}
}

// TestEvictSaves: A releases with 5000 tokens; B takes the slot: A is
// evicted, its snapshot "A.bin" is saved with the engine's fingerprint
// and 5000 tokens, and A's warm slot is cleared.
func TestEvictSaves(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	m.Release(l, 5000)

	if _, err := m.Acquire(ctx, "B"); err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}

	saved := eng.Saved()
	if len(saved) != 1 {
		t.Fatalf("engine saved %v, want exactly one snapshot", saved)
	}
	if _, ok := saved["A.bin"]; !ok {
		t.Errorf("saved snapshots %v, want one named %q", saved, "A.bin")
	}

	file, snapFP, tokens := jobs.snapshotOf("A")
	wantFP := fingerprintOf(t, eng)
	if file != "A.bin" || snapFP != wantFP || tokens != 5000 {
		t.Errorf("jobs snapshot for A = (%q, %q, %d), want (%q, %q, 5000)", file, snapFP, tokens, "A.bin", wantFP)
	}
	if sp := jobs.warmSlotOf("A"); sp != nil {
		t.Errorf("A's warm slot = %d, want nil", *sp)
	}
}

// TestEvictSmallDoesNotSave: A releases with 500 tokens (< 1000); B
// takes the slot: nothing is saved and A has no snapshot.
func TestEvictSmallDoesNotSave(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	m.Release(l, 500)

	if _, err := m.Acquire(ctx, "B"); err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}

	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
	file, fp, _ := jobs.snapshotOf("A")
	if file != "" || fp != "" {
		t.Errorf("jobs snapshot for A = (%q, %q), want none", file, fp)
	}
}

// TestEvictNoSlotSave (vllm-backend card): on an engine without slot
// save (Caps().SlotSave false) eviction saves nothing even above
// SnapshotMinTokens — the job records no snapshot, B gets a cold lease,
// and the next tick re-prefills. This is the degradation the engine
// contract promises; without it a Strata-driven manager would fail
// Acquire with ErrNoSlotSave.
func TestEvictNoSlotSave(t *testing.T) {
	eng := fake.New(1)
	eng.NoSlotSave = true
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	if lb.Restored {
		t.Errorf("Acquire(B): Restored = true, want false (nothing was saved)")
	}

	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save (NoSlotSave)", saved)
	}
	file, fp, _ := jobs.snapshotOf("A")
	if file != "" || fp != "" {
		t.Errorf("jobs snapshot for A = (%q, %q), want none", file, fp)
	}
	if sp := jobs.warmSlotOf("A"); sp != nil {
		t.Errorf("A's warm slot = %d, want nil (evicted anyway)", *sp)
	}
}

// TestRestoreNoSlotSave: a snapshot reference left by an earlier
// llama.cpp run, on an engine without slot save: Acquire clears the
// reference, erases the slot and hands out a cold lease — no error, no
// Restored — instead of failing on the engine's ErrNoSlotSave.
func TestRestoreNoSlotSave(t *testing.T) {
	eng := fake.New(1)
	eng.NoSlotSave = true
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	if err := jobs.SetSnapshot("A", "A.bin", "some-fingerprint", 5000); err != nil {
		t.Fatal(err)
	}
	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if l.Restored {
		t.Errorf("Acquire(A): Restored = true, want false (NoSlotSave)")
	}
	file, fp, _ := jobs.snapshotOf("A")
	if file != "" || fp != "" {
		t.Errorf("jobs snapshot for A = (%q, %q), want cleared", file, fp)
	}
}

// TestRestore: A releases with 5000 tokens; B takes the slot and then
// releases; A acquires again: its snapshot "A.bin" is restored into the
// slot.
func TestRestore(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens into the slot
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100) // B's 500 tokens: the slot now holds B
	m.Release(lb, 500)

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if !l2.Restored {
		t.Errorf("second Acquire(A): Restored = false, want true")
	}
	tok, _ := eng.SlotTokens(l2.Slot)
	key, _ := eng.SlotKey(l2.Slot)
	if key != "A" || tok != 5000 {
		t.Errorf("engine slot %d holds %q/%d after Acquire, want %q/5000 (A.bin restored)", l2.Slot, key, tok, "A")
	}
}

// TestRestoreFingerprintMismatch: as TestRestore, but the engine's
// model changes (different ContextTokens) before A acquires again: the
// snapshot is stale, so it is not restored and is cleared from Jobs.
func TestRestoreFingerprintMismatch(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000)
	m.Release(l, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	eng.SetInfo(engine.ModelInfo{ID: "fake", ContextTokens: 32768})

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if l2.Restored {
		t.Errorf("second Acquire(A): Restored = true, want false (stale fingerprint)")
	}
	tok, _ := eng.SlotTokens(l2.Slot)
	key, _ := eng.SlotKey(l2.Slot)
	if key != "B" || tok != 500 {
		t.Errorf("engine slot %d holds %q/%d, want %q/500 (no restore call)", l2.Slot, key, tok, "B")
	}
	file, fp, _ := jobs.snapshotOf("A")
	if file != "" || fp != "" {
		t.Errorf("jobs snapshot for A = (%q, %q), want cleared", file, fp)
	}
}

// TestPrefersColdSlot: two slots, A warm in slot 0; B acquires: it gets
// the cold slot 1 and A's snapshot is not saved.
func TestPrefersColdSlot(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if l.Slot != 0 {
		t.Fatalf("Acquire(A): Slot = %d, want 0", l.Slot)
	}
	m.Release(l, 5000) // A is warm in slot 0, its cache savable

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	if lb.Slot != 1 {
		t.Errorf("Acquire(B): Slot = %d, want the cold slot 1", lb.Slot)
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want nothing saved", saved)
	}
}

// TestEvictsLeastRecentlyUsed: two slots, A then B released; C acquires:
// it evicts A, which was released first.
func TestEvictsLeastRecentlyUsed(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	la, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	m.Release(la, 5000) // A released first: it is the least recently used
	m.Release(lb, 500)

	lc, err := m.Acquire(ctx, "C")
	if err != nil {
		t.Fatalf("Acquire(C): %v", err)
	}
	if lc.Slot != la.Slot {
		t.Errorf("Acquire(C): Slot = %d, want A's evicted slot %d", lc.Slot, la.Slot)
	}
	saved := eng.Saved()
	if len(saved) != 1 {
		t.Fatalf("engine saved %v, want A's snapshot", saved)
	}
	if _, ok := saved["A.bin"]; !ok {
		t.Errorf("saved snapshots %v, want one named %q", saved, "A.bin")
	}
}

// TestForget: A releases, then Forget("A"): Warm() no longer lists A.
func TestForget(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	m.Release(l, 5000)

	m.Forget("A")

	for s, id := range m.Warm() {
		if id == "A" {
			t.Errorf("Warm() still lists A in slot %d", s)
		}
	}
}

// TestResidentColdAndWarm: two slots, A released in slot 0 with 5000
// tokens: Resident reports slot 0 warm for A with 5000 tokens and
// LastUsed 1, and slot 1 cold.
func TestResidentColdAndWarm(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if l.Slot != 0 {
		t.Fatalf("Acquire(A): Slot = %d, want 0", l.Slot)
	}
	m.Release(l, 5000)

	got := m.Resident()
	want := []Resident{
		{Slot: 0, Job: "A", Tokens: 5000, Running: false, LastUsed: 1},
		{Slot: 1, Job: "", Tokens: 0, Running: false, LastUsed: 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Resident() = %+v, want %+v", got, want)
	}
}

// TestResidentRunning: A acquires and does not release: its slot is
// reported Running.
func TestResidentRunning(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	if _, err := m.Acquire(ctx, "A"); err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}

	got := m.Resident()
	if len(got) != 1 {
		t.Fatalf("Resident() = %+v, want one entry", got)
	}
	if got[0].Job != "A" || !got[0].Running {
		t.Errorf("Resident()[0] = %+v, want Job %q and Running true", got[0], "A")
	}
}

// TestEraseWarmSavesAndErases: A released with 5000 tokens; EraseWarm
// saves "A.bin" with the engine's fingerprint, records A's snapshot and
// clears its warm slot in the jobs store, and erases slot 0, which
// Resident then reports cold with Tokens 0 (LastUsed kept).
func TestEraseWarmSavesAndErases(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens into the slot
	m.Release(l, 5000)

	if err := m.EraseWarm(ctx, 0); err != nil {
		t.Fatalf("EraseWarm(0): %v", err)
	}

	saved := eng.Saved()
	if len(saved) != 1 {
		t.Fatalf("engine saved %v, want exactly one snapshot", saved)
	}
	if _, ok := saved["A.bin"]; !ok {
		t.Errorf("saved snapshots %v, want one named %q", saved, "A.bin")
	}

	key, _ := eng.SlotKey(0)
	tok, _ := eng.SlotTokens(0)
	if key != "" || tok != 0 {
		t.Errorf("engine slot 0 holds %q/%d after EraseWarm, want empty", key, tok)
	}

	file, fp, tokens := jobs.snapshotOf("A")
	wantFP := fingerprintOf(t, eng)
	if file != "A.bin" || fp != wantFP || tokens != 5000 {
		t.Errorf("jobs snapshot for A = (%q, %q, %d), want (%q, %q, 5000)", file, fp, tokens, "A.bin", wantFP)
	}
	if sp := jobs.warmSlotOf("A"); sp != nil {
		t.Errorf("A's warm slot = %d, want nil", *sp)
	}

	got := m.Resident()
	if len(got) != 1 {
		t.Fatalf("Resident() = %+v, want one entry", got)
	}
	if got[0].Job != "" || got[0].Tokens != 0 || got[0].Running || got[0].LastUsed != 1 {
		t.Errorf("Resident()[0] = %+v, want slot 0 cold with Tokens 0 and LastUsed kept (1)", got[0])
	}
}

// TestEraseWarmSmallNoSave: A released with 500 tokens (< 1000);
// EraseWarm erases the slot but saves nothing and A gets no snapshot.
func TestEraseWarmSmallNoSave(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 400, 100) // A's 500 tokens into the slot
	m.Release(l, 500)

	if err := m.EraseWarm(ctx, 0); err != nil {
		t.Fatalf("EraseWarm(0): %v", err)
	}

	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
	key, _ := eng.SlotKey(0)
	tok, _ := eng.SlotTokens(0)
	if key != "" || tok != 0 {
		t.Errorf("engine slot 0 holds %q/%d after EraseWarm, want empty", key, tok)
	}
	file, fp, _ := jobs.snapshotOf("A")
	if file != "" || fp != "" {
		t.Errorf("jobs snapshot for A = (%q, %q), want none", file, fp)
	}
}

// TestEraseWarmBusy: A holds slot 0 running; EraseWarm(0) returns
// ErrSlotBusy and the engine sees nothing: no save, and the slot still
// holds A's cache.
func TestEraseWarmBusy(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens into the slot

	err = m.EraseWarm(ctx, 0)
	if !errors.Is(err, ErrSlotBusy) {
		t.Fatalf("EraseWarm(0) err = %v, want ErrSlotBusy", err)
	}

	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
	key, _ := eng.SlotKey(0)
	tok, _ := eng.SlotTokens(0)
	if key != "A" || tok != 5000 {
		t.Errorf("engine slot 0 holds %q/%d, want %q/5000 (unchanged)", key, tok, "A")
	}
}

// TestEraseWarmThenAcquireRestores: as TestEraseWarmSavesAndErases;
// when A acquires again it gets its snapshot "A.bin" restored.
func TestEraseWarmThenAcquireRestores(t *testing.T) {
	eng := fake.New(1)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	chat(t, eng, ctx, l.Slot, "A", 4000, 1000) // A's 5000 tokens into the slot
	m.Release(l, 5000)
	if err := m.EraseWarm(ctx, 0); err != nil {
		t.Fatalf("EraseWarm(0): %v", err)
	}

	l2, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A) again: %v", err)
	}
	if !l2.Restored {
		t.Errorf("second Acquire(A): Restored = false, want true")
	}
}

// --- AcquireChat (card m5-5b, tests first; enabled by card m5-5c) ---
//
// A chat request is not a store job: its lease carries ChatOwner, its
// KV cache may stay warm in its slot so the next turn reuses the
// prefix, and evicting it never saves a snapshot or calls the Jobs
// store. Together the tests below pin AcquireChat's pick order.

// TestAcquireChatPrefersSlot: slots [0,1] free, prefer 1: the lease is
// the cold prefer slot, not warm, and the engine sees nothing.
func TestAcquireChatPrefersSlot(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.AcquireChat(ctx, 1)
	if err != nil {
		t.Fatalf("AcquireChat(1): %v", err)
	}
	want := Lease{JobID: ChatOwner, Slot: 1}
	if l != want {
		t.Errorf("AcquireChat(1) = %+v, want %+v (the cold prefer slot)", l, want)
	}
	if got := eng.Timeline(); len(got) != 0 {
		t.Errorf("engine saw Chat calls %v, want none", got)
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
}

// TestAcquireChatReusesWarm: a chat released on slot 1 with 300 tokens;
// a second AcquireChat(prefer 1) takes the same slot warm, with no
// engine call at all (no new Chat, no save, the cache untouched).
func TestAcquireChatReusesWarm(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.AcquireChat(ctx, 1)
	if err != nil {
		t.Fatalf("AcquireChat(1): %v", err)
	}
	if l.Slot != 1 {
		t.Fatalf("AcquireChat(1): Slot = %d, want 1", l.Slot)
	}
	chat(t, eng, ctx, l.Slot, "c1", 200, 100) // the chat's 300 tokens
	m.Release(l, 300)

	l2, err := m.AcquireChat(ctx, 1)
	if err != nil {
		t.Fatalf("AcquireChat(1) again: %v", err)
	}
	want := Lease{JobID: ChatOwner, Slot: 1, Warm: true}
	if l2 != want {
		t.Errorf("second AcquireChat(1) = %+v, want %+v (warm in its own slot)", l2, want)
	}
	if got := len(eng.Timeline()); got != 1 {
		t.Errorf("engine timeline has %d Chat calls, want the one scripted turn only", got)
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
	key, _ := eng.SlotKey(1)
	tok, _ := eng.SlotTokens(1)
	if key != "c1" || tok != 300 {
		t.Errorf("engine slot 1 holds %q/%d, want %q/300 (untouched)", key, tok, "c1")
	}
}

// TestAcquireChatWarmBeatsPrefer: the chat is warm on slot 0, slot 1 is
// cold, prefer is 1: the chat-warm slot wins, warm.
func TestAcquireChatWarmBeatsPrefer(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.AcquireChat(ctx, 0)
	if err != nil {
		t.Fatalf("AcquireChat(0): %v", err)
	}
	if l.Slot != 0 {
		t.Fatalf("AcquireChat(0): Slot = %d, want 0", l.Slot)
	}
	m.Release(l, 500)

	l2, err := m.AcquireChat(ctx, 1)
	if err != nil {
		t.Fatalf("AcquireChat(1): %v", err)
	}
	want := Lease{JobID: ChatOwner, Slot: 0, Warm: true}
	if l2 != want {
		t.Errorf("AcquireChat(1) = %+v, want %+v (the chat-warm slot beats the cold prefer slot)", l2, want)
	}
}

// TestAcquireChatTakesAnyFree: slot 1 is held by a job and slot 0 is
// free and cold: the chat takes slot 0, the held prefer slot aside.
func TestAcquireChatTakesAnyFree(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	la, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if la.Slot != 0 {
		t.Fatalf("Acquire(A): Slot = %d, want 0", la.Slot)
	}
	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	if lb.Slot != 1 {
		t.Fatalf("Acquire(B): Slot = %d, want 1", lb.Slot)
	}
	m.Release(la, 100) // slot 0 is free...
	m.Forget("A")      // ...and cold

	l, err := m.AcquireChat(ctx, 1)
	if err != nil {
		t.Fatalf("AcquireChat(1): %v", err)
	}
	want := Lease{JobID: ChatOwner, Slot: 0}
	if l != want {
		t.Errorf("AcquireChat(1) = %+v, want %+v (any cold free slot, lowest first)", l, want)
	}
}

// TestAcquireChatNoSlot: both slots are held: ErrNoSlot and no engine
// call.
func TestAcquireChatNoSlot(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	if _, err := m.Acquire(ctx, "A"); err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if _, err := m.Acquire(ctx, "B"); err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}

	if _, err := m.AcquireChat(ctx, 0); !errors.Is(err, ErrNoSlot) {
		t.Errorf("AcquireChat(0) err = %v, want ErrNoSlot", err)
	}
	if got := eng.Timeline(); len(got) != 0 {
		t.Errorf("engine saw Chat calls %v, want none", got)
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no save", saved)
	}
}

// TestAcquireChatEvictsJobWithSnapshot: both slots are free and warm
// for jobs A (5000 tokens, released first) and B: the chat takes A's
// slot, and A is evicted as Acquire's step 3 evicts it — its snapshot
// saved and its warm slot cleared in the store.
func TestAcquireChatEvictsJobWithSnapshot(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	la, err := m.Acquire(ctx, "A")
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	chat(t, eng, ctx, la.Slot, "A", 4000, 1000) // A's 5000 tokens
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)   // B's 500 tokens
	m.Release(la, 5000)                         // A released first: the least recently released
	m.Release(lb, 500)

	l, err := m.AcquireChat(ctx, 0)
	if err != nil {
		t.Fatalf("AcquireChat(0): %v", err)
	}
	want := Lease{JobID: ChatOwner, Slot: 0}
	if l != want {
		t.Errorf("AcquireChat(0) = %+v, want %+v (A's evicted slot, cold for chat)", l, want)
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
	if sp := jobs.warmSlotOf("A"); sp != nil {
		t.Errorf("A's warm slot = %d, want nil (evicted)", *sp)
	}
}

// TestAcquireChatEvictedChatNotSaved: slot 0 is warm for ChatOwner
// with 5000 tokens (released first) and slot 1 warm for job B (released
// later); a job's Acquire evicts the chat-warm slot: no SaveSlot call
// and no Jobs call naming "chat".
func TestAcquireChatEvictedChatNotSaved(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	lc, err := m.AcquireChat(ctx, 0)
	if err != nil {
		t.Fatalf("AcquireChat(0): %v", err)
	}
	chat(t, eng, ctx, lc.Slot, "c1", 4000, 1000) // the chat's 5000 tokens
	m.Release(lc, 5000)

	lb, err := m.Acquire(ctx, "B")
	if err != nil {
		t.Fatalf("Acquire(B): %v", err)
	}
	if lb.Slot != 1 {
		t.Fatalf("Acquire(B): Slot = %d, want the cold slot 1", lb.Slot)
	}
	chat(t, eng, ctx, lb.Slot, "B", 400, 100)
	m.Release(lb, 500)

	lc2, err := m.Acquire(ctx, "C")
	if err != nil {
		t.Fatalf("Acquire(C): %v", err)
	}
	if lc2.Slot != 0 {
		t.Errorf("Acquire(C): Slot = %d, want the evicted chat slot 0", lc2.Slot)
	}
	if saved := eng.Saved(); len(saved) != 0 {
		t.Errorf("engine saved %v, want no SaveSlot call for the evicted chat cache", saved)
	}
	if got := jobs.callsFor(ChatOwner); len(got) != 0 {
		t.Errorf("jobs saw calls %v naming %q, want none", got, ChatOwner)
	}
}

// TestAcquireChatNeverCallsJobs: after a cold lease, a warm reuse and
// a lease that evicts a job's savable cache, the store saw no
// Get/SetSnapshot/SetWarmSlot with id "chat".
func TestAcquireChatNeverCallsJobs(t *testing.T) {
	eng := fake.New(2)
	jobs := newMemJobs()
	m := New(Config{Slots: []int{0, 1}, SnapshotMinTokens: 1000}, eng, jobs)
	ctx := context.Background()

	l, err := m.AcquireChat(ctx, 1) // cold lease on the prefer slot
	if err != nil {
		t.Fatalf("AcquireChat(1): %v", err)
	}
	m.Release(l, 300)
	if _, err := m.AcquireChat(ctx, 1); err != nil { // warm reuse
		t.Fatalf("AcquireChat(1) again: %v", err)
	}
	la, err := m.Acquire(ctx, "A") // the job takes the other cold slot
	if err != nil {
		t.Fatalf("Acquire(A): %v", err)
	}
	if la.Slot != 0 {
		t.Fatalf("Acquire(A): Slot = %d, want 0", la.Slot)
	}
	chat(t, eng, ctx, la.Slot, "A", 4000, 1000) // A's 5000 tokens
	m.Release(la, 5000)
	if _, err := m.AcquireChat(ctx, 0); err != nil { // evicts A's savable cache
		t.Fatalf("AcquireChat(0): %v", err)
	}

	if got := jobs.callsFor(ChatOwner); len(got) != 0 {
		t.Errorf("jobs saw calls %v naming %q; the manager never calls Jobs for chat", got, ChatOwner)
	}
}
