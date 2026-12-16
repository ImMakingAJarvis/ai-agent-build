// claim_gate_test.go — the three claim triggers of card
// loopd-doorbell-claim: claimGateState.allow() fires on a finished task
// and on the poll timeout, consumes each trigger once, and waits
// otherwise. The doorbell trigger itself (ClaimGate.Wanted) is covered
// in runtime/loop; here the gate is the listener-less nil-conn gate.
package main

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/loop"
)

func TestClaimGateStateWaitsWithoutTriggers(t *testing.T) {
	g := loop.NewClaimGate(context.Background(), "loop", "node1", nil)
	defer g.Close()
	s := &claimGateState{gate: g, poll: time.Minute, last: time.Now()}
	if s.allow() {
		t.Fatal("allow() = true with no trigger, want false (keep waiting)")
	}
}

func TestClaimGateStateFinishedTaskFires(t *testing.T) {
	g := loop.NewClaimGate(context.Background(), "loop", "node1", nil)
	defer g.Close()
	s := &claimGateState{gate: g, poll: time.Minute, last: time.Now()}
	s.taskDone()
	if !s.allow() {
		t.Fatal("allow() = false after taskDone, want the finished-task trigger")
	}
	if s.allow() {
		t.Fatal("allow() = true twice, want the trigger consumed by the first call")
	}
}

func TestClaimGateStatePollTimeoutFires(t *testing.T) {
	g := loop.NewClaimGate(context.Background(), "loop", "node1", nil)
	defer g.Close()
	s := &claimGateState{gate: g, poll: 30 * time.Second, last: time.Now().Add(-time.Minute)}
	if !s.allow() {
		t.Fatal("allow() = false past the poll timeout, want the fallback trigger")
	}
	if s.allow() {
		t.Fatal("allow() = true twice in a row, want the poll clock restarted")
	}
}

func TestClaimGateStateZeroPollClaimsEveryStep(t *testing.T) {
	g := loop.NewClaimGate(context.Background(), "loop", "node1", nil)
	defer g.Close()
	// poll 0 is the escape hatch: every claim decision fires (the
	// pre-gate behaviour).
	s := &claimGateState{gate: g, poll: 0, last: time.Now()}
	for i := 0; i < 3; i++ {
		if !s.allow() {
			t.Fatalf("allow() = false at i=%d with poll 0, want every step to claim", i)
		}
	}
}