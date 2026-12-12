package moe

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ledger"
)

// TestNewRejects covers the constructor: a nil inner and a split with
// both parts zero are errors; a valid split is stored as declared.
func TestNewRejects(t *testing.T) {
	if _, err := New(nil, Split{VramBytes: 10}); err == nil {
		t.Error("nil inner: want error, got nil")
	}
	if _, err := New(fake.New(1), Split{}); err == nil {
		t.Error("both parts zero: want error, got nil")
	} else if err.Error() != "moe: empty split" {
		t.Errorf("both parts zero: message = %q, want %q", err.Error(), "moe: empty split")
	}
	split := Split{VramBytes: 10, RamBytes: 20}
	a, err := New(fake.New(1), split)
	if err != nil {
		t.Fatalf("valid split: unexpected error %v", err)
	}
	if got := a.Split(); got != split {
		t.Errorf("Split() = %+v, want %+v", got, split)
	}
}

// TestDelegation checks every Engine method passes through to the
// wrapped fake: Info, Slots, Health, Chat (the scripted stream),
// SaveSlot, RestoreSlot and EraseSlot.
func TestDelegation(t *testing.T) {
	ctx := context.Background()
	f := fake.New(2)
	f.SetInfo(engine.ModelInfo{ID: "moe-model", ContextTokens: 32768, ModelBytes: 1234})
	f.Script("hi", fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hello"},
		PromptTokens: 5,
		OutputTokens: 7,
		Delay:        time.Second,
	})
	a, err := New(f, Split{VramBytes: 100, RamBytes: 200})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	info, err := a.Info(ctx)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.ID != "moe-model" || info.ContextTokens != 32768 || info.ModelBytes != 1234 {
		t.Errorf("Info = %+v, want the fake's ModelInfo", info)
	}

	slots, err := a.Slots(ctx)
	if err != nil {
		t.Fatalf("Slots: %v", err)
	}
	if len(slots) != 2 {
		t.Errorf("Slots: got %d slots, want 2", len(slots))
	}

	if err := a.Health(ctx); err != nil {
		t.Errorf("Health: %v", err)
	}

	st, err := a.Chat(ctx, engine.ChatRequest{
		Slot:     0,
		Messages: []engine.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	ch1, err := st.Recv()
	if err != nil {
		t.Fatalf("Chat recv 1: %v", err)
	}
	if ch1.Text != "hello" || ch1.Done {
		t.Errorf("chunk 1 = %+v, want text %q and Done false", ch1, "hello")
	}
	ch2, err := st.Recv()
	if err != nil {
		t.Fatalf("Chat recv 2: %v", err)
	}
	if !ch2.Done || ch2.OutputTokens != 7 || ch2.PromptTokens != 5 ||
		ch2.Message == nil || ch2.Message.Content != "hello" {
		t.Errorf("chunk 2 = %+v, want the Done chunk with the reply and token counts", ch2)
	}
	if _, err := st.Recv(); err != io.EOF {
		t.Errorf("Chat recv after Done: err = %v, want io.EOF", err)
	}
	if err := st.Close(); err != nil {
		t.Errorf("Stream.Close: %v", err)
	}

	meta, err := a.SaveSlot(ctx, 0, "snap1")
	if err != nil {
		t.Fatalf("SaveSlot: %v", err)
	}
	if meta.Tokens != 12 {
		t.Errorf("SaveSlot tokens = %d, want 12", meta.Tokens)
	}
	if saved := f.Saved(); saved["snap1"] != 12 {
		t.Errorf("fake Saved = %v, want snap1 -> 12", saved)
	}

	if err := a.EraseSlot(ctx, 0); err != nil {
		t.Fatalf("EraseSlot: %v", err)
	}
	if key, _ := f.SlotKey(0); key != "" {
		t.Errorf("after EraseSlot: slot key = %q, want empty", key)
	}

	if err := a.RestoreSlot(ctx, 0, "snap1"); err != nil {
		t.Fatalf("RestoreSlot: %v", err)
	}
	if key, _ := f.SlotKey(0); key != "hi" {
		t.Errorf("after RestoreSlot: slot key = %q, want %q", key, "hi")
	}
}

// TestCaps checks the inner engine's caps come back unchanged except
// ExpertOffload, which the adapter sets.
func TestCaps(t *testing.T) {
	f := fake.New(1)
	f.MLock = true
	a, err := New(f, Split{VramBytes: 1, RamBytes: 2})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	inner := f.Caps()
	got := a.Caps()
	if !got.ExpertOffload {
		t.Error("Caps().ExpertOffload = false, want true")
	}
	if got.SlotSave != inner.SlotSave || got.SleepWake != inner.SleepWake ||
		got.Priority != inner.Priority || got.VariableTickCost != inner.VariableTickCost ||
		got.MLock != inner.MLock {
		t.Errorf("Caps() = %+v, want the fake's caps %+v with ExpertOffload true", got, inner)
	}
}

// TestLedgerEntries checks a both-non-zero split becomes exactly two
// holders with the card's exact values, vram first.
func TestLedgerEntries(t *testing.T) {
	a, err := New(fake.New(1), Split{VramBytes: 11, RamBytes: 22})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	got := a.LedgerEntries("qwen3-moe", now)
	if len(got) != 2 {
		t.Fatalf("LedgerEntries: got %d holders, want 2: %+v", len(got), got)
	}
	want := []ledger.Holder{
		{Name: "qwen3-moe-vram", Kind: ledger.KindWeight, Bytes: 11, Touch: now, Resident: true, Fallback: false},
		{Name: "qwen3-moe-ram", Kind: ledger.KindWeight, Bytes: 22, Touch: now, Resident: true, Fallback: true},
	}
	for i, h := range got {
		if h != want[i] {
			t.Errorf("holder %d = %+v, want %+v", i, h, want[i])
		}
	}
}

// TestLedgerEntriesOmitsZero checks a zero part is omitted: with
// RamBytes zero only the -vram holder comes back.
func TestLedgerEntriesOmitsZero(t *testing.T) {
	a, err := New(fake.New(1), Split{VramBytes: 11})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	got := a.LedgerEntries("m", now)
	if len(got) != 1 {
		t.Fatalf("LedgerEntries: got %d holders, want 1: %+v", len(got), got)
	}
	if got[0].Name != "m-vram" || got[0].Bytes != 11 {
		t.Errorf("holder 0 = %+v, want the -vram holder with 11 bytes", got[0])
	}
}