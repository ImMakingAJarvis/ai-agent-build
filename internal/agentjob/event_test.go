package agentjob

import (
	"os"
	"strings"
	"testing"
)

// TestDeriveKind is the table for the status-change → event mapping: the
// kinds the write seam fills in for a mutator that only moves the job, and
// the two ways to get nothing (no status change, a status with no event).
func TestDeriveKind(t *testing.T) {
	tests := []struct {
		name string
		from string
		to   string
		want string
	}{
		{"ready is a requeue", Failed, Ready, EventRequeued},
		{"done is finished", Running, Done, EventFinished},
		{"failed", Running, Failed, EventFailed},
		{"skipped", Running, Skipped, EventSkipped},
		{"running is started", Ready, Running, EventStarted},
		{"waiting", Running, Waiting, EventWaiting},
		{"parked is stopped", Running, Parked, EventStopped},
		{"paused", Running, Paused, EventPaused},
		{"recovered from claimed", Claimed, Ready, EventRequeued},
		{"no status change", Ready, Ready, ""},
		{"still running", Running, Running, ""},
		{"claimed has no derived kind", Ready, Claimed, ""},
		{"unknown status", Ready, "whatever", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveKind(tc.from, tc.to); got != tc.want {
				t.Errorf("DeriveKind(%q, %q) = %q, want %q", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

// TestEveryStatusHasADerivedKind keeps the table honest: a status that can
// become the job's state either derives an event or is listed here as one
// the mutator names itself.
func TestEveryStatusHasADerivedKind(t *testing.T) {
	named := map[string]bool{Claimed: true} // Claim names its own event
	for _, status := range []string{Ready, Claimed, Running, Paused, Done, Failed, Skipped, Parked, Waiting} {
		if kind := DeriveKind("", status); kind == "" && !named[status] {
			t.Errorf("status %q derives no event kind", status)
		}
	}
}

// TestActor: JARVIS_WORKER_ID wins; otherwise the actor is
// "<binary>:<user>@<host>", never empty and never bare.
func TestActor(t *testing.T) {
	t.Setenv("JARVIS_WORKER_ID", "cloud-3")
	if got := Actor(); got != "cloud-3" {
		t.Errorf("Actor() = %q, want the worker id", got)
	}
	t.Setenv("JARVIS_WORKER_ID", "")
	got := Actor()
	if got == "" || !strings.Contains(got, "@") || !strings.Contains(got, ":") {
		t.Errorf("Actor() = %q, want <binary>:<user>@<host>", got)
	}
	host, _ := os.Hostname()
	if host != "" && !strings.HasSuffix(got, "@"+host) {
		t.Errorf("Actor() = %q, want it to end in @%s", got, host)
	}
}

// TestSpecEvent covers the spec_changed detail every spec setter carries.
func TestSpecEvent(t *testing.T) {
	ev := specEvent("driver", "local", "igpu")
	if ev.Kind != EventSpecChanged {
		t.Fatalf("kind = %q", ev.Kind)
	}
	if ev.Detail["field"] != "driver" || ev.Detail["from"] != "local" || ev.Detail["to"] != "igpu" {
		t.Errorf("detail = %v", ev.Detail)
	}
}
