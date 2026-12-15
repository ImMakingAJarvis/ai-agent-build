package errq

import (
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

func captureNotices(t *testing.T) *[]string {
	t.Helper()
	var got []string
	old := Notify
	Notify = func(m string) { got = append(got, m) }
	t.Cleanup(func() { Notify = old })
	return &got
}

func TestNoticeOnReportAndResolution(t *testing.T) {
	got := captureNotices(t)
	s := setup(t, "a", "b", "c", "d")
	fix, _, _ := Submit(s, settings.Default(), rep("a", "HTTP 401 on job 1\nmore"))
	want := "error in a: HTTP 401 on job 1 — Local is on it (" + fix + "), a waits up to 2 h"
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("report notice %q, want %q", *got, want)
	}
	Submit(s, settings.Default(), rep("b", "HTTP 401 on job 2\nmore"))
	if len(*got) != 2 || !strings.Contains((*got)[1], "already being fixed") {
		t.Fatalf("attach notice %q", *got)
	}
	s.SetStatus(fix, agentjob.State{Status: agentjob.Done})
	if err := Resolve(s, fix); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 4 || !strings.Contains((*got)[2], "a resumed") {
		t.Fatalf("resume notices %q", *got)
	}
	Resolve(s, fix) // idempotent: no repeat notice
	if len(*got) != 4 {
		t.Fatalf("repeat notice %q", *got)
	}

	// A failure on the bottom rung escalates (and says so)...
	f2, _, _ := Submit(s, settings.Default(), rep("c", "disk exploded"))
	s.SetStatus(f2, agentjob.State{Status: agentjob.Failed, Summary: "cannot fix"})
	Resolve(s, f2)
	if last := (*got)[len(*got)-1]; !strings.Contains(last, "haiku takes over") || !strings.Contains(last, "c still waits") {
		t.Fatalf("escalation notice %q", last)
	}
	// ...a failure on the top rung fails the waiter.
	set := settings.Default()
	set.ErrorFixer = "opus"
	f3, _, _ := Submit(s, set, rep("d", "disk exploded twice"))
	s.SetStatus(f3, agentjob.State{Status: agentjob.Failed, Summary: "cannot fix"})
	Resolve(s, f3)
	if last := (*got)[len(*got)-1]; !strings.Contains(last, "failed: cannot fix") || !strings.Contains(last, "d failed") {
		t.Fatalf("failed notice %q", last)
	}
}

func TestNoticeOnTimeoutAndList(t *testing.T) {
	got := captureNotices(t)
	s := setup(t, "a", "b")
	set := settings.Default()
	set.ErrorWaitMinutes = 30
	fixA, _, _ := Submit(s, set, rep("a", "boom"))
	Submit(s, set, rep("b", "other thing"))
	open, done, err := List(s, 50)
	if err != nil || len(open) != 2 || len(done) != 0 {
		t.Fatalf("open=%d done=%d err=%v", len(open), len(done), err)
	}
	if open[0].Count != 1 || len(open[0].Waiters) != 1 || open[0].Deadline.IsZero() {
		t.Fatalf("entry %+v", open[0])
	}
	Sweep(s, time.Now().Add(31*time.Minute))
	if last := (*got)[len(*got)-1]; !strings.Contains(last, "timed out") {
		t.Fatalf("timeout notice %q", last)
	}
	s.SetStatus(fixA, agentjob.State{Status: agentjob.Done})
	open, done, _ = List(s, 50)
	if len(open) != 1 || open[0].FixID == fixA || len(done) != 1 || done[0].FixID != fixA {
		t.Fatalf("open=%+v done=%+v", open, done)
	}
	if o := done[0].Outcomes; len(o) != 1 || o[0].Result != OutcomeTimedOut {
		t.Fatalf("outcomes %+v", o)
	}
}
