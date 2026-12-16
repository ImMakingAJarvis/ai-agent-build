package agentjob

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCloudWorkers covers the parallel-queue setting: a missing file reads
// as the default, Set persists and re-reads, out-of-range is rejected, and
// a corrupt file falls back to the default instead of failing the caller.
func TestCloudWorkers(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	// Missing: default.
	n, err := s.CloudWorkers()
	if err != nil || n != 1 {
		t.Fatalf("default: n=%d err=%v, want 1/nil", n, err)
	}

	// Set + re-read.
	if err := s.SetCloudWorkers(5); err != nil {
		t.Fatalf("set 5: %v", err)
	}
	if n, err := s.CloudWorkers(); err != nil || n != 5 {
		t.Fatalf("after set: n=%d err=%v, want 5/nil", n, err)
	}
	// The file is where the CLI and the scripts read it.
	p := filepath.Join(s.dir, "settings", "cloud_workers.json")
	if b, err := os.ReadFile(p); err != nil || strings.TrimSpace(string(b)) != `"5"` {
		t.Errorf("settings file: %q err=%v, want \"5\"", b, err)
	}

	// Out of range is rejected.
	if err := s.SetCloudWorkers(0); err == nil {
		t.Error("set 0: want error")
	}
	if err := s.SetCloudWorkers(7); err == nil {
		t.Error("set 7: want error")
	}
	if n, _ := s.CloudWorkers(); n != 5 {
		t.Errorf("n=%d after rejected sets, want 5", n)
	}

	// Corrupt value: default, no error. Through the settings seam, not the
	// file alone — in db mode store_settings is the truth and CloudWorkers
	// never sees a file-only stamp.
	if err := s.putSetting(settingCloudWorkers, "not-json"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CloudWorkers(); err != nil || n != 1 {
		t.Fatalf("corrupt: n=%d err=%v, want 1/nil", n, err)
	}
}

// TestGetSetSetting covers the generic key-value settings pair: a missing
// key reads empty, and set/re-read round-trips.
func TestGetSetSetting(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	v, err := s.GetSetting("nope")
	if err != nil || v != "" {
		t.Fatalf("missing: v=%q err=%v, want \"\"/nil", v, err)
	}
	if err := s.SetSetting("k", "v"); err != nil {
		t.Fatal(err)
	}
	v, err = s.GetSetting("k")
	if err != nil || v != "v" {
		t.Fatalf("round-trip: v=%q err=%v, want v/nil", v, err)
	}
}
