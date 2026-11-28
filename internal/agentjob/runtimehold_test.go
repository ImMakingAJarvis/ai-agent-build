package agentjob

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// holdLoopLockDir takes the runtime lock the way loopd does for its whole
// life and returns a release function.
func holdLoopLockDir(t *testing.T, dir string) func() {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "loop.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("open loop.lock: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		t.Fatalf("flock loop.lock: %v", err)
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}
}

func TestHoldRequiresMarkerAndLock(t *testing.T) {
	dir := t.TempDir()
	if err := SetRuntimeHold(dir, true); err != nil {
		t.Fatalf("set hold: %v", err)
	}
	release := holdLoopLockDir(t, dir)
	defer release()
	if !RuntimeHold(dir) {
		t.Fatal("marker + held lock must be a hold")
	}
}

func TestStaleMarkerWithoutLockIsNoHold(t *testing.T) {
	dir := t.TempDir()
	if err := SetRuntimeHold(dir, true); err != nil {
		t.Fatalf("set hold: %v", err)
	}
	// Nobody holds the runtime lock (loopd is gone): the marker alone is
	// no hold.
	if RuntimeHold(dir) {
		t.Fatal("a stale marker without the lock must not hold")
	}
}

func TestNoMarkerIsNoHold(t *testing.T) {
	dir := t.TempDir()
	release := holdLoopLockDir(t, dir)
	defer release()
	// The lock is held but there is no marker: nothing to hold.
	if RuntimeHold(dir) {
		t.Fatal("a held lock without the marker must not hold")
	}
}

func TestSetRuntimeHoldAtomicAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	p := RuntimeHoldPath(dir)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("expected no marker initially, got %v", err)
	}
	if err := SetRuntimeHold(dir, true); err != nil {
		t.Fatalf("set on: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("marker missing after set on: %v", err)
	}
	// Atomic: the temp file is gone, only the marker remains.
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, e := range ents {
		if e.Name() != filepath.Base(p) {
			t.Fatalf("leftover %q after set on", e.Name())
		}
	}
	// Idempotent on: a second set leaves the marker in place.
	if err := SetRuntimeHold(dir, true); err != nil {
		t.Fatalf("set on again: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("marker missing after second set on: %v", err)
	}
	// Off removes the marker.
	if err := SetRuntimeHold(dir, false); err != nil {
		t.Fatalf("set off: %v", err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("expected no marker after set off, got %v", err)
	}
	// Idempotent off: removing a missing marker is not an error.
	if err := SetRuntimeHold(dir, false); err != nil {
		t.Fatalf("set off again (idempotent): %v", err)
	}
}

func TestEnvOverridesPath(t *testing.T) {
	dir := t.TempDir()
	custom := filepath.Join(dir, "custom.hold")
	t.Setenv("JARVIS_RUNTIME_HOLD_FILE", custom)
	if got := RuntimeHoldPath(dir); got != custom {
		t.Fatalf("RuntimeHoldPath = %q, want %q", got, custom)
	}
	if err := SetRuntimeHold(dir, true); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := os.Stat(custom); err != nil {
		t.Fatalf("marker not at the env path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "runtime.hold")); !os.IsNotExist(err) {
		t.Fatal("the default-path marker must not exist while the env var is set")
	}
}
