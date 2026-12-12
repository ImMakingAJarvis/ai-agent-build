package snaptier

import (
	"bytes"
	"errors"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyAtomicContent(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	src := filepath.Join(srcDir, "src.bin")
	dst := filepath.Join(dstDir, "src.bin")

	rnd := rand.New(rand.NewSource(1))
	want := make([]byte, 3<<20)
	if _, err := rnd.Read(want); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatal(err)
	}

	n, err := CopyAtomic(src, dst)
	if err != nil {
		t.Fatalf("CopyAtomic: %v", err)
	}
	if n != int64(len(want)) {
		t.Fatalf("bytes copied = %d, want %d", n, len(want))
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("dst content differs from src")
	}
}

func TestCopyAtomicOverwrites(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	src := filepath.Join(srcDir, "src.bin")
	dst := filepath.Join(dstDir, "src.bin")

	old := []byte("old snapshot payload, deliberately longer than the new one")
	if err := os.WriteFile(dst, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	n, err := CopyAtomic(src, dst)
	if err != nil {
		t.Fatalf("CopyAtomic: %v", err)
	}
	if n != int64(len("new")) {
		t.Fatalf("bytes copied = %d, want %d", n, len("new"))
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("dst = %q, want %q", got, "new")
	}
}

func TestCopyAtomicMissingSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "missing.bin")
	dst := filepath.Join(dir, "dst.bin")

	_, err := CopyAtomic(src, dst)
	if err == nil {
		t.Fatal("CopyAtomic: expected error for missing source")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("errors.Is(err, fs.ErrNotExist) = false: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("dst dir not empty after failed copy: %d entries", len(entries))
	}
}

func TestCopyAtomicNoTempLeft(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	src := filepath.Join(srcDir, "snap.bin")
	dst := filepath.Join(dstDir, "snap.bin")

	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CopyAtomic(src, dst); err != nil {
		t.Fatalf("CopyAtomic: %v", err)
	}
	entries, err := os.ReadDir(dstDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "snap.bin" {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("dst dir entries = %v, want exactly [snap.bin]", names)
	}
}
