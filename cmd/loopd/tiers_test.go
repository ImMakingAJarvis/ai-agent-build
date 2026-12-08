package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/snaptier"
)

// TestBuildTiersOff: an empty snapshot.disk_dir — the default — turns
// tiering off: nil tiers, a nil hook and a no-op close, no error, and
// the registerer is never touched (nil stands in for it).
func TestBuildTiersOff(t *testing.T) {
	cfg := config.Default()
	if cfg.Snapshot.DiskDir != "" {
		t.Fatalf("default config must leave snapshot.disk_dir empty")
	}
	tiers, hook, closeFn, err := buildTiers(cfg, nil)
	if err != nil {
		t.Fatalf("buildTiers: %v", err)
	}
	if tiers != nil {
		t.Fatalf("tiers = %v, want nil", tiers)
	}
	if hook != nil {
		t.Fatal("hook != nil, want nil")
	}
	closeFn() // must be a safe no-op
}

// TestBuildTiersOn: with both dirs set, buildTiers returns a non-nil
// tier store; a snapshot Written to RAM is on disk after the close func
// has drained the write-behind.
func TestBuildTiersOn(t *testing.T) {
	ram := t.TempDir()
	disk := t.TempDir()
	cfg := config.Default()
	cfg.Engine.SlotDir = ram
	cfg.Snapshot.DiskDir = disk

	tiers, _, closeFn, err := buildTiers(cfg, prometheus.NewRegistry())
	if err != nil {
		t.Fatalf("buildTiers: %v", err)
	}
	if tiers == nil {
		t.Fatal("tiers = nil, want a store")
	}
	if _, err := os.Stat(disk); err != nil {
		t.Fatalf("disk dir not created: %v", err)
	}

	body := []byte("kv-cache-bytes")
	if err := os.WriteFile(filepath.Join(ram, "s0.bin"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	tiers.Written("s0.bin")

	closeFn() // flushes the write-behind

	got, err := os.ReadFile(filepath.Join(disk, "s0.bin"))
	if err != nil {
		t.Fatalf("write-behind did not copy the snapshot to disk: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("disk copy = %q, want %q", got, body)
	}
}

// TestBuildTiersBadRAMDir: the RAM dir is the engine's mount and must
// already exist; a missing one is an error at start, not a silent off.
func TestBuildTiersBadRAMDir(t *testing.T) {
	cfg := config.Default()
	cfg.Engine.SlotDir = filepath.Join(t.TempDir(), "does-not-exist")
	cfg.Snapshot.DiskDir = t.TempDir()

	tiers, hook, closeFn, err := buildTiers(cfg, prometheus.NewRegistry())
	if err == nil {
		t.Fatal("buildTiers with a missing RAM dir must fail")
	}
	if tiers != nil {
		t.Fatalf("on error tiers = %v, want nil", tiers)
	}
	if hook != nil {
		t.Fatal("on error hook != nil, want nil")
	}
	if closeFn != nil {
		t.Fatal("on error close func != nil, want nil")
	}
}

// TestBuildTiersCapEvicts (card m7-2f): buildTiers passes
// snapshot.ram_cap_mb to the store: a RAM snapshot over the cap is
// evicted from RAM once the write-behind has written its durable copy —
// the disk copy stays.
func TestBuildTiersCapEvicts(t *testing.T) {
	ram := t.TempDir()
	disk := t.TempDir()
	cfg := config.Default()
	cfg.Engine.SlotDir = ram
	cfg.Snapshot.DiskDir = disk
	cfg.Snapshot.RamCapMB = 1 // a 1 MiB cap

	tiers, hook, closeFn, err := buildTiers(cfg, prometheus.NewRegistry())
	if err != nil {
		t.Fatalf("buildTiers: %v", err)
	}
	if hook == nil {
		t.Fatal("hook = nil, want the store's waiting hook")
	}

	body := make([]byte, 2<<20) // 2 MiB, over the 1 MiB cap
	if err := os.WriteFile(filepath.Join(ram, "j1.bin"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	tiers.Written("j1.bin")

	closeFn() // flushes the write-behind; the eviction follows the copy

	if _, err := os.Stat(filepath.Join(disk, "j1.bin")); err != nil {
		t.Fatalf("disk copy missing after close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ram, "j1.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("RAM file still present after the cap eviction: %v", err)
	}
}

// TestBuildTiersHookFlagsWaiting (card m7-2f): the hook flags the
// parked job's snapshot "<jobID>.bin" as waiting in the store: over the
// cap, the flagged snapshot evicts before a less recently used one and
// even before a newer one.
func TestBuildTiersHookFlagsWaiting(t *testing.T) {
	ram := t.TempDir()
	disk := t.TempDir()
	cfg := config.Default()
	cfg.Engine.SlotDir = ram
	cfg.Snapshot.DiskDir = disk
	cfg.Snapshot.RamCapMB = 1 // a 1 MiB cap: two 1 MiB files are over

	tiers, hook, closeFn, err := buildTiers(cfg, prometheus.NewRegistry())
	if err != nil {
		t.Fatalf("buildTiers: %v", err)
	}
	store, ok := tiers.(*snaptier.Store)
	if !ok {
		t.Fatalf("tiers = %T, want *snaptier.Store", tiers)
	}
	defer closeFn()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	write := func(name string) {
		body := make([]byte, 1<<20) // 1 MiB
		if err := os.WriteFile(filepath.Join(ram, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		tiers.Written(name)
		if err := store.Flush(ctx); err != nil {
			t.Fatalf("Flush(%s): %v", name, err)
		}
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(ram, name))
		return err == nil
	}

	write("old.bin") // 1 MiB in RAM, at the cap: nothing evicts yet
	write("new.bin") // now 2 MiB: the least recently used, old.bin, goes
	if exists("old.bin") {
		t.Fatal("old.bin still in RAM after the second write over the cap")
	}

	hook("new", true) // the newer job parks on the owner's approval

	write("third.bin") // over the cap again: the waiting new.bin must go
	if exists("new.bin") {
		t.Fatal("waiting new.bin still in RAM: the flagged one must evict first")
	}
	if !exists("third.bin") {
		t.Fatal("third.bin evicted although the waiting new.bin was the candidate")
	}
}
