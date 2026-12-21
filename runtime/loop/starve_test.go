// Starvation failover (loop_claim_starve_after): the Step gates —
// LocalRunning (card ELR-118) and LocalOutranksLoop (#729) — can stay
// true indefinitely on a busy box. A loop job ready longer than the
// threshold is claimed anyway. Without the failover 111 consecutive
// card rounds sat ready past the task-runner harness's 45m bound
// between 2026-12-17 and 2026-12-20.
package loop

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// oldLoopJob ingests a driver-loop job created two hours ago — past
// the 15m default threshold.
func oldLoopJob(t *testing.T, s *agentjob.Store) {
	t.Helper()
	if _, err := s.Ingest(agentjob.Spec{
		ID: "old1", Title: "old1", Instructions: "old1",
		Driver: agentjob.DriverLoop, Class: agentjob.ClassBuild, Workspace: "/ws/old1",
		CreatedAt: time.Now().Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("ingest old1: %v", err)
	}
}

// claimedOne reports whether either ready loop job left the ready state
// (the pick order between the two is not the point — the claim is).
func claimedOne(t *testing.T, s *agentjob.Store) {
	t.Helper()
	for _, id := range []string{"old1", tickJobID} {
		j, err := s.Get(id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if j.Status != agentjob.Ready {
			return
		}
	}
	t.Fatal("nothing was claimed while a loop job was starved")
}

// TestStepClaimsStarvedLoopJobWhileLocalRunning: the LocalRunning gate
// yields to a starved loop job even while a local job holds slot 0.
func TestStepClaimsStarvedLoopJobWhileLocalRunning(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	oldLoopJob(t, store)
	startLocalJob(t, store, "local1")
	// A claim is not a tick: Step reports false, but the job is claimed.
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step = %v, %v; want false, nil (the claim)", ran, err)
	}
	claimedOne(t, store)
}

// TestStepClaimsStarvedLoopJobOverOutrankingLocal: the LocalOutranksLoop
// gate yields to a starved loop job even with a ready local fix waiting.
func TestStepClaimsStarvedLoopJobOverOutrankingLocal(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	oldLoopJob(t, store)
	if _, err := store.Ingest(agentjob.Spec{
		ID: "fix1", Title: "fix1", Instructions: "fix1",
		Driver: agentjob.DriverLocal, Class: agentjob.ClassFix,
	}); err != nil {
		t.Fatalf("ingest fix1: %v", err)
	}
	if !store.LocalOutranksLoop() {
		t.Fatal("test setup: a ready local fix must outrank the loop's build jobs")
	}
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step = %v, %v; want false, nil (the claim)", ran, err)
	}
	claimedOne(t, store)
}

// TestStepHoldsFreshLoopJobWhileLocalRunning is the negative control:
// with no job past the threshold the gates hold exactly as before
// (TestStepIdlesWhileLocalJobRunning covers the tick side).
func TestStepHoldsFreshLoopJobWhileLocalRunning(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	startLocalJob(t, store, "local1")
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step = %v, %v; want false, nil (the gate holds)", ran, err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != agentjob.Ready {
		t.Fatalf("a fresh loop job must not be claimed while a local job runs, got %q", j.Status)
	}
}
