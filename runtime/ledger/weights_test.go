package ledger

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func TestForgetKeepsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "weights.bin")
	data := make([]byte, 4<<20)
	for i := range data {
		data[i] = byte(i % 251)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Read it fully so its pages are in the page cache.
	if _, err := os.ReadFile(path); err != nil {
		t.Fatalf("read: %v", err)
	}
	size, err := Forget(path)
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if size != int64(len(data)) {
		t.Fatalf("size = %d, want %d", size, len(data))
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("re-read: %v", err)
	}
	if len(after) != len(data) {
		t.Fatalf("size after Forget = %d, want %d", len(after), len(data))
	}
	if sha256.Sum256(after) != sha256.Sum256(data) {
		t.Fatal("file contents changed after Forget")
	}
}

func TestForgetMissing(t *testing.T) {
	size, err := Forget(filepath.Join(t.TempDir(), "missing.bin"))
	if err == nil {
		t.Fatal("want an error for a path that does not exist")
	}
	if size != 0 {
		t.Fatalf("size = %d, want 0", size)
	}
}
