package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// TestRequeueRoundLockedJobRefused is the regression test for the 2026-12-13
// round-lock self-requeue rule (docs: cmdRequeue's guard, now owned by the
// requeue path): a job whose round is still live is not put back in the
// queue by anyone else. Only the round itself (JARVIS_JOB_ID equal to the
// job's id) may hand it off.
//
// The test drives the real CLI binary end-to-end — not the in-process
// command function — so it keeps proving the rule no matter which layer
// owns requeue (cmdRequeue today, jobops.Requeue after the cli-on-jobops
// migration): what must survive any refactor is the observable behaviour —
// non-zero exit, the refusal on stderr, and an untouched job.
func TestRequeueRoundLockedJobRefused(t *testing.T) {
	dir := t.TempDir()
	store, err := agentjob.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := store.Ingest(agentjob.Spec{ID: "locked1", Title: "L", Instructions: "do l", Driver: "opus"}); err != nil {
		t.Fatalf("ingest locked1: %v", err)
	}
	if _, err := store.Ingest(agentjob.Spec{ID: "other", Title: "O", Instructions: "do o", Driver: "local"}); err != nil {
		t.Fatalf("ingest other: %v", err)
	}

	// Put locked1 into the round-locked state the same way a live round
	// does: ClaimHeld takes the durable flock on <job>/round.lock and the
	// caller keeps the returned lock for as long as the round runs.
	_, rl, err := store.ClaimHeld("locked1", "r1", "opus", 0)
	if err != nil {
		t.Fatalf("claim locked1: %v", err)
	}
	t.Cleanup(rl.Release)
	if !store.RoundLocked("locked1") {
		t.Fatal("precondition: locked1's round lock is not held")
	}

	before, err := store.Get("locked1")
	if err != nil {
		t.Fatalf("get before: %v", err)
	}

	// Build the CLI and run `requeue -driver opus locked1` as a process
	// whose round belongs to a DIFFERENT job.
	bin := filepath.Join(dir, "jarvis-jobs")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "requeue", "-driver", "opus", "locked1")
	cmd.Env = append(os.Environ(),
		"JARVIS_DATA_DIR="+dir,
		"JARVIS_JOB_ID=other",
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	runErr := cmd.Run()

	if runErr == nil {
		t.Fatal("requeue of a round-locked job by another job's round exited 0 — the round-lock guard is gone")
	}
	if _, ok := runErr.(*exec.ExitError); !ok {
		t.Fatalf("requeue failed unexpectedly: %v", runErr)
	}
	// The refusal text the CLI prints today (main.go's requeue guard via
	// die()): asserted on its stable core, not the whole sentence.
	if !strings.Contains(stderr.String(), "in flight in a live round") {
		t.Fatalf("stderr = %q, want the round-lock refusal (stable substring %q)", stderr.String(), "in flight in a live round")
	}

	after, err := store.Get("locked1")
	if err != nil {
		t.Fatalf("get after: %v", err)
	}
	if after.Status != before.Status {
		t.Fatalf("status after refusal = %q, want unchanged %q — a refused requeue must not touch the job", after.Status, before.Status)
	}
}