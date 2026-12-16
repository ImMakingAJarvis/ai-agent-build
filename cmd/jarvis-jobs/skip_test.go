package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// A skipped job must carry the reason the round gave, and the rest of the
// state (driver, timings) must survive — SetStatus replaces the whole file.
func TestSkipRecordsReason(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(agentjob.Spec{ID: "job-dup", Title: "duplicate", Instructions: "x", Class: agentjob.ClassBuild}); err != nil {
		t.Fatal(err)
	}
	if err := cmdSkip(s, []string{"job-dup", "duplicate", "of", "PR", "#623"}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("job-dup")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Skipped {
		t.Fatalf("status = %q, want skipped", j.Status)
	}
	if j.Summary != "duplicate of PR #623" {
		t.Fatalf("summary = %q", j.Summary)
	}
	if j.FinishedAt == "" {
		t.Fatal("skipped job has no finished_at")
	}
}

// A job parked on an error fix (or dep-blocked) that is skipped must not
// keep the wait or the block: the queue site would otherwise show a skipped
// job that is still waiting for something.
func TestSkipClearsWaitAndDepBlock(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(agentjob.Spec{ID: "job-w", Title: "waiting", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	st := agentjob.State{
		Status:       agentjob.Waiting,
		WaitReason:   agentjob.WaitErrorFixPrefix + "fix-job-1",
		WaitNote:     "in flight",
		DepBlock:     "job-dep:failed",
		WaitingSince: "2026-12-15T14:57:43Z",
	}
	if err := s.SetStatus("job-w", st); err != nil {
		t.Fatal(err)
	}
	if err := cmdSkip(s, []string{"job-w", "superseded"}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("job-w")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Skipped || j.WaitReason != "" || j.DepBlock != "" || j.WaitNote != "" {
		t.Fatalf("after skip: %+v", j.State)
	}
}

// skip without a reason still works (the old one-argument form).
func TestSkipWithoutReason(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(agentjob.Spec{ID: "job-q", Title: "q", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdSkip(s, []string{"job-q"}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("job-q")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Skipped || j.Summary != "" {
		t.Fatalf("got %q %q", j.Status, j.Summary)
	}
	if err := cmdSkip(s, nil); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("no args: err = %v", err)
	}
}