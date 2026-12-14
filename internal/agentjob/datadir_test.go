package agentjob

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestDataDirNeverRealStoreInTests: a test that forgets JARVIS_DATA_DIR
// must not write into ~/.local/share/jarvis (the 2026-12-12 "fix login"
// job loop).
func TestDataDirNeverRealStoreInTests(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JARVIS_DATA_DIR", "")
	got := DataDir()
	if strings.HasPrefix(got, home) || strings.Contains(got, filepath.Join(".local", "share", "jarvis")) {
		t.Fatalf("DataDir() = %q in a test binary, want a private temp dir", got)
	}
	if DataDir() != got {
		t.Fatalf("DataDir() not stable within one test process")
	}

	t.Setenv("JARVIS_DATA_DIR", "/x/y")
	if DataDir() != "/x/y" {
		t.Fatalf("JARVIS_DATA_DIR must still win")
	}
}
