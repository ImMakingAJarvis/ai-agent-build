// Package moe wraps an engine.Engine serving a mixture-of-experts model
// and reports the model's weight split to the unified memory budget
// (M7.3's ledger) as two separate entries (ELR-1, L3.1, card
// l3-1-moe-adapter).
//
// A MoE model served by llama.cpp keeps part of its expert weights hot
// in VRAM and pins the rest in host RAM. llama.cpp exposes no API for
// that split, so the caller declares it (the same reason M7.3f declares
// MLock). The adapter passes every Engine method through to the wrapped
// engine, sets ExpertOffload on the reported Caps, and turns the
// declared split into two ledger.Holder entries for the model ID the
// ledger already uses:
//
//   - <model>-vram: the VRAM-hot part. Resident, no fallback — it lives
//     in the engine, not in the page cache, so it is never an eviction
//     victim.
//   - <model>-ram: the RAM-pinned part. Resident, with the model file on
//     disk as the fallback.
package moe

import (
	"context"
	"errors"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ledger"
)

// Split is the declared VRAM-hot and RAM-pinned parts of a MoE model's
// weights, in bytes.
type Split struct {
	VramBytes int64
	RamBytes  int64
}

// Adapter wraps an engine.Engine and reports the MoE split as two
// separate ledger entries.
type Adapter struct {
	inner engine.Engine
	split Split
}

// New returns an Adapter around inner with the declared split. A nil
// inner or a split with both parts zero is an error.
func New(inner engine.Engine, split Split) (*Adapter, error) {
	if inner == nil || (split.VramBytes == 0 && split.RamBytes == 0) {
		return nil, errors.New("moe: empty split")
	}
	return &Adapter{inner: inner, split: split}, nil
}

// Split returns the declared split.
func (a *Adapter) Split() Split { return a.split }

// LedgerEntries returns the split as ledger holders for the model
// identified by name (the model ID the ledger already uses for that
// model), one entry per non-zero part: the VRAM-hot holder first, then
// the RAM-pinned holder. A zero part is omitted.
func (a *Adapter) LedgerEntries(name string, now time.Time) []ledger.Holder {
	var out []ledger.Holder
	if a.split.VramBytes != 0 {
		out = append(out, ledger.Holder{
			Name:     name + "-vram",
			Kind:     ledger.KindWeight,
			Bytes:    a.split.VramBytes,
			Touch:    now,
			Resident: true, // it lives in the engine, not the page cache
			Fallback: false,
		})
	}
	if a.split.RamBytes != 0 {
		out = append(out, ledger.Holder{
			Name:     name + "-ram",
			Kind:     ledger.KindWeight,
			Bytes:    a.split.RamBytes,
			Touch:    now,
			Resident: true, // pinned in RAM
			Fallback: true, // the model file on disk is the fallback
		})
	}
	return out
}

// Info reports the loaded model and the engine build.
func (a *Adapter) Info(ctx context.Context) (engine.ModelInfo, error) {
	return a.inner.Info(ctx)
}

// Caps reports the inner engine's caps with ExpertOffload set: a
// wrapped engine serving a MoE model offloads experts by definition.
func (a *Adapter) Caps() engine.Caps {
	caps := a.inner.Caps()
	caps.ExpertOffload = true
	return caps
}

// Slots reports the state of every engine slot.
func (a *Adapter) Slots(ctx context.Context) ([]engine.SlotState, error) {
	return a.inner.Slots(ctx)
}

// Chat starts a streaming reply for req and returns its Stream.
func (a *Adapter) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	return a.inner.Chat(ctx, req)
}

// SaveSlot writes slot's KV cache to a named snapshot file.
func (a *Adapter) SaveSlot(ctx context.Context, slot int, name string) (engine.SnapshotMeta, error) {
	return a.inner.SaveSlot(ctx, slot, name)
}

// RestoreSlot loads a named snapshot file into slot.
func (a *Adapter) RestoreSlot(ctx context.Context, slot int, name string) error {
	return a.inner.RestoreSlot(ctx, slot, name)
}

// EraseSlot drops slot's KV cache.
func (a *Adapter) EraseSlot(ctx context.Context, slot int) error {
	return a.inner.EraseSlot(ctx, slot)
}

// Health reports whether the backend is ready to serve.
func (a *Adapter) Health(ctx context.Context) error {
	return a.inner.Health(ctx)
}

var _ engine.Engine = (*Adapter)(nil)