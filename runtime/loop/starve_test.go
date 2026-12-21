// The starvation guard (2026-12-16): Step's local-lane yield gates
// (LocalRunning, LocalOutranksLoop) carry no bound of their own, so a
// local lane that always has a running or ready job held loopd out for
// days — Plane card rounds were never claimed, the task-runner's
// 45-minute harness budget burned, and the cards blocked after 3
// attempts (job fix-plane-run_task-0d8914b8). A job that has waited in
// the ready list past Deps.StarveGrace ticks through both gates.
package loop

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

func TestStepStarvesPastLocalGate(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	// A controllable clock: the job enters the ready list at T0 and the
	// local job below holds slot 0 for the whole test.
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	l.deps.Now = func() time.Time { return now }
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	startLocalJob(t, store, "local1")

	// Within the grace: the gate holds — nothing is ticked, the job
	// stays ready (the pre-guard behaviour, TestStepIdlesWhileLocalJob-
	// Running covers it in depth).
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step within grace = %v, %v; want false, nil", ran, err)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Fatalf("job is %q within grace, want ready", j.Status)
	}

	// Past the grace: the same gate stands down and the starved job
	// ticks, so the loop's work is bounded no matter how busy the local
	// lane is.
	now = now.Add(defaultStarveGrace + time.Minute)
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step past grace = %v, %v; want the tick", ran, err)
	}
}

func TestStarveWarningFiresOncePerJob(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	l.deps.Now = func() time.Time { return now }
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	startLocalJob(t, store, "local1")

	now = now.Add(defaultStarveGrace + time.Minute)
	if !l.starveCheck() {
		t.Fatal("starveCheck within a starved list = false, want true")
	}
	if !l.starveWarned[tickJobID] {
		t.Fatal("the starved job was not recorded as warned")
	}
	// Leaving the list clears the warning with the ready interval, so a
	// job that comes back later warns again instead of staying silent.
	l.mu.Lock()
	l.removeReadyLocked(tickJobID)
	l.mu.Unlock()
	if l.starveWarned[tickJobID] {
		t.Fatal("starveWarned survived removeReadyLocked")
	}
	_ = store
}