// claim_gate_test.go — the claim gate (card pgq-19): how often
// ClaimNext may run. Before this card the scheduler took a claim attempt
// on every idle wake (the 200ms poll floor — up to 300 store polls a
// minute against a queue that is usually empty). With loop_claim_poll set
// the gate lets an attempt through on a doorbell (WantClaim), once per
// poll interval, or on the first attempt after a start; every attempt
// that runs is counted in loopd_claim_attempts_total.
package loop

import (
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// TestClaimGateAtMostTwoPerMinute: the acceptance rate — with a 30s poll
// and no doorbell, a scheduler calling allow() every 200ms (the idle
// poll floor) gets at most 2 attempts a minute: the free first attempt at
// t0 and the one 30s later. The third would fall at t0+60s, the next
// minute.
func TestClaimGateAtMostTwoPerMinute(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	now := t0
	g := claimGate{poll: 30 * time.Second, now: func() time.Time { return now }}
	attempts := 0
	for i := 0; i < 300; i++ { // 60s at the 200ms poll floor
		if g.allow() {
			attempts++
		}
		now = now.Add(200 * time.Millisecond)
	}
	if attempts != 2 {
		t.Fatalf("attempts in 60s = %d, want 2 (first free, then one per poll)", attempts)
	}
}

// TestClaimGateDoorbellWakesClaim: a doorbell rung right after an attempt
// lets the next one through immediately — mid-interval, not a poll later.
func TestClaimGateDoorbellWakesClaim(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	now := t0
	g := claimGate{poll: 30 * time.Second, now: func() time.Time { return now }}
	if !g.allow() {
		t.Fatal("first attempt should be free")
	}
	now = now.Add(5 * time.Second) // mid-interval
	if g.allow() {
		t.Fatal("no doorbell, poll not passed: attempt should be held")
	}
	g.want() // the dispatch consumer rings
	if !g.allow() {
		t.Fatal("doorbell should let the next attempt through at once")
	}
	if g.allow() {
		t.Fatal("the doorbell is consumed: poll still not passed")
	}
}

// TestClaimGateWantPokesWake: want() pokes the scheduler's wake channel
// (non-blocking — a full channel means the scheduler is already awake),
// and a gate with no wake channel still records the doorbell.
func TestClaimGateWantPokesWake(t *testing.T) {
	wake := make(chan struct{}, 1)
	g := claimGate{poll: 30 * time.Second, wake: wake, now: time.Now}
	g.want()
	select {
	case <-wake:
	default:
		t.Fatal("want did not poke the wake channel")
	}
	// Two more rings must not block on the full channel.
	g.want()
	g.want()
	if !g.allow() {
		t.Fatal("doorbell not recorded")
	}
}

// TestClaimGateOffIsLegacy: a poll of 0 disables the gate — every wake
// claims, the pre-pgq-19 behaviour the tests' harnesses rely on.
func TestClaimGateOffIsLegacy(t *testing.T) {
	g := claimGate{} // poll 0
	for i := 0; i < 100; i++ {
		if !g.allow() {
			t.Fatalf("gate with poll 0 held attempt %d", i)
		}
	}
}

// TestClaimNextGatedAndCounted: end to end on the real Loop — with the
// gate on (30s poll, real clock), the first ClaimNext is free, the next
// one inside the interval is a no-op, and a doorbell (WantClaim) makes
// the following one claim within the test's 1s bound. Every attempt that
// ran is in loopd_claim_attempts_total.
func TestClaimNextGatedAndCounted(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng)
	m, _ := NewMetrics()
	l.deps.Metrics = m
	l.gate = claimGate{poll: 30 * time.Second, now: time.Now}

	id, err := l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if id != tickJobID {
		t.Fatalf("first ClaimNext = %q, want %q (first attempt is free)", id, tickJobID)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: "gate2", Title: "second", Instructions: "more work",
		Driver: "loop", Workspace: "/ws/gate2",
	}); err != nil {
		t.Fatal(err)
	}
	// No doorbell, well inside the interval: a no-op, not a claim.
	if id, _ := l.ClaimNext(); id != "" {
		t.Fatalf("ClaimNext inside the poll interval = %q, want blank", id)
	}
	// The doorbell: the claim runs at once — the acceptance bound is 1s.
	start := time.Now()
	l.WantClaim()
	id, err = l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext after doorbell: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("doorbell claim took %s, want under 1s", elapsed)
	}
	if id != "gate2" {
		t.Fatalf("ClaimNext after doorbell = %q, want gate2", id)
	}
	if got := testutil.ToFloat64(m.ClaimAttempts); got != 2 {
		t.Errorf("loopd_claim_attempts_total = %v, want 2 (first free + doorbell)", got)
	}
}
