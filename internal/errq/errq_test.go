package errq

import (
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

func setup(t *testing.T, ids ...string) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := s.Ingest(agentjob.Spec{ID: id, Title: id, Instructions: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func rep(job, errText string) Report {
	return Report{SourceJob: job, Source: "agent-round", Error: errText, LogTail: "log", At: time.Now().UTC()}
}

func status(t *testing.T, s *agentjob.Store, id string) agentjob.Job {
	t.Helper()
	j, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestNewReportMakesFixAndWaits(t *testing.T) {
	s := setup(t, "a")
	fix, att, err := Submit(s, settings.Default(), rep("a", "HTTP 401 on job 123"))
	if err != nil || att || fix != "fix-a-1" {
		t.Fatalf("fix=%q att=%v err=%v", fix, att, err)
	}
	fj := status(t, s, fix)
	if fj.Class != agentjob.ClassFix || fj.Driver != "local" || fj.MaxMinutes != FixTierMinutes || !fj.HasTag(agentjob.TagErrorFix) || fj.Status != agentjob.Ready {
		t.Fatalf("bad fix job: %+v", fj.Spec)
	}
	if !strings.Contains(fj.Instructions, "HTTP 401") || !strings.Contains(fj.Instructions, "root cause") {
		t.Fatal("instructions missing report/template")
	}
	a := status(t, s, "a")
	if a.Status != agentjob.Waiting || a.WaitReason != "error-fix:"+fix {
		t.Fatalf("source: %s %q", a.Status, a.WaitReason)
	}
	d := time.Until(a.WaitDeadline())
	if d < 119*time.Minute || d > 121*time.Minute {
		t.Fatalf("deadline in %v", d)
	}
}

func TestSameFingerprintAttaches(t *testing.T) {
	s := setup(t, "a", "b")
	f1, _, _ := Submit(s, settings.Default(), rep("a", "HTTP 401 on job 123"))
	f2, att, err := Submit(s, settings.Default(), rep("b", "HTTP 401 on job 987"))
	if err != nil || !att || f2 != f1 {
		t.Fatalf("f2=%q att=%v err=%v", f2, att, err)
	}
	if status(t, s, "b").WaitReason != "error-fix:"+f1 {
		t.Fatal("b not waiting on the shared fix")
	}
	if _, err := s.Get("fix-b-1"); err == nil {
		t.Fatal("a second fix job was made")
	}
}

func TestErrorFixJobsNeverReport(t *testing.T) {
	s := setup(t, "a")
	fix, _, _ := Submit(s, settings.Default(), rep("a", "boom"))
	f, att, err := Submit(s, settings.Default(), rep(fix, "fixer died"))
	if err != nil || f != "" || att {
		t.Fatalf("got %q %v %v", f, att, err)
	}
	if status(t, s, fix).Status != agentjob.Ready {
		t.Fatal("fix job was parked")
	}
}

func TestSecondFailureDoesNotLoop(t *testing.T) {
	s := setup(t, "a")
	fix, _, _ := Submit(s, settings.Default(), rep("a", "boom 1"))
	if err := s.SetStatus(fix, agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if err := Resolve(s, fix); err != nil {
		t.Fatal(err)
	}
	f, _, err := Submit(s, settings.Default(), rep("a", "boom 2"))
	if err != nil || f != "" {
		t.Fatalf("looped: %q %v", f, err)
	}
	if status(t, s, "a").Status != agentjob.Ready {
		t.Fatal("source should stay as resolve left it")
	}
}

func TestResolveDoneWakesWaiters(t *testing.T) {
	s := setup(t, "a", "b")
	fix, _, _ := Submit(s, settings.Default(), rep("a", "boom 1"))
	Submit(s, settings.Default(), rep("b", "boom 2"))
	if err := Resolve(s, fix); err == nil {
		t.Fatal("resolving an open fix should fail")
	}
	s.SetStatus(fix, agentjob.State{Status: agentjob.Done})
	if err := Resolve(s, fix); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if j := status(t, s, id); j.Status != agentjob.Ready || j.WaitReason != "" {
			t.Fatalf("%s: %s %q", id, j.Status, j.WaitReason)
		}
	}
	if err := Resolve(s, fix); err != nil { // idempotent
		t.Fatal(err)
	}
}

func TestResolveFailedFailsWaiters(t *testing.T) {
	s := setup(t, "a")
	// Started on the ladder's top rung: a failure has nowhere to go.
	set := settings.Default()
	set.ErrorFixer = "claude-opus-5-5"
	fix, _, _ := Submit(s, set, rep("a", "boom"))
	s.SetStatus(fix, agentjob.State{Status: agentjob.Failed, Summary: "no root cause found"})
	if err := Resolve(s, fix); err != nil {
		t.Fatal(err)
	}
	a := status(t, s, "a")
	want := "error fix " + fix + " failed: no root cause found"
	if a.Status != agentjob.Failed || a.Summary != want {
		t.Fatalf("%s %q", a.Status, a.Summary)
	}
}

func TestSweepPastDeadline(t *testing.T) {
	s := setup(t, "a", "b")
	set := settings.Default()
	set.ErrorWaitMinutes = 30
	Submit(s, set, rep("a", "boom"))
	if err := Sweep(s, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if status(t, s, "a").Status != agentjob.Waiting {
		t.Fatal("swept before deadline")
	}
	if err := Sweep(s, time.Now().Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	a := status(t, s, "a")
	if a.Status != agentjob.Failed || a.Summary != "error fix timed out after 30 min" {
		t.Fatalf("%s %q", a.Status, a.Summary)
	}
}

func TestDisabledIsNoop(t *testing.T) {
	s := setup(t, "a")
	set := settings.Default()
	set.ErrorQueueEnabled = false
	f, _, err := Submit(s, set, rep("a", "boom"))
	if err != nil || f != "" || status(t, s, "a").Status != agentjob.Ready {
		t.Fatal("disabled queue acted")
	}
}

func TestRedaction(t *testing.T) {
	s := setup(t, "a")
	r := rep("a", "401 Authorization: Bearer abc123secret")
	r.LogTail = "curl -H 'Authorization: Bearer x' ANTHROPIC_API_KEY=sk-ant-abcdefghij1234 ok"
	fix, _, err := Submit(s, settings.Default(), r)
	if err != nil {
		t.Fatal(err)
	}
	ins := status(t, s, fix).Instructions
	for _, bad := range []string{"abc123secret", "Bearer x", "sk-ant-abcdefghij1234"} {
		if strings.Contains(ins, bad) {
			t.Fatalf("leaked %q in:\n%s", bad, ins)
		}
	}
	if !strings.Contains(ins, "[REDACTED]") {
		t.Fatal("no redaction marker")
	}
}

// A broker or database dial error carries the DSN back verbatim, password
// included: Redact takes the password and leaves the user and host, which
// is what makes the redacted line still point at the dead endpoint.
func TestRedactURLUserinfo(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"dial tcp 127.0.0.1:5672: amqp://jarvis:sup3rs3cret@rabbit: connection refused",
			"dial tcp 127.0.0.1:5672: amqp://jarvis:[REDACTED]@rabbit: connection refused",
		},
		{
			"postgresql://agent:hunter2@db:5432/jobs?sslmode=disable",
			"postgresql://agent:[REDACTED]@db:5432/jobs?sslmode=disable",
		},
		// No password in the userinfo: nothing to redact, nothing lost.
		{"amqp://jarvis@rabbit:5672 refused", "amqp://jarvis@rabbit:5672 refused"},
		// A bare "user: pass" is not a URL and must be left alone.
		{"queue jarvis not found", "queue jarvis not found"},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Fatalf("Redact(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
	// The userinfo rule composes with the others: a line holding both a
	// DSN and an API key loses both, and keeps what identifies the call.
	got := Redact("amqp://jarvis:sup3rs3cret@rabbit: POST /v1 chat key sk-ant-abcdefghij1234")
	for _, bad := range []string{"sup3rs3cret", "sk-ant-abcdefghij1234"} {
		if strings.Contains(got, bad) {
			t.Fatalf("leaked %q: %q", bad, got)
		}
	}
	for _, keep := range []string{"amqp://jarvis:[REDACTED]@rabbit", "POST /v1"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost %q: %q", keep, got)
		}
	}
}

func TestFingerprintStripsVariables(t *testing.T) {
	a := Fingerprint(Report{Source: "worker", Error: "job chat-1797125595-8f44 failed at 2026-12-12T18:24:41Z: HTTP 401 (try 3)"})
	b := Fingerprint(Report{Source: "worker", Error: "job chat-1797999999-1abc failed at 2026-12-13T01:00:00Z: HTTP 401 (try 9)"})
	c := Fingerprint(Report{Source: "worker", Error: "job x failed: connection refused"})
	d := Fingerprint(Report{Source: "plane-sync", Error: "job chat-1-2 failed at 2026-12-12T18:24:41Z: HTTP 401 (try 3)"})
	if a != b || a == c || a == d {
		t.Fatalf("a=%s b=%s c=%s d=%s", a, b, c, d)
	}
}
