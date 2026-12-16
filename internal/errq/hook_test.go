package errq

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
		// 2026-12-14: the brain container was stopped by a swap window
		// while a plan step was on the wire. net/http answers with a bare
		// EOF, which reConn did not match, so the retry never ran.
		{`plan step: POST /v1/chat/completions: Post "http://jarvis-engine:8080/v1/chat/completions": EOF`, true, true},
		{"GET /api/ps: EOF", false, true},
		{"Post \"http://x/v1/chat\": read tcp 10.0.0.2:1: use of closed network connection", false, true},
		{"Post \"http://x/v1/chat\": connection closed by peer", false, true},
		// The same word in another sense must NOT count as a dead engine.
		{"decode chat response: unexpected end of JSON input", true, false},
		{"the prompt file ended with eof and the model said nothing", true, false},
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

// TestRetryTransientOnBareEOF is the 2026-12-14 incident as a test: the
// brain was stopped mid-call, the call came back with a bare EOF, and the
// plan job failed instead of waiting for the engine and resuming.
func TestRetryTransientOnBareEOF(t *testing.T) {
	calls := 0
	err := RetryTransient(context.Background(), true, func() bool { return true }, 0, time.Millisecond, func() error {
		calls++
		if calls == 1 {
			return errors.New(`plan step: POST /v1/chat/completions: Post "http://jarvis-engine:8080/v1/chat/completions": EOF`)
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err=%v calls=%d — a stopped brain must be waited out, not reported", err, calls)
	}
}

// TestTransientWaitBound: the local engine (the brain) gets the swap-window
// bound, a cloud engine the short one, and a caller's override always wins.
func TestTransientWaitBound(t *testing.T) {
	cases := []struct {
		local     bool
		max, poll time.Duration
		wantMax   time.Duration
		wantPoll  time.Duration
	}{
		{true, 0, 0, TransientWaitMaxLocal, TransientWaitPoll},
		{false, 0, 0, TransientWaitMax, TransientWaitPoll},
		{true, time.Minute, time.Second, time.Minute, time.Second},
		{false, time.Minute, 0, time.Minute, TransientWaitPoll},
	}
	for _, c := range cases {
		gotMax, gotPoll := transientWait(c.local, c.max, c.poll)
		if gotMax != c.wantMax || gotPoll != c.wantPoll {
			t.Errorf("transientWait(%v,%v,%v)=(%v,%v) want (%v,%v)",
				c.local, c.max, c.poll, gotMax, gotPoll, c.wantMax, c.wantPoll)
		}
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

// TestJobEndedSkipsBlockedJobs: a round whose job cannot run yet because a
// precondition outside the repo is unmet files no fix job — the fix runs the
// same job against the same unmet precondition and, failing, climbs the
// ladder to a paid driver (2026-12-15: pgq-22 and the fix job it filed).
func TestJobEndedSkipsBlockedJobs(t *testing.T) {
	s := setup(t, "a")
	var calls []Report
	rp := fakeReporter(s, &calls)
	// The real pgq-22 words, then the explicit marker a round can use.
	blocked := "pgq-22 cannot run because its prerequisites are not met:\n" +
		"- pgq-16 was already attempted and correctly skipped\n" +
		"BLOCKED: the predecessor stack (#596, #608, #613, #618) is unmerged."
	for _, msg := range []string{blocked, "the job's precondition is not met", BlockedMarker + " waiting on PR #639"} {
		rp.JobEnded(agentjob.Job{Spec: agentjob.Spec{ID: "a"}, State: agentjob.State{Status: agentjob.Failed, Error: "agent exited with status 1", Summary: msg}}, "")
	}
	if len(calls) != 0 {
		t.Fatalf("blocked failures filed fix jobs: %+v", calls)
	}
	// A real defect in the same words must still be reported.
	rp.JobEnded(agentjob.Job{Spec: agentjob.Spec{ID: "a"}, State: agentjob.State{
		Status: agentjob.Failed, Error: "agent exited with status 1",
		Summary: "the panic is in parseSpec; the prerequisite table it reads is fine",
	}}, "")
	if len(calls) != 1 {
		t.Fatalf("a real defect was not reported: %+v", calls)
	}
	for _, txt := range []string{
		"agent exited with status 1",
		"connection refused",
		"the build failed on a typo in main.go",
		"a prerequisite of this change is a merged PR; this PR adds one",
	} {
		if IsBlocked(txt) {
			t.Fatalf("IsBlocked matched a real failure: %q", txt)
		}
	}
}

// TestRetryTransientRealEOF drives the real net/http path: the server
// hijacks the connection and closes it without answering, which is what a
// stopped engine container does. The client must see a bare EOF, the rule
// must call it transient, and the retry must run.
func TestRetryTransientRealEOF(t *testing.T) {
	var served int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&served, 1) == 1 {
			// First call: the engine goes away — close with no answer.
			if conn, herr := hijack(w); herr == nil {
				conn.Close()
			}
			return
		}
		// Second call: the engine is back.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"PLAN"}}]}`))
	}))
	defer srv.Close()

	c := &http.Client{Timeout: 2 * time.Second}
	calls := 0
	var firstErr error
	err := RetryTransient(context.Background(), true, func() bool { return true }, time.Second, time.Millisecond,
		func() error {
			calls++
			resp, rerr := c.Get(srv.URL + "/v1/chat/completions")
			if rerr != nil {
				if calls == 1 {
					firstErr = rerr
				}
				return rerr
			}
			resp.Body.Close()
			return nil
		})
	if firstErr == nil || !strings.Contains(firstErr.Error(), "EOF") {
		t.Fatalf("first call error = %v — want the real bare EOF", firstErr)
	}
	if !IsTransient(firstErr.Error(), true) {
		t.Fatalf("IsTransient(%q) = false — a dead engine must be retried", firstErr)
	}
	if err != nil || calls != 2 {
		t.Fatalf("err=%v calls=%d — the retry did not run", err, calls)
	}
	if served != 2 {
		t.Fatalf("server saw %d calls", served)
	}
}

// hijack takes the connection off httptest's server so the handler can
// close it without writing a response.
func hijack(w http.ResponseWriter) (net.Conn, error) {
	h, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("server does not support hijack")
	}
	conn, _, err := h.Hijack()
	return conn, err
}
