// Tests for the two-tier snapshot store (ELR-1, M7.1, card m7-1c).
// They are written before the implementation and stay skipped until
// the implementation cards make them pass: the write-behind tests
// (card m7-1d) each start with t.Skip("enabled by card m7-1d"), the
// Ensure/Drop/Scan tests (card m7-1e) with t.Skip("enabled by card
// m7-1e"). Every test uses t.TempDir for the RAM and disk tiers.
package snaptier

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// newStore builds the store over two fresh temp dirs.
func newStore(t *testing.T, ram, disk string, queue int) *Store {
	t.Helper()
	s, err := New(ram, disk, queue)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// writeTier writes a file directly into a tier, the way the engine
// (RAM) or a finished write-behind copy (disk) would.
func writeTier(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatalf("write %s/%s: %v", dir, name, err)
	}
}

// --- Write-behind (card m7-1c, tests first; enabled by card m7-1d) ---

// TestWrittenCopiesToDisk: the engine writes a file in RAM; Written
// queues it, Flush waits for the copy, and the disk copy is byte equal
// with Stats().Copied 1.
func TestWrittenCopiesToDisk(t *testing.T) {
	t.Skip("enabled by card m7-1d")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	writeTier(t, ram, "A.bin", []byte("hello"))
	s.Written("A.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(disk, "A.bin"))
	if err != nil {
		t.Fatalf("disk copy missing: %v", err)
	}
	if !bytes.Equal(got, []byte("hello")) {
		t.Errorf("disk copy = %q, want %q", got, "hello")
	}
	if st := s.Stats(); st.Copied != 1 {
		t.Errorf("Stats().Copied = %d, want 1", st.Copied)
	}
}

// TestWrittenNeverBlocks: with a queue of one and an 8 MiB file to
// copy, 50 Written calls return in under 200 ms — the queue drops the
// oldest name, it never blocks the caller.
func TestWrittenNeverBlocks(t *testing.T) {
	t.Skip("enabled by card m7-1d")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 1)
	defer s.Close()

	big := make([]byte, 8<<20)
	writeTier(t, ram, "big.bin", big)
	start := time.Now()
	for i := 0; i < 50; i++ {
		s.Written("big.bin")
	}
	if el := time.Since(start); el > 200*time.Millisecond {
		t.Errorf("50 Written calls took %v, want under 200 ms (Written must never block)", el)
	}
}

// TestWrittenOverwriteRecopies: the engine rewrites the RAM file and
// calls Written again; after Flush the disk copy holds the new bytes
// (a name queued twice is copied once, after its latest write).
func TestWrittenOverwriteRecopies(t *testing.T) {
	t.Skip("enabled by card m7-1d")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	writeTier(t, ram, "A.bin", []byte("old"))
	s.Written("A.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	writeTier(t, ram, "A.bin", []byte("new bytes"))
	s.Written("A.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush again: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(disk, "A.bin"))
	if err != nil {
		t.Fatalf("disk copy missing: %v", err)
	}
	if !bytes.Equal(got, []byte("new bytes")) {
		t.Errorf("disk copy = %q, want %q (the re-written bytes)", got, "new bytes")
	}
}

// TestMissingRAMFileCountsCopyError: Written for a name whose RAM file
// does not exist: the copy fails, Flush still returns, and
// Stats().CopyErrors is 1.
func TestMissingRAMFileCountsCopyError(t *testing.T) {
	t.Skip("enabled by card m7-1d")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	s.Written("ghost.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if st := s.Stats(); st.CopyErrors != 1 {
		t.Errorf("Stats().CopyErrors = %d, want 1", st.CopyErrors)
	}
}

// TestCloseFlushes: Close waits for the queued copy to land before it
// returns, and a second Close returns nil.
func TestCloseFlushes(t *testing.T) {
	t.Skip("enabled by card m7-1d")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)

	writeTier(t, ram, "A.bin", []byte("bye"))
	s.Written("A.bin")
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(disk, "A.bin"))
	if err != nil {
		t.Fatalf("Close must flush the pending copy: %v", err)
	}
	if !bytes.Equal(got, []byte("bye")) {
		t.Errorf("disk copy = %q, want %q", got, "bye")
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close = %v, want nil (safe to call twice)", err)
	}
}

// TestBadNamesIgnored: an empty name, a name with "/" and a name with
// ".." are refused: Written ignores them, so nothing is copied, queued
// or errored.
func TestBadNamesIgnored(t *testing.T) {
	t.Skip("enabled by card m7-1d")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	s.Written("")
	s.Written("a/b.bin")
	s.Written("..")
	s.Written("../escape.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if st := s.Stats(); st.Copied != 0 || st.CopyErrors != 0 || st.Pending != 0 {
		t.Errorf("bad names must be ignored, Stats() = %+v", st)
	}
}

