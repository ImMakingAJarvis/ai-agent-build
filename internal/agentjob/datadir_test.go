package agentjob

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenExistingNeverCreates: opening a store that is not there reports
// ErrNoStore (with the fix in the message) and creates nothing. A command
// that opened lazily must not leave an empty second store behind — the
// 2026-12-13 six-lost-plan-jobs failure.
func TestOpenExistingNeverCreates(t *testing.T) {
	dir := t.TempDir()
	_, err := OpenExisting(dir)
	if !errors.Is(err, ErrNoStore) {
		t.Fatalf("OpenExisting = %v, want ErrNoStore", err)
	}
	msg := err.Error()
	for _, want := range []string{"no job store", filepath.Join(dir, "jobs"), "sudo -u agent jarvis-jobs", "JARVIS_DATA_DIR"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message %q does not mention %q", msg, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "jobs")); !os.IsNotExist(err) {
		t.Fatalf("OpenExisting created the store: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("OpenExisting wrote into %s: %v", dir, entries)
	}
}

// TestOpenExistingAfterOpen: Open (the first install, and the tests) still
// creates the store and OpenExisting then opens it.
func TestOpenExistingAfterOpen(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	st, err := OpenExisting(dir)
	if err != nil {
		t.Fatalf("OpenExisting after Open: %v", err)
	}
	if st.Dir() != dir {
		t.Fatalf("OpenExisting returned dir %q, want %q", st.Dir(), dir)
	}
}

// TestOpenExistingNotADirectory: a stray file named jobs is not a store.
func TestOpenExistingNotADirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "jobs"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenExisting(dir); !errors.Is(err, ErrNoStore) {
		t.Fatalf("OpenExisting on a file = %v, want ErrNoStore", err)
	}
}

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
