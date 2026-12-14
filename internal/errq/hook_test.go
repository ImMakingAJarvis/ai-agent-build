package errq

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// fakeReporter counts Submit calls instead of touching a real queue.
func fakeReporter(s *agentjob.Store, calls *[]Report) *Reporter {
	return &Reporter{Store: s, Settings: settings.Default,
		Submit: func(_ *agentjob.Store, _ settings.Settings, r Report) (string, bool, error) {
			*calls = append(*calls, r)
			return "fix-x-1", false, nil
		}}
}

func TestIsTransient(t *testing.T) {
	cases := []struct {
		err   string
		local bool
		want  bool
	}{
		{"/api/generate returned 401: bad key", true, true},
		{"/api/generate returned 401: bad key", false, false},
		{"/api/generate returned 503: loading", false, true},
		{"dial tcp 1.2.3.4:11434: connection refused", false, true},
		{"/api/generate returned 400: bad request", true, false},
		{"model produced empty output", true, false},
	}
	for _, c := range cases {
		if got := IsTransient(c.err, c.local); got != c.want {
			t.Errorf("IsTransient(%q,%v)=%v want %v", c.err, c.local, got, c.want)
		}
	}
}

func TestRetryTransientSucceedsOnce(t *testing.T) {
	calls := 0
	err := RetryTransient(context.Background(), true, func() bool { return true }, time.Second, time.Millisecond, func() error {
		calls++
		if calls == 1 {
			return errors.New("/api/generate returned 503: loading")
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestRetryTransientSecondFailureReturned(t *testing.T) {
	calls := 0
	err := RetryTransient(context.Background(), true, func() bool { return true }, time.Second, time.Millisecond, func() error {
		calls++
		return errors.New("returned 502")
	})
	if err == nil || calls != 2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestRetryNonTransientNoRetry(t *testing.T) {
	calls := 0
	err := RetryTransient(context.Background(), true, func() bool { return true }, time.Second, time.Millisecond, func() error {
		calls++
		return errors.New("bad prompt")
	})
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestWaitHealthyTimesOut(t *testing.T) {
	if WaitHealthy(context.Background(), func() bool { return false }, 20*time.Millisecond, 5*time.Millisecond) {
		t.Fatal("healthy without 200")
	}
}

func TestJobEndedReportsFailedOnce(t *testing.T) {
	s := setup(t, "a")
	var calls []Report
	rp := fakeReporter(s, &calls)
	rp.JobEnded(agentjob.Job{Spec: agentjob.Spec{ID: "a"}, State: agentjob.State{Status: agentjob.Failed, Error: "agent exited with status 1", Summary: "boom"}}, "tail")
	if len(calls) != 1 || calls[0].Source != "agent-round" || calls[0].SourceJob != "a" || calls[0].LogTail != "tail" {
		t.Fatalf("calls: %+v", calls)
	}
	rp.JobEnded(agentjob.Job{Spec: agentjob.Spec{ID: "b"}, State: agentjob.State{Status: agentjob.Done}}, "")
	if len(calls) != 1 {
		t.Fatal("done job reported")
	}
}

func TestJobEndedErrorFixResolves(t *testing.T) {
	s := setup(t, "a")
	fix, _, err := Submit(s, settings.Default(), rep("a", "HTTP 401 on job 1"))
	if err != nil {
		t.Fatal(err)
	}
	s.SetStatus(fix, agentjob.State{Status: agentjob.Done, Summary: "fixed"})
	var calls []Report
	rp := fakeReporter(s, &calls)
	rp.JobEnded(status(t, s, fix), "")
	if len(calls) != 0 {
		t.Fatal("a fix job reported")
	}
	if got := status(t, s, "a").Status; got != agentjob.Ready {
		t.Fatalf("source %s, want ready", got)
	}
}

func TestAnchorSettlesDoneNotReady(t *testing.T) {
	s := setup(t, "card")
	r := rep("card", "card blocked: x")
	r.Anchor = true
	fix, _, err := Submit(s, settings.Default(), r)
	if err != nil {
		t.Fatal(err)
	}
	s.SetStatus(fix, agentjob.State{Status: agentjob.Done, Summary: "fixed"})
	if err := Resolve(s, fix); err != nil {
		t.Fatal(err)
	}
	if got := status(t, s, "card").Status; got != agentjob.Done {
		t.Fatalf("anchor %s, want done", got)
	}
}

func TestReportNewIngestsMissingSource(t *testing.T) {
	s := setup(t)
	var calls []Report
	rp := fakeReporter(s, &calls)
	if id := rp.ReportNew(Report{SourceJob: "deploy-1", Source: "deploy-apply", Anchor: true, Error: "e"}, "T", "I"); id == "" {
		t.Fatal("no report")
	}
	if got := status(t, s, "deploy-1").Status; got != agentjob.Failed {
		t.Fatalf("entry %s, want failed", got)
	}
	if len(calls) != 1 {
		t.Fatalf("calls %d", len(calls))
	}
}

// TestJobEndedSkipsBillingFailures: a round refused for money files no fix
// job — the fix would run on a paid driver and fail the same way
// (2026-12-13: five opus plan jobs and five opus fix jobs on the cap).
func TestJobEndedSkipsBillingFailures(t *testing.T) {
	s := setup(t, "a")
	var calls []Report
	rp := fakeReporter(s, &calls)
	for _, msg := range []string{
		"exit status 1: API Error: 400 You have reached your specified API usage limits. You will regain access on 2027-01-01",
		"Credit balance is too low to access the Anthropic API",
	} {
		rp.JobEnded(agentjob.Job{Spec: agentjob.Spec{ID: "a"}, State: agentjob.State{Status: agentjob.Failed, Error: msg}}, "")
	}
	if len(calls) != 0 {
		t.Fatalf("billing failures filed fix jobs: %+v", calls)
	}
	if IsBilling("connection refused") || IsBilling("agent exited with status 1") {
		t.Fatal("IsBilling matched a non-billing error")
	}
}
