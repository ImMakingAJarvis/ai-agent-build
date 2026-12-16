package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// TestFinishRefusedWhileARoundIsLive is the 2026-12-15 t61 failure: the
// round ran `jarvis-jobs finish <id> 1` on itself, the job went failed,
// the error queue spawned a fix job for it, and the worktree was released
// while the round was still in it — the round's next commands ran in a
// deleted directory. A live round holds the job's round lock, so finish
// refuses instead of settling the job out from under it.
func TestFinishRefusedWhileARoundIsLive(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedWithDriver(t, s, "livejob", "local", 10)

	_, rl, err := s.ClaimHeld("livejob", "r1", "local", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rl.Release()

	if !s.RoundLocked("livejob") {
		t.Fatal("ClaimHeld did not take the round lock")
	}
	err = cmdFinish(s, []string{"livejob", "1"})
	if err == nil {
		t.Fatal("finish succeeded on a job with a live round")
	}
	if !strings.Contains(err.Error(), "a round is live") {
		t.Fatalf("unexpected refusal: %v", err)
	}
	// The refusal leaves the job where the round put it: claimed, not failed.
	j, err := s.Get("livejob")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status == agentjob.Failed || j.Status == agentjob.Done {
		t.Fatalf("refused finish still settled the job as %q", j.Status)
	}
}

// TestFinishSettlesARoundThatIsNotLive is the other half: the resume path
// after a reboot has no runner holding the lock, so finish still settles
// the job it is given.
func TestFinishSettlesARoundThatIsNotLive(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedWithDriver(t, s, "orphan", "local", 10)

	_, rl, err := s.ClaimHeld("orphan", "r1", "local", 0)
	if err != nil {
		t.Fatal(err)
	}
	rl.Release() // the round that claimed it is gone

	if s.RoundLocked("orphan") {
		t.Fatal("round lock still held after Release")
	}
	if err := cmdFinish(s, []string{"orphan", "0"}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("orphan")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Fatalf("finish left the job %q, want done", j.Status)
	}
}