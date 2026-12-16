// claim_gate_test.go — the doorbell claim gate (card
// loopd-doorbell-claim): Step claims only when Deps.ClaimAllowed says
// so, the claim-attempt counter follows the attempts, and the gate
// itself works listener-less (no broker) and re-arms its wake channel.
package loop

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// newGateEnv builds a loop like newTickEnv but with Deps.Metrics and
// Deps.ClaimAllowed set — the two pieces the claim gate needs.
func newGateEnv(t *testing.T, allow func() bool) (*Loop, *agentjob.Store, *Metrics) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: tickJobID, Title: "tick job", Instructions: tickInstructions,
		Driver: "loop", Workspace: "/ws/" + tickJobID,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	eng := fake.New(1)
	reg := ops.NewRegistry()
	runner := &ops.Runner{Registry: reg}
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}})
	m, _ := NewMetrics()
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: runner, Registry: reg,
		Store: store, Config: cfg, Now: time.Now,
		Metrics: m, ClaimAllowed: allow,
	})
	return l, store, m
}

// TestStepClaimGateBlocksClaim: while ClaimAllowed refuses, Step reports
// no work, claims nothing (the job stays ready in the store) and counts
// no attempt; once it allows, the same Step claims the job and the
// attempt counter moves by one.
func TestStepClaimGateBlocksClaim(t *testing.T) {
	allowed := false
	l, store, m := newGateEnv(t, func() bool { return allowed })

	ran, err := l.Step(context.Background())
	if err != nil {
		t.Fatalf("Step (gated): %v", err)
	}
	if ran {
		t.Error("Step (gated) = ran, want no work: the claim is gated")
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready (the gated Step must not claim)", j.Status)
	}
	if n := testutil.ToFloat64(m.ClaimAttempts); n != 0 {
		t.Errorf("claim attempts = %v, want 0 while the gate refuses", n)
	}

	allowed = true
	ran, err = l.Step(context.Background())
	if err != nil {
		t.Fatalf("Step (allowed): %v", err)
	}
	if ran {
		t.Error("Step (allowed) = ran, want false: the claim is not a tick")
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Claimed {
		t.Errorf("job is %q, want claimed once the gate allows", j.Status)
	}
	if n := testutil.ToFloat64(m.ClaimAttempts); n != 1 {
		t.Errorf("claim attempts = %v, want 1", n)
	}
}

// TestStepWithoutClaimAllowedClaims: nil ClaimAllowed keeps the old
// behaviour — Step claims the ready loop job without a gate.
func TestStepWithoutClaimAllowedClaims(t *testing.T) {
	l, store, m := newGateEnv(t, nil)
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Claimed {
		t.Errorf("job is %q, want claimed (nil gate claims as before)", j.Status)
	}
	if n := testutil.ToFloat64(m.ClaimAttempts); n != 1 {
		t.Errorf("claim attempts = %v, want 1", n)
	}
}

// TestClaimGateWithoutConn: a gate built with no broker connection
// raises no consumers, its Wanted flag swaps, its wake channel signals
// and re-arms, and Close is safe with no listeners.
func TestClaimGateWithoutConn(t *testing.T) {
	g := NewClaimGate(context.Background(), "loop", "node1", nil)
	defer g.Close()

	if g.Wanted() {
		t.Error("Wanted() = true on a fresh gate, want false")
	}
	// A signal closes the current wake channel and replaces it, so a
	// parked scheduler wakes and re-arms for the next doorbell.
	ch := g.WaitCh()
	g.signal()
	select {
	case <-ch:
	default:
		t.Fatal("signal did not close the wake channel")
	}
	select {
	case <-g.WaitCh():
		t.Fatal("re-armed wake channel is closed, want open")
	default:
	}

	// The wanted flag is a swap: one doorbell wakes exactly one claim.
	g.claimWanted.Store(true)
	if !g.Wanted() {
		t.Error("Wanted() = false after the flag was set, want true")
	}
	if g.Wanted() {
		t.Error("Wanted() = true twice, want the flag consumed by the first call")
	}
}

// TestClaimGateKeys: the gate's two queues are the pool's "any" queue
// and its node queue, under the dispatch namespace (contract:
// internal/queue/dispatch.go).
func TestClaimGateKeys(t *testing.T) {
	if got, want := queue.QueueName(queue.DoorbellKey("loop", "any")), "dispatch.loop.any"; got != want {
		t.Errorf("any queue = %q, want %q", got, want)
	}
	if got, want := queue.QueueName(queue.DoorbellKey("loop", "node1")), "dispatch.loop.node1"; got != want {
		t.Errorf("node queue = %q, want %q", got, want)
	}
}