// --- Ensure / Drop / Scan (card m7-1c, tests first; enabled by card
// m7-1e) ---

// TestEnsureRAMHit: the file is already in RAM: Ensure returns nil and
// Stats().RAMHits is 1.
func TestEnsureRAMHit(t *testing.T) {
	t.Skip("enabled by card m7-1e")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	writeTier(t, ram, "A.bin", []byte("hot"))
	if err := s.Ensure("A.bin"); err != nil {
		t.Fatalf("Ensure(A): %v", err)
	}
	if st := s.Stats(); st.RAMHits != 1 {
		t.Errorf("Stats().RAMHits = %d, want 1", st.RAMHits)
	}
}

// TestEnsureRestoresFromDisk: the file is only on disk (a reboot lost
// the RAM copy): Ensure restores it into RAM with CopyAtomic, the
// bytes are equal and Stats().DiskHits is 1.
func TestEnsureRestoresFromDisk(t *testing.T) {
	t.Skip("enabled by card m7-1e")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	writeTier(t, disk, "A.bin", []byte("cold"))
	if err := s.Ensure("A.bin"); err != nil {
		t.Fatalf("Ensure(A): %v", err)
	}
	got, err := os.ReadFile(filepath.Join(ram, "A.bin"))
	if err != nil {
		t.Fatalf("Ensure must restore into RAM: %v", err)
	}
	if !bytes.Equal(got, []byte("cold")) {
		t.Errorf("RAM copy = %q, want %q", got, "cold")
	}
	if st := s.Stats(); st.DiskHits != 1 {
		t.Errorf("Stats().DiskHits = %d, want 1", st.DiskHits)
	}
}

// TestEnsureMissing: the name is in neither tier: Ensure returns
// ErrMissing (which wraps fs.ErrNotExist) and Stats().Misses is 1.
func TestEnsureMissing(t *testing.T) {
	t.Skip("enabled by card m7-1e")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	err := s.Ensure("ghost.bin")
	if !errors.Is(err, ErrMissing) {
		t.Fatalf("Ensure(ghost) = %v, want ErrMissing", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Ensure(ghost) = %v, want it to wrap fs.ErrNotExist", err)
	}
	if st := s.Stats(); st.Misses != 1 {
		t.Errorf("Stats().Misses = %d, want 1", st.Misses)
	}
}

// TestDropBothTiers: Drop removes the name from RAM and disk; a
// missing file is not an error.
func TestDropBothTiers(t *testing.T) {
	t.Skip("enabled by card m7-1e")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	writeTier(t, ram, "A.bin", []byte("r"))
	writeTier(t, disk, "A.bin", []byte("d"))
	if err := s.Drop("A.bin"); err != nil {
		t.Fatalf("Drop(A): %v", err)
	}
	for _, dir := range []string{ram, disk} {
		if _, err := os.Lstat(filepath.Join(dir, "A.bin")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("A.bin still present in %s: %v", dir, err)
		}
	}
	if err := s.Drop("ghost.bin"); err != nil {
		t.Errorf("Drop(ghost) = %v, want nil (a missing file is not an error)", err)
	}
}

// TestDropCancelsQueuedCopy: big.bin occupies the copy goroutine while
// A.bin sits in the queue behind it; Drop(A) cancels the queued copy,
// so after Flush A.bin never reaches disk.
func TestDropCancelsQueuedCopy(t *testing.T) {
	t.Skip("enabled by card m7-1e")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 1)
	defer s.Close()

	big := make([]byte, 8<<20)
	writeTier(t, ram, "big.bin", big)
	s.Written("big.bin") // the goroutine copies it while the test runs
	writeTier(t, ram, "A.bin", []byte("x"))
	s.Written("A.bin") // queued behind big.bin
	if err := s.Drop("A.bin"); err != nil {
		t.Fatalf("Drop(A): %v", err)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if _, err := os.Stat(filepath.Join(disk, "A.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the queued copy of A must be cancelled, not copied to disk: %v", err)
	}
}

// TestScanListsDiskOnly: Scan lists the names in diskDir that are not
// in ramDir (what a reboot lost from RAM), sorted; a name present in
// both tiers is not listed.
func TestScanListsDiskOnly(t *testing.T) {
	t.Skip("enabled by card m7-1e")
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	writeTier(t, disk, "b.bin", []byte("1"))
	writeTier(t, disk, "a.bin", []byte("2"))
	writeTier(t, disk, "both.bin", []byte("3"))
	writeTier(t, ram, "both.bin", []byte("3"))
	writeTier(t, ram, "ramonly.bin", []byte("4"))

	got := s.Scan()
	want := []string{"a.bin", "b.bin"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Scan() = %v, want %v (disk-only names, sorted)", got, want)
	}
}
