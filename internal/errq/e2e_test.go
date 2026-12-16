package errq

import (
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// The card eq-5 scenarios chained through the real hook, store and
// settings (no fakes): a failed round → fix job → resume; a fixer that
// cannot fix → source fails with its note; a fixer that never answers →
// source fails at the 5-minute deadline.

func failRound(t *testing.T, s *agentjob.Store, rp *Reporter, id string) {
	t.Helper()
	if err := s.SetStatus(id, agentjob.State{Status: agentjob.Failed, Error: "agent exited with status 1", Summary: "open /tmp/eq5-missing: no such file"}); err != nil {
		t.Fatal(err)
	}
	rp.JobEnded(status(t, s, id), "reading /tmp/eq5-missing\nopen /tmp/eq5-missing: no such file")
}

func e2eReporter(s *agentjob.Store, set settings.Settings) *Reporter {
	return &Reporter{Store: s, Settings: func() settings.Settings { return set }, Submit: Submit}
}

func TestE2EFixResumesSource(t *testing.T) {
	s := setup(t, "src")
	rp := e2eReporter(s, settings.Default())
	failRound(t, s, rp, "src")
	src := status(t, s, "src")
	if src.Status != agentjob.Waiting || !strings.HasPrefix(src.WaitReason, "error-fix:fix-src-") {
		t.Fatalf("source %s %q", src.Status, src.WaitReason)
	}
	fixID := strings.TrimPrefix(src.WaitReason, "error-fix:")
	if fj := status(t, s, fixID); fj.Driver != "local" || fj.MaxMinutes != FixTierMinutes || !fj.HasTag(agentjob.TagErrorFix) {
		t.Fatalf("fix job %+v", fj.Spec)
	}
	s.SetStatus(fixID, agentjob.State{Status: agentjob.Done, Summary: "created the file"})
	rp.JobEnded(status(t, s, fixID), "")
	if got := status(t, s, "src").Status; got != agentjob.Ready {
		t.Fatalf("source %s, want ready", got)
	}
	// The retry fails again: no second fix for the same fingerprint.
	failRound(t, s, rp, "src")
	if got := status(t, s, "src").Status; got != agentjob.Failed {
		t.Fatalf("second failure: source %s, want failed", got)
	}
}

// TestE2EFixerLadder walks the fixer ladder (2026-12-13): local fails →
// haiku (with local's notes) gives up with ESCALATE → sonnet runs out of
// its time budget → opus fails → only then does the source job fail.
func TestE2EFixerLadder(t *testing.T) {
	s := setup(t, "src")
	rp := e2eReporter(s, settings.Default())
	failRound(t, s, rp, "src")
	waitingOn := func() agentjob.Job {
		t.Helper()
		src := status(t, s, "src")
		if src.Status != agentjob.Waiting {
			t.Fatalf("source %s %q, want still waiting", src.Status, src.Summary)
		}
		return status(t, s, strings.TrimPrefix(src.WaitReason, "error-fix:"))
	}
	steps := []struct {
		driver string
		end    agentjob.State
	}{
		{"local", agentjob.State{Status: agentjob.Failed, Error: "agent exited with status 1", Summary: "tried the path; LOCAL-LEAD"}},
		{"haiku", agentjob.State{Status: agentjob.Done, Summary: "no luck.\nESCALATE: ruled out perms; HAIKU-LEAD"}},
		{"sonnet", agentjob.State{Status: agentjob.Failed, Error: agentjob.ErrTimeBudget + ": 60 min"}},
	}
	for i, st := range steps {
		fj := waitingOn()
		if fj.Driver != st.driver || fj.MaxMinutes != FixTierMinutes {
			t.Fatalf("step %d: fix job %s on %q (budget %d), want %s", i, fj.ID, fj.Driver, fj.MaxMinutes, st.driver)
		}
		if i == 1 && !strings.Contains(fj.Instructions, "LOCAL-LEAD") {
			t.Fatal("haiku's fix job lacks local's notes")
		}
		if i == 2 && !strings.Contains(fj.Instructions, "HAIKU-LEAD") {
			t.Fatal("sonnet's fix job lacks haiku's notes")
		}
		s.SetStatus(fj.ID, st.end)
		rp.JobEnded(status(t, s, fj.ID), "")
	}
	fj := waitingOn()
	if fj.Driver != "opus" {
		t.Fatalf("last rung on %q, want opus", fj.Driver)
	}
	s.SetStatus(fj.ID, agentjob.State{Status: agentjob.Failed, Error: "x", Summary: "cannot fix: needs a human"})
	rp.JobEnded(status(t, s, fj.ID), "")
	src := status(t, s, "src")
	if src.Status != agentjob.Failed || !strings.Contains(src.Summary+src.Error, "cannot fix") {
		t.Fatalf("source %s %q %q", src.Status, src.Summary, src.Error)
	}
}

// TestE2EFixerLadderStopsOnBilling: a paid rung refused for money stops
// the ladder — the next paid rung would be refused too.
func TestE2EFixerLadderStopsOnBilling(t *testing.T) {
	s := setup(t, "src")
	set := settings.Default()
	set.ErrorFixer = "haiku"
	rp := e2eReporter(s, set)
	failRound(t, s, rp, "src")
	fixID := strings.TrimPrefix(status(t, s, "src").WaitReason, "error-fix:")
	s.SetStatus(fixID, agentjob.State{Status: agentjob.Failed,
		Error: "API Error: 400 You have reached your specified API usage limits"})
	rp.JobEnded(status(t, s, fixID), "")
	if src := status(t, s, "src"); src.Status != agentjob.Failed {
		t.Fatalf("source %s, want failed (no escalation past a billing refusal)", src.Status)
	}
}

// TestE2EFixerLadderStopsOnBlocked: a fixer that finds the source job is
// not broken but blocked on a precondition outside the repo stops the
// ladder — the next rung meets the same unmerged PR (2026-12-15: the fix
// job filed for pgq-22 could only re-derive "its prerequisites are not
// met").
func TestE2EFixerLadderStopsOnBlocked(t *testing.T) {
	s := setup(t, "src")
	set := settings.Default()
	set.ErrorFixer = "haiku"
	rp := e2eReporter(s, set)
	failRound(t, s, rp, "src")
	fixID := strings.TrimPrefix(status(t, s, "src").WaitReason, "error-fix:")
	s.SetStatus(fixID, agentjob.State{Status: agentjob.Failed, Error: "agent exited with status 1",
		Summary: "the job cannot run yet: its prerequisites are not met — PR #639 is still open"})
	rp.JobEnded(status(t, s, fixID), "")
	if src := status(t, s, "src"); src.Status != agentjob.Failed {
		t.Fatalf("source %s, want failed (no escalation past a blocked fix)", src.Status)
	}
}

func TestE2EDeadlineFailsSource(t *testing.T) {
	s := setup(t, "src")
	set := settings.Default()
	set.ErrorWaitMinutes = 5
	rp := e2eReporter(s, set)
	failRound(t, s, rp, "src")
	if err := Sweep(s, time.Now().Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	src := status(t, s, "src")
	if src.Status != agentjob.Failed || src.Summary != "error fix timed out after 5 min" {
		t.Fatalf("source %s %q", src.Status, src.Summary)
	}
}
