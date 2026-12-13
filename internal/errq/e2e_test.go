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
	if fj := status(t, s, fixID); fj.Driver != "opus" || !fj.HasTag(agentjob.TagErrorFix) {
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

func TestE2EFixerCannotFix(t *testing.T) {
	s := setup(t, "src")
	rp := e2eReporter(s, settings.Default())
	failRound(t, s, rp, "src")
	fixID := strings.TrimPrefix(status(t, s, "src").WaitReason, "error-fix:")
	s.SetStatus(fixID, agentjob.State{Status: agentjob.Failed, Error: "x", Summary: "cannot fix: needs a human"})
	rp.JobEnded(status(t, s, fixID), "")
	src := status(t, s, "src")
	if src.Status != agentjob.Failed || !strings.Contains(src.Summary+src.Error, "cannot fix") {
		t.Fatalf("source %s %q %q", src.Status, src.Summary, src.Error)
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
