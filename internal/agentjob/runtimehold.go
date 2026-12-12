// The runtime hold marker (card ELR-116, M4.5a): loopd leaves a marker
// file while it has unfinished tasks, the way the watchdog leaves the
// game hold. The marker alone holds nothing — RuntimeHold is true only
// while the marker exists AND loopd still holds <storeDir>/loop.lock
// (the kernel drops the flock when loopd dies), so a marker left by a
// crashed loopd cannot outlive it.
package agentjob

import (
	"os"
	"path/filepath"
	"syscall"
)

// RuntimeHoldPath is the marker file: $JARVIS_RUNTIME_HOLD_FILE if set,
// else <storeDir>/runtime.hold. The env var only moves the marker; the
// runtime lock is always <storeDir>/loop.lock.
func RuntimeHoldPath(storeDir string) string {
	if p := os.Getenv("JARVIS_RUNTIME_HOLD_FILE"); p != "" {
		return p
	}
	return filepath.Join(storeDir, "runtime.hold")
}

// RuntimeHold reports whether the runtime hold is active: true only when
// the marker file exists AND <storeDir>/loop.lock is held by loopd. A
// marker left by a crashed loopd — its flock released by the kernel — is
// no hold.
func RuntimeHold(storeDir string) bool {
	if _, err := os.Stat(RuntimeHoldPath(storeDir)); err != nil {
		return false
	}
	return loopLockHeldDir(storeDir)
}

// SetRuntimeHold creates the marker (on=true) atomically — write a temp
// file in the same directory and rename it over the marker — or removes
// it (on=false). Removing a missing marker is not an error, so
// SetRuntimeHold(dir, false) is idempotent.
func SetRuntimeHold(storeDir string, on bool) error {
	if !on {
		err := os.Remove(RuntimeHoldPath(storeDir))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(storeDir, "runtime.hold.tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename has taken the name
	if _, err := tmp.WriteString("held\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, RuntimeHoldPath(storeDir))
}

// loopLockHeldDir probes <dir>/loop.lock with a non-blocking exclusive
// flock: true while loopd holds the runtime lock (the probe of M4.4a). A
// probe that cannot open the file, or that fails for any other reason,
// counts as held — never report no-hold on an error, so an uncertain
// hold never lets a sweep take the GPU from a possibly-live loopd.
func loopLockHeldDir(dir string) bool {
	f, err := os.OpenFile(filepath.Join(dir, "loop.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return true
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
