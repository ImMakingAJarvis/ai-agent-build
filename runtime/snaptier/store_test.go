// Tests for the two-tier snapshot store (ELR-1, M7.1, card m7-1c).
// They are written before the implementation; card m7-1d enabled the
// write-behind tests, card m7-1e the Ensure/Drop/Scan tests, card
// m7-2c the RAM-budget tests (card m7-2b, M7.2), and card m7-3e
// (M7.3) the Holders/EvictRAM tests.
// Every test uses t.TempDir for the RAM and disk tiers.
package snaptier

import (
	"bytes"
	"context"
	"crypto/sha256"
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

// --- RAM budget (card m7-2b, M7.2, tests first; enabled by card
// m7-2c) ---

// TestSetCapEvictsLRU: 3 files of 24 KiB, cap 48 KiB, all Flushed so
// every disk copy exists: the oldest Written is evicted, its disk
// file survives, RAMBytes 48 KiB, Evictions 1.
func TestSetCapEvictsLRU(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	for _, name := range []string{"a.bin", "b.bin", "c.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	s.SetCap(48 << 10)

	// a.bin (the oldest Written) is evicted from RAM; its disk file
	// survives.
	if _, err := os.Stat(filepath.Join(ram, "a.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a.bin still in RAM: the oldest Written must be evicted (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(disk, "a.bin")); err != nil {
		t.Errorf("a.bin's disk file must survive the eviction: %v", err)
	}
	st := s.Stats()
	if st.RAMBytes != 48<<10 {
		t.Errorf("RAMBytes = %d, want %d (the two survivors)", st.RAMBytes, 48<<10)
	}
	if st.Evictions != 1 {
		t.Errorf("Evictions = %d, want 1", st.Evictions)
	}
}

// TestEvictNeedsDiskCopy: chmod diskDir 0555 (and defer it back)
// before the second Written, so the second copy fails: CopyErrors 1.
// Cap 32 KiB with two 24 KiB files: only the first is a candidate, it
// is evicted, Evictions 1, the second stays in RAM and RAMBytes is
// under the cap.
func TestEvictNeedsDiskCopy(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	writeTier(t, ram, "a.bin", make([]byte, size))
	s.Written("a.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	// The disk tier is read-only now: the next copy fails.
	if err := os.Chmod(disk, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer os.Chmod(disk, 0o755)
	writeTier(t, ram, "b.bin", make([]byte, size))
	s.Written("b.bin") // its copy fails: CopyErrors 1
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	s.SetCap(32 << 10)

	// Only a.bin is a candidate (b.bin has no disk copy): a.bin is
	// evicted, b.bin stays in RAM, RAMBytes under the cap.
	if _, err := os.Stat(filepath.Join(ram, "a.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a.bin still in RAM: the only candidate must be evicted (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(ram, "b.bin")); err != nil {
		t.Errorf("b.bin has no disk copy, so it must stay in RAM: %v", err)
	}
	st := s.Stats()
	if st.CopyErrors != 1 {
		t.Errorf("CopyErrors = %d, want 1 (the second copy hit the read-only disk)", st.CopyErrors)
	}
	if st.Evictions != 1 {
		t.Errorf("Evictions = %d, want 1", st.Evictions)
	}
	if st.RAMBytes != 24<<10 {
		t.Errorf("RAMBytes = %d, want %d (b.bin only, under the cap)", st.RAMBytes, 24<<10)
	}
}

// TestWaitingEvictedFirst: 3 files, all Flushed; Waiting on the NEWEST
// name: the pass evicts the waiting newest, not the LRU, and
// EvictionsWaiting is 1.
func TestWaitingEvictedFirst(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	for _, name := range []string{"a.bin", "b.bin", "c.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	s.Waiting("c.bin", true) // the newest waits
	s.SetCap(48 << 10)

	// The waiting c.bin is evicted, not the LRU a.bin.
	if _, err := os.Stat(filepath.Join(ram, "c.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("c.bin still in RAM: waiting names are evicted first (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(ram, "a.bin")); err != nil {
		t.Errorf("a.bin (the LRU) must not be evicted while c.bin waits: %v", err)
	}
	st := s.Stats()
	if st.Evictions != 1 {
		t.Errorf("Evictions = %d, want 1", st.Evictions)
	}
	if st.EvictionsWaiting != 1 {
		t.Errorf("EvictionsWaiting = %d, want 1", st.EvictionsWaiting)
	}
	if st.RAMBytes != 48<<10 {
		t.Errorf("RAMBytes = %d, want %d", st.RAMBytes, 48<<10)
	}
}

// TestNoCandidateStopsOverCap: 2 files, no disk copy (chmod diskDir
// 0555 before both Written), cap 16 KiB: the pass finds no candidate,
// RAMBytes stays at 48 KiB, Evictions 0. Chmod back, Flush so the
// (re-queued) copies land, and the next pass evicts.
func TestNoCandidateStopsOverCap(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	if err := os.Chmod(disk, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer os.Chmod(disk, 0o755)
	for _, name := range []string{"a.bin", "b.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name) // both copies fail: read-only disk
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	s.SetCap(16 << 10)

	// No disk copy, no candidate: the pass stops over the cap.
	if st := s.Stats(); st.RAMBytes != 48<<10 {
		t.Errorf("RAMBytes = %d, want %d (over the cap, nothing evicted)", st.RAMBytes, 48<<10)
	}
	if st := s.Stats(); st.Evictions != 0 {
		t.Errorf("Evictions = %d, want 0 (no candidate without a disk copy)", st.Evictions)
	}
	// The copies can land now: re-queue them, Flush, and the next
	// pass has candidates and evicts.
	if err := os.Chmod(disk, 0o755); err != nil {
		t.Fatalf("chmod back: %v", err)
	}
	for _, name := range []string{"a.bin", "b.bin"} {
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if st := s.Stats(); st.Evictions < 1 {
		t.Errorf("Evictions = %d, want >= 1 (once the copies land the next pass evicts)", st.Evictions)
	}
}

// TestCapZeroNeverEvicts: cap 0 (the zero value) means no cap, no
// matter the sizes: nothing is evicted.
func TestCapZeroNeverEvicts(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	for _, name := range []string{"a.bin", "b.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	s.SetCap(0) // no cap

	st := s.Stats()
	if st.Evictions != 0 {
		t.Errorf("Evictions = %d, want 0 (cap 0 means no cap)", st.Evictions)
	}
	if st.RAMBytes != 48<<10 {
		t.Errorf("RAMBytes = %d, want %d (nothing evicted)", st.RAMBytes, 48<<10)
	}
	if st.CapBytes != 0 {
		t.Errorf("CapBytes = %d, want 0", st.CapBytes)
	}
}

// TestEnsureRAMHitRefreshesLRU: 2 files with disk copies; Ensure the
// older one (a RAM hit), then a cap that fits one: the other is
// evicted.
func TestEnsureRAMHitRefreshesLRU(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	for _, name := range []string{"a.bin", "b.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	// A RAM hit on the older file makes it the most recently used, so
	// the newer one is the LRU now.
	if err := s.Ensure("a.bin"); err != nil {
		t.Fatalf("Ensure(a): %v", err)
	}
	s.SetCap(24 << 10) // fits exactly one 24 KiB file

	// b.bin (the other, now-LRU) is evicted; a.bin stays.
	if _, err := os.Stat(filepath.Join(ram, "b.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("b.bin still in RAM: after the Ensure it is the LRU (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(ram, "a.bin")); err != nil {
		t.Errorf("a.bin (just Ensured) must stay in RAM: %v", err)
	}
	st := s.Stats()
	if st.Evictions != 1 {
		t.Errorf("Evictions = %d, want 1", st.Evictions)
	}
	if st.RAMBytes != 24<<10 {
		t.Errorf("RAMBytes = %d, want %d", st.RAMBytes, 24<<10)
	}
}

// TestDropFreesRAMBytes: dropping a tracked name drops RAMBytes by
// its size, and it is no longer a candidate.
func TestDropFreesRAMBytes(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	for _, name := range []string{"a.bin", "b.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if st := s.Stats(); st.RAMBytes != 48<<10 {
		t.Fatalf("RAMBytes = %d, want %d before the Drop", st.RAMBytes, 48<<10)
	}
	if err := s.Drop("a.bin"); err != nil {
		t.Fatalf("Drop(a): %v", err)
	}
	if st := s.Stats(); st.RAMBytes != 24<<10 {
		t.Errorf("RAMBytes = %d, want %d (dropped by a.bin's size)", st.RAMBytes, 24<<10)
	}
	// a.bin is no longer a candidate: a cap that fits neither evicts
	// only b.bin, not the dropped a.bin.
	s.SetCap(16 << 10)
	if _, err := os.Stat(filepath.Join(ram, "b.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("b.bin still in RAM: the only candidate must be evicted (%v)", err)
	}
	st := s.Stats()
	if st.Evictions != 1 {
		t.Errorf("Evictions = %d, want 1 (a.bin was dropped, not evicted)", st.Evictions)
	}
	if st.RAMBytes != 0 {
		t.Errorf("RAMBytes = %d, want 0", st.RAMBytes)
	}
}

// TestWaitingBadNameIgnored: a bad name ("../x.bin") is ignored, like
// Written: no panic, no state change.
func TestWaitingBadNameIgnored(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	before := s.Stats()
	s.Waiting("../x.bin", true)
	s.Waiting("../x.bin", false)
	if after := s.Stats(); before != after {
		t.Errorf("Waiting with a bad name changed state: %+v -> %+v", before, after)
	}
}

// --- Holders and EvictRAM (card m7-3e, M7.3: the ledger's view of the
// store) ---

// mustRead reads a whole file, failing the test on error.
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

// TestHoldersListsTracked: every written name appears in Holders with
// its RAM file's size, one entry per tracked name, sorted by name.
func TestHoldersListsTracked(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	sizes := map[string]int64{
		"a.bin": 1 << 10,
		"b.bin": 2 << 10,
		"c.bin": 4 << 10,
	}
	for name, size := range sizes {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	got := s.Holders()
	wantNames := []string{"a.bin", "b.bin", "c.bin"} // sorted by name
	if len(got) != len(wantNames) {
		t.Fatalf("Holders() = %d entries, want %d (one per tracked name)", len(got), len(wantNames))
	}
	for i, h := range got {
		if h.Name != wantNames[i] {
			t.Errorf("Holders()[%d].Name = %q, want %q (sorted by name)", i, h.Name, wantNames[i])
		}
		if h.Bytes != sizes[h.Name] {
			t.Errorf("Holders()[%d] (%s).Bytes = %d, want %d", i, h.Name, h.Bytes, sizes[h.Name])
		}
	}
}

// TestHoldersWaitingFlag: a name flagged Waiting reports Waiting true;
// the other tracked names report false.
func TestHoldersWaitingFlag(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	for _, name := range []string{"a.bin", "b.bin"} {
		writeTier(t, ram, name, make([]byte, size))
		s.Written(name)
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	s.Waiting("b.bin", true)

	byName := make(map[string]Holder, len(s.Holders()))
	for _, h := range s.Holders() {
		byName[h.Name] = h
	}
	if !byName["b.bin"].Waiting {
		t.Errorf("b.bin.Waiting = false, want true (flagged Waiting)")
	}
	if byName["a.bin"].Waiting {
		t.Errorf("a.bin.Waiting = true, want false (not flagged)")
	}
}

// TestHoldersNoDiskCopy: a name whose disk copy never landed reports
// Fallback false; a name whose copy landed reports true.
func TestHoldersNoDiskCopy(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	if err := os.Chmod(disk, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	writeTier(t, ram, "a.bin", make([]byte, size))
	s.Written("a.bin") // its copy fails: read-only disk
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := os.Chmod(disk, 0o755); err != nil {
		t.Fatalf("chmod back: %v", err)
	}
	writeTier(t, ram, "b.bin", make([]byte, size))
	s.Written("b.bin") // its copy lands
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	byName := make(map[string]Holder, len(s.Holders()))
	for _, h := range s.Holders() {
		byName[h.Name] = h
	}
	if h, ok := byName["a.bin"]; !ok || h.Fallback {
		t.Errorf("a.bin Fallback = %v, want false (its disk copy never landed)", h.Fallback)
	}
	if h, ok := byName["b.bin"]; !ok || !h.Fallback {
		t.Errorf("b.bin Fallback = %v, want true (its disk copy landed)", h.Fallback)
	}
}

// TestEvictRAMKeepsDisk: EvictRAM removes the RAM file, keeps the disk
// copy byte for byte (the same sha256), returns the bytes freed and
// drops them from the store's RAM total.
func TestEvictRAMKeepsDisk(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	data := make([]byte, 32<<10)
	for i := range data {
		data[i] = byte(i)
	}
	writeTier(t, ram, "a.bin", data)
	s.Written("a.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if st := s.Stats(); st.RAMBytes != int64(len(data)) {
		t.Fatalf("RAMBytes = %d, want %d before EvictRAM", st.RAMBytes, len(data))
	}
	sumBefore := sha256.Sum256(mustRead(t, filepath.Join(disk, "a.bin")))

	freed, err := s.EvictRAM("a.bin")
	if err != nil {
		t.Fatalf("EvictRAM(a): %v", err)
	}
	if freed != int64(len(data)) {
		t.Errorf("EvictRAM freed = %d, want %d (the RAM file's size)", freed, len(data))
	}
	if _, err := os.Stat(filepath.Join(ram, "a.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a.bin still in RAM: EvictRAM must remove it (%v)", err)
	}
	sumAfter := sha256.Sum256(mustRead(t, filepath.Join(disk, "a.bin")))
	if sumBefore != sumAfter {
		t.Errorf("the disk copy changed (sha256 %x -> %x): it must stay", sumBefore, sumAfter)
	}
	if st := s.Stats(); st.RAMBytes != 0 {
		t.Errorf("RAMBytes = %d, want 0 (the evicted name is untracked)", st.RAMBytes)
	}
}

// TestEvictRAMRefusesWithoutDiskCopy: a name without a finished disk
// copy is refused (0, nil), like the cap pass of card m7-2c: its RAM
// file stays and its bytes stay tracked.
func TestEvictRAMRefusesWithoutDiskCopy(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	const size = 24 << 10
	writeTier(t, ram, "a.bin", make([]byte, size))
	if err := os.Chmod(disk, 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer os.Chmod(disk, 0o755)
	s.Written("a.bin") // its copy fails: read-only disk
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	freed, err := s.EvictRAM("a.bin")
	if err != nil {
		t.Fatalf("EvictRAM(a) = %v, want nil (a refusal, not an error)", err)
	}
	if freed != 0 {
		t.Errorf("EvictRAM freed = %d, want 0 (refused: no disk copy)", freed)
	}
	if _, err := os.Stat(filepath.Join(ram, "a.bin")); err != nil {
		t.Errorf("a.bin must stay in RAM while it has no disk copy: %v", err)
	}
	if st := s.Stats(); st.RAMBytes != size {
		t.Errorf("RAMBytes = %d, want %d (the refusal changes nothing)", st.RAMBytes, size)
	}
}

// TestEvictRAMBadName: a name with a path separator (or empty, or with
// "..") is a bad name: EvictRAM returns an error, like Ensure and Drop.
func TestEvictRAMBadName(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	for _, name := range []string{"", "a/b.bin", "..", "../escape.bin"} {
		freed, err := s.EvictRAM(name)
		if err == nil {
			t.Errorf("EvictRAM(%q) = %d, nil; want an error (bad name)", name, freed)
		}
		if freed != 0 {
			t.Errorf("EvictRAM(%q) freed = %d, want 0", name, freed)
		}
	}
}

// TestEvictRAMUnknown: a name the store does not track is refused
// quietly: (0, nil).
func TestEvictRAMUnknown(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	freed, err := s.EvictRAM("ghost.bin")
	if err != nil {
		t.Fatalf("EvictRAM(ghost) = %v, want nil (unknown is refused, not an error)", err)
	}
	if freed != 0 {
		t.Errorf("EvictRAM freed = %d, want 0 (nothing tracked)", freed)
	}
}
