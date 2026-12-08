package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// TestBuildTiersOff: an empty snapshot.disk_dir — the default — turns
// tiering off: nil tiers and a no-op close, no error, and the registerer
// is never touched (nil stands in for it).
func TestBuildTiersOff(t *testing.T) {
	cfg := config.Default()
	if cfg.Snapshot.DiskDir != "" {
		t.Fatalf("default config must leave snapshot.disk_dir empty")
	}
	tiers, closeFn, err := buildTiers(cfg, nil)
	if err != nil {
		t.Fatalf("buildTiers: %v", err)
	}
	if tiers != nil {
		t.Fatalf("tiers = %v, want nil", tiers)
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

	tiers, closeFn, err := buildTiers(cfg, prometheus.NewRegistry())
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

	tiers, closeFn, err := buildTiers(cfg, prometheus.NewRegistry())
	if err == nil {
		t.Fatal("buildTiers with a missing RAM dir must fail")
	}
	if tiers != nil {
		t.Fatalf("on error tiers = %v, want nil", tiers)
	}
	if closeFn != nil {
		t.Fatal("on error close func != nil, want nil")
	}
}
