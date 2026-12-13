// Card ELR-118 (M4.5c): LocalRunning is the slot-0 gate the loop
// scheduler checks before it claims or ticks anything.
package agentjob

import (
	"os"
	"testing"
)

func TestLocalRunningTrueForLiveLocalJob(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "l1", Title: "l1", Instructions: "work"})
	// Claim the way agent-run does: claimed, RanWith local, this process.
	if _, err := s.Claim("l1", "r1", "local", 0); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if !s.LocalRunning() {
		t.Fatal("a claimed local job with a live PID must count as running")
	}
	// And with the running status.
	if err := s.SetStatus("l1", State{Status: Running, RanWith: "local", PID: os.Getpid()}); err != nil {
		t.Fatalf("set running: %v", err)
	}
	if !s.LocalRunning() {
		t.Fatal("a running local job with a live PID must count")
	}
}

func TestLocalRunningFalseForDeadPID(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "d1", Title: "d1", Instructions: "work"})
	if err := s.SetStatus("d1", State{Status: Claimed, RanWith: "local", PID: pidNobody}); err != nil {
		t.Fatalf("set claimed: %v", err)
	}
	if s.LocalRunning() {
		t.Fatal("a claimed local job with a dead PID must not count")
	}
	if err := s.SetStatus("d1", State{Status: Running, RanWith: "local", PID: pidNobody}); err != nil {
		t.Fatalf("set running: %v", err)
	}
	if s.LocalRunning() {
		t.Fatal("a running local job with a dead PID must not count")
	}
}

func TestLocalRunningIgnoresLoopAndSonnetJobs(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"s1", "p1", "x1", "r1"} {
		ingest(t, s, Spec{ID: id, Title: id, Instructions: "work"})
	}
	if err := s.SetStatus("s1", State{Status: Running, RanWith: "sonnet", PID: os.Getpid()}); err != nil {
		t.Fatalf("set sonnet: %v", err)
	}
	if err := s.SetStatus("p1", State{Status: Running, RanWith: DriverLoop, PID: 0}); err != nil {
		t.Fatalf("set loop: %v", err)
	}
	if err := s.SetStatus("x1", State{Status: Claimed, RanWith: "local", PID: pidNobody}); err != nil {
		t.Fatalf("set dead local: %v", err)
	}
	// r1 stays ready: a local job that has not been claimed is not running.
	if s.LocalRunning() {
		t.Fatal("sonnet/loop jobs, a dead-PID local job and a ready local job must not count")
	}
}
