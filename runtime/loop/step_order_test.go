// step_order_test.go covers card m5-6f: Step takes the next job in the
// scheduler's order, not FIFO — the order the Queue page shows is the order
// the loop runs. The tests build on the loop test helpers (fake engine,
// temp store) with a mutable clock, the pattern of newQueueEnv. Each job's
// scripted reply is a final answer, so the job Step ticks finishes and the
// others stay ready — which job went to the engine is read back from the
// store.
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
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// newStepEnv is newTickEnv without its pre-ingested job: a loop over a real
// file store and the given engine, Deps.Sched set, and a mutable clock (the
// pattern of newQueueEnv) so the tests age the ready list.
func newStepEnv(t *testing.T, eng engine.Engine, params sched.Params) (*Loop, *agentjob.Store, *time.Time) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := queueNow
	cfg := config.Default()
	reg := ops.NewRegistry()
	runner := &ops.Runner{Registry: reg}
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}})
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: runner, Registry: reg,
		Store: store, Config: cfg,
		Sched: params,
		Now:   func() time.Time { return now },
	})
	return l, store, &now
}

// scriptDone scripts the job's single model round as a final answer, so a
// tick of it finishes the job in one tick. The fake engine keys a
// conversation on the first user message, which is the job's instructions —
// ingestLoopJob sets those to the id, so the id is the key.
func scriptDone(t *testing.T, eng *fake.Engine, id string) {
	t.Helper()
	eng.Script(id, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "done " + id},
		PromptTokens: 100, OutputTokens: 10,
	})
}

// statusOf returns the job's store status.
func statusOf(t *testing.T, store *agentjob.Store, id string) string {
	t.Helper()
	j, err := store.Get(id)
	if err != nil {
		t.Fatalf("store.Get(%s): %v", id, err)
	}
	return j.Status
}

// TestStepRunsFixBeforeBuild: a build job submitted first and a fix job
// submitted second — the fix job ticks first, its class outranks the build
// regardless of who got here first.
func TestStepRunsFixBeforeBuild(t *testing.T) {
	params := sched.Params{
		Priorities:       map[string]int{agentjob.ClassFix: 100, agentjob.ClassBuild: 10},
		ReservationFloor: 200,
	}
	eng := fake.New(1)
	l, store, now := newStepEnv(t, eng, params)
	ingestLoopJob(t, store, "b1", agentjob.ClassBuild)
	ingestLoopJob(t, store, "f1", agentjob.ClassFix)
	scriptDone(t, eng, "b1")
	scriptDone(t, eng, "f1")
	if err := l.Submit("b1"); err != nil { // the build job, first
		t.Fatal(err)
	}
	*now = now.Add(1 * time.Minute)
	if err := l.Submit("f1"); err != nil { // the fix job, second
		t.Fatal(err)
	}

	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if s := statusOf(t, store, "f1"); s != agentjob.Done {
		t.Errorf("fix job f1 is %q, want done (the fix job ticks before the build)", s)
	}
	if s := statusOf(t, store, "b1"); s != agentjob.Ready {
		t.Errorf("build job b1 is %q, want ready (not yet ticked)", s)
	}
}

// TestStepRunsPinnedFirst: a pin set by the owner puts the job first
// regardless of who got here first — the pinned job ticks before the
// unpinned one.
func TestStepRunsPinnedFirst(t *testing.T) {
	params := sched.Params{
		Priorities:       map[string]int{agentjob.ClassBuild: 50},
		ReservationFloor: 200,
	}
	eng := fake.New(1)
	l, store, now := newStepEnv(t, eng, params)
	ingestLoopJob(t, store, "p1", agentjob.ClassBuild)
	ingestLoopJob(t, store, "p2", agentjob.ClassBuild)
	scriptDone(t, eng, "p1")
	scriptDone(t, eng, "p2")
	if err := l.Submit("p1"); err != nil { // the unpinned job, first
		t.Fatal(err)
	}
	*now = now.Add(1 * time.Minute)
	if err := l.Submit("p2"); err != nil { // the job that will be pinned
		t.Fatal(err)
	}
	if err := store.SetPins([]string{"p2"}); err != nil {
		t.Fatal(err)
	}

	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if s := statusOf(t, store, "p2"); s != agentjob.Done {
		t.Errorf("pinned job p2 is %q, want done (a pinned job runs first)", s)
	}
	if s := statusOf(t, store, "p1"); s != agentjob.Ready {
		t.Errorf("unpinned job p1 is %q, want ready (not yet ticked)", s)
	}
}

// TestStepFIFOWithinEqualScore: two build jobs submitted at the same fake
// time have equal score and equal age, so they order by id — which, for ids
// made in sequence, is today's FIFO.
func TestStepFIFOWithinEqualScore(t *testing.T) {
	params := sched.Params{
		Priorities:       map[string]int{agentjob.ClassBuild: 50},
		ReservationFloor: 200,
	}
	eng := fake.New(1)
	l, store, _ := newStepEnv(t, eng, params)
	ingestLoopJob(t, store, "e1", agentjob.ClassBuild)
	ingestLoopJob(t, store, "e2", agentjob.ClassBuild)
	scriptDone(t, eng, "e1")
	scriptDone(t, eng, "e2")
	// Both at the same fake time: equal class, equal age.
	if err := l.Submit("e1"); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("e2"); err != nil {
		t.Fatal(err)
	}

	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if s := statusOf(t, store, "e1"); s != agentjob.Done {
		t.Errorf("job e1 is %q, want done (equal score orders by id, e1 < e2)", s)
	}
	if s := statusOf(t, store, "e2"); s != agentjob.Ready {
		t.Errorf("job e2 is %q, want ready (not yet ticked)", s)
	}
}

// TestStepZeroParamsKeepsFIFO: with Deps.Sched at its zero value there are
// no priorities, so the order is the ready age — submission order, exactly
// as before. The first-submitted job (the larger id) ticks first, proving
// the order is by age, not id.
func TestStepZeroParamsKeepsFIFO(t *testing.T) {
	eng := fake.New(1)
	l, store, now := newStepEnv(t, eng, sched.Params{})
	ingestLoopJob(t, store, "z1", agentjob.ClassBuild)
	ingestLoopJob(t, store, "z2", agentjob.ClassBuild)
	scriptDone(t, eng, "z1")
	scriptDone(t, eng, "z2")
	// z2 (the larger id) is submitted first, so FIFO order is z2, z1 —
	// the reverse of id order.
	if err := l.Submit("z2"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(1 * time.Minute)
	if err := l.Submit("z1"); err != nil {
		t.Fatal(err)
	}

	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if s := statusOf(t, store, "z2"); s != agentjob.Done {
		t.Errorf("job z2 is %q, want done (the first-submitted job ticks first)", s)
	}
	if s := statusOf(t, store, "z1"); s != agentjob.Ready {
		t.Errorf("job z1 is %q, want ready (not yet ticked)", s)
	}
}
