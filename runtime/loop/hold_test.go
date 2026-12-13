package loop

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// putJob creates one DriverLoop job in the given status.
func putJob(t *testing.T, s *agentjob.Store, id string, status string) {
	t.Helper()
	if _, err := s.Ingest(agentjob.Spec{ID: id, Title: id, Instructions: id}); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	if err := s.SetStatus(id, agentjob.State{Status: status, RanWith: agentjob.DriverLoop}); err != nil {
		t.Fatalf("set status %s: %v", id, err)
	}
}

// loopLockHeldTest takes <dir>/loop.lock like loopd does, for the
// duration of the test.
func loopLockHeldTest(t *testing.T, dir string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "loop.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("open loop.lock: %v", err)
	}
	t.Cleanup(func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	})
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatalf("flock loop.lock: %v", err)
	}
}

func TestSyncHoldOnWhileLoopJobRunnable(t *testing.T) {
	for _, status := range []string{agentjob.Ready, agentjob.Claimed, agentjob.Running} {
		t.Run(status, func(t *testing.T) {
			s, err := agentjob.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			putJob(t, s, "r", status)
			l := New(Deps{Store: s})
			if err := l.syncHold(); err != nil {
				t.Fatalf("syncHold: %v", err)
			}
			dir := s.Dir()
			if _, err := os.Stat(agentjob.RuntimeHoldPath(dir)); err != nil {
				t.Fatalf("marker missing while a loop job is %s: %v", status, err)
			}
			// And with loopd's lock held, the marker is a live hold.
			loopLockHeldTest(t, dir)
			if !agentjob.RuntimeHold(dir) {
				t.Fatalf("marker + lock must be a hold while a loop job is %s", status)
			}
		})
	}
}

// A loop job parked in waiting (on a child, an operation or an approval)
// must not hold slot 0: on 2026-12-12 two benchmark jobs waiting on an
// approval nobody gave kept the marker on and jarvis-jobs next skipped
// every local job for hours.
func TestSyncHoldIgnoresWaitingJob(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putJob(t, s, "w", agentjob.Waiting)
	l := New(Deps{Store: s})
	if err := l.syncHold(); err != nil {
		t.Fatalf("syncHold: %v", err)
	}
	dir := s.Dir()
	loopLockHeldTest(t, dir)
	if agentjob.RuntimeHold(dir) {
		t.Fatal("a waiting loop job must not hold")
	}
}

func TestSyncHoldOffWhenAllFinished(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putJob(t, s, "a", agentjob.Done)
	putJob(t, s, "b", agentjob.Failed)
	l := New(Deps{Store: s})
	if err := l.syncHold(); err != nil {
		t.Fatalf("syncHold: %v", err)
	}
	if _, err := os.Stat(agentjob.RuntimeHoldPath(s.Dir())); !os.IsNotExist(err) {
		t.Fatalf("marker must be off when all loop jobs are finished: %v", err)
	}
}

func TestSyncHoldIgnoresPausedJob(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putJob(t, s, "p", agentjob.Paused)
	l := New(Deps{Store: s})
	if err := l.syncHold(); err != nil {
		t.Fatalf("syncHold: %v", err)
	}
	if _, err := os.Stat(agentjob.RuntimeHoldPath(s.Dir())); !os.IsNotExist(err) {
		t.Fatalf("a paused loop job must not hold: %v", err)
	}
}

func TestSyncHoldClearsMarkerWhenWorkFinishes(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putJob(t, s, "w", agentjob.Running)
	l := New(Deps{Store: s})
	if err := l.syncHold(); err != nil {
		t.Fatalf("syncHold: %v", err)
	}
	// The job finishes, and the next pass clears the marker.
	if err := s.SetStatus("w", agentjob.State{Status: agentjob.Done, RanWith: agentjob.DriverLoop}); err != nil {
		t.Fatalf("set done: %v", err)
	}
	if err := l.syncHold(); err != nil {
		t.Fatalf("syncHold: %v", err)
	}
	if _, err := os.Stat(agentjob.RuntimeHoldPath(s.Dir())); !os.IsNotExist(err) {
		t.Fatalf("marker must be off once the running job finishes: %v", err)
	}
}
