package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ledger"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/snaptier"
)

// TestBuildLedgerOff: a zero memory.cap_mb (the key is off) returns a
// nil ledger and leaves the store's own cap (M7.2) in charge.
func TestBuildLedgerOff(t *testing.T) {
	ram := t.TempDir()
	disk := t.TempDir()
	cfg := config.Default()
	cfg.Engine.SlotDir = ram
	cfg.Snapshot.DiskDir = disk
	cfg.Memory.CapMB = 0

	store, err := snaptier.New(ram, disk, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.SetCap(1 << 20) // as buildTiers would have set it

	if l := buildLedger(cfg, fake.New(1), store, prometheus.NewRegistry(), time.Second); l != nil {
		t.Fatalf("buildLedger with cap_mb 0 = %v, want nil", l)
	}
	if got := store.Stats().CapBytes; got != 1<<20 {
		t.Fatalf("store cap = %d, want the store's own cap left in charge (1<<20)", got)
	}
}

// TestBuildLedgerOn: with memory.cap_mb set, the ledger evicts a
// snapshot holder over the cap — the RAM file goes, and the disk copy
// (the fallback) keeps its sha256.
func TestBuildLedgerOn(t *testing.T) {
	ram := t.TempDir()
	disk := t.TempDir()
	cfg := config.Default()
	cfg.Engine.SlotDir = ram
	cfg.Snapshot.DiskDir = disk
	cfg.Memory.CapMB = 1 // a 1 MiB unified cap

	store, err := snaptier.New(ram, disk, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	l := buildLedger(cfg, fake.New(1), store, prometheus.NewRegistry(), 2*time.Millisecond)
	if l == nil {
		t.Fatal("buildLedger with cap_mb 1 = nil, want a ledger")
	}
	if got := store.Stats().CapBytes; got != 0 {
		t.Fatalf("store cap = %d, want 0: the store's own pass must step aside", got)
	}

	body := make([]byte, 2<<20) // 2 MiB, over the 1 MiB cap
	for i := range body {
		body[i] = byte(i % 251)
	}
	if err := os.WriteFile(filepath.Join(ram, "j1.bin"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	store.Written("j1.bin")
	fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := store.Flush(fctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// The feed tick Puts the holder (the disk copy makes it evictable);
	// the pass then evicts it. Wait for the RAM file to go.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(ram, "j1.bin")); errors.Is(err, fs.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RAM file not evicted within the deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}

	got, err := os.ReadFile(filepath.Join(disk, "j1.bin"))
	if err != nil {
		t.Fatalf("disk copy missing: %v", err)
	}
	if sha256.Sum256(got) != sha256.Sum256(body) {
		t.Fatal("disk copy's sha256 changed: the eviction must keep it intact")
	}
	if s := l.Stats(); s.EvictedSnapshots < 1 {
		t.Fatalf("ledger evicted %d snapshots, want >= 1", s.EvictedSnapshots)
	}
}

// TestLedgerSwapsResident: a scripted engine that switches its model:
// the old model's evictor — ledger.Forget on its path — is called (the
// holder leaves the ledger, the file itself is untouched), and the new
// model ends up Resident.
func TestLedgerSwapsResident(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "modelA.gguf")
	pathB := filepath.Join(dir, "modelB.gguf")
	// modelA is over the 1 MiB cap (its stat size is what the ledger
	// tracks after the swap); modelB fits.
	if err := os.WriteFile(pathA, make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, make([]byte, 64<<10), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Memory.CapMB = 1 // the 2 MiB model A over the cap
	eng := fake.New(1)
	eng.SetInfo(engine.ModelInfo{ModelFile: pathA, ModelBytes: 2 << 20})

	l := buildLedger(cfg, eng, nil, prometheus.NewRegistry(), 2*time.Millisecond)
	if l == nil {
		t.Fatal("buildLedger = nil, want a ledger")
	}
	waitHolder(t, l, pathA, true) // first sight: pinned as Resident

	eng.SetInfo(engine.ModelInfo{ModelFile: pathB, ModelBytes: 64 << 10})
	waitHolder(t, l, pathB, true) // the swap: the new model is pinned
	waitGone(t, l, pathA)          // the old model was evicted through Forget

	if s := l.Stats(); s.EvictedWeights < 1 {
		t.Fatalf("ledger evicted %d weights, want >= 1 (the old model's Forget)", s.EvictedWeights)
	}
	if _, err := os.Stat(pathA); err != nil {
		t.Fatalf("Forget removed the model file itself: %v", err)
	}
}

// waitHolder waits until l holds name with the given resident flag.
func waitHolder(t *testing.T, l *ledger.Ledger, name string, resident bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, h := range l.Holders() {
			if h.Name == name && h.Resident == resident {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s resident=%v; holders: %v", name, resident, l.Holders())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitGone waits until l no longer holds name.
func waitGone(t *testing.T, l *ledger.Ledger, name string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		gone := true
		for _, h := range l.Holders() {
			if h.Name == name {
				gone = false
			}
		}
		if gone {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s to leave the ledger; holders: %v", name, l.Holders())
		}
		time.Sleep(2 * time.Millisecond)
	}
}
