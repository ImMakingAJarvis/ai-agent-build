// suspend_test.go covers the model-suspend gate (card m6-2c): while the
// loop's model is suspended, Step starts no tick, parks every ready job
// on the model, and claims nothing.
package loop

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// newSuspendEnv is newTickEnv (tick_test.go) with Deps.Model set to the
// registry id the suspend tests suspend.
func newSuspendEnv(t *testing.T, eng engine.Engine, tools ...ops.Tool) (*Loop, *agentjob.Store, *ops.Runner) {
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
	reg := ops.NewRegistry(tools...)
	runner := &ops.Runner{Registry: reg}
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}})
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: runner, Registry: reg,
		Store: store, Config: cfg, Now: time.Now, Model: "brain",
	})
	return l, store, runner
}

// TestSuspendedStepRunsNoTick: with two ready jobs and the model
// suspended, Step starts no tick — the engine sees no chat — and both
// jobs go to waiting on the model, off the ready list.
func TestSuspendedStepRunsNoTick(t *testing.T) {
	eng := fake.New(1)
	rec := &recEngine{Engine: eng}
	l, store, _ := newSuspendEnv(t, rec)
	if _, err := store.Ingest(agentjob.Spec{
		ID: "j2", Title: "second job", Instructions: "count to four",
		Driver: "loop", Workspace: "/ws/j2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("j2"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetModelSuspended("brain", true); err != nil {
		t.Fatal(err)
	}
	if !l.Suspended() {
		t.Fatal("the loop is not suspended with its model marked")
	}

	ran, err := l.Step(context.Background())
	if err != nil {
		t.Fatalf("step: %v", err)
	}
	if ran {
		t.Error("Step ran a tick while the model is suspended, want none")
	}
	if reqs := rec.requests(); len(reqs) != 0 {
		t.Errorf("the engine saw %d chat request(s), want none", len(reqs))
	}
	for _, id := range []string{tickJobID, "j2"} {
		j, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
			t.Errorf("%s is %q (wait_reason %q), want waiting on %q",
				id, j.Status, j.WaitReason, agentjob.WaitModel)
		}
		if j.WaitingSince == "" {
			t.Errorf("%s has no waiting_since", id)
		}
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs, want 0", n)
	}
}

// TestNotSuspendedUnchanged: with the flag off — no marker in the store —
// a tick runs exactly as before.
func TestNotSuspendedUnchanged(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng,
		captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if l.Suspended() {
		t.Fatal("the loop reports suspended with no marker")
	}
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	ran, err := l.Step(context.Background())
	if err != nil || !ran {
		t.Fatalf("step = %v, %v, want a tick as before", ran, err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)",
			j.Status, j.Summary, "all done")
	}
}

// TestSuspendedClaimsNothing: a ready job that sits in the store but not
// yet in the loop's ready list is left alone — not claimed, not parked.
func TestSuspendedClaimsNothing(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
	if err := store.SetModelSuspended("brain", true); err != nil {
		t.Fatal(err)
	}
	if !l.Suspended() {
		t.Fatal("the loop is not suspended with its model marked")
	}
	ran, err := l.Step(context.Background())
	if err != nil {
		t.Fatalf("step: %v", err)
	}
	if ran {
		t.Error("Step ran a tick while the model is suspended, want none")
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready (nothing was claimed or parked)", j.Status)
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs, want 0", n)
	}
}

// TestEmptyModelNeverSuspended: a loop built without Deps.Model is never
// suspended, even with a marker for some model in the store.
func TestEmptyModelNeverSuspended(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng) // Deps.Model is ""
	if err := store.SetModelSuspended("brain", true); err != nil {
		t.Fatal(err)
	}
	if l.Suspended() {
		t.Fatal("a loop with Deps.Model \"\" reports suspended, want false")
	}
}
