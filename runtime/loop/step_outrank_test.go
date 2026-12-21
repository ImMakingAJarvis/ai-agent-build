// step_outrank_test.go: a ready local job that outranks the loop's queue
// must not starve the loop's job. The two runtimes claim disjoint sets —
// agentjob.Store.Next refuses DriverLoop and NextLoop takes only
// DriverLoop — so a local job never runs a loop job, and yielding the
// claim to it cannot make it run sooner. Only a *live* local round is real
// contention, and LocalRunning gates that. This regressed on 2026-12-18:
// a Plane card round (loop job, class fix, priority 0) sat ready behind 15
// ready local fix jobs for the whole 45-minute task-runner bound and the
// card blocked with its acceptance check failing on files no round had
// written.
package loop

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// ingestLocalJob stores a ready local-driver job — the kind agent-run
// claims — at the given class and priority.
func ingestLocalJob(t *testing.T, store *agentjob.Store, id, class string, prio int) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{
		ID: id, Title: id, Instructions: id,
		Driver: agentjob.DriverLocal, Class: class, Priority: prio,
		Workspace: "/ws/" + id,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestStepClaimsLoopJobDespiteOutrankingLocalJob: the ready local fix job
// outranks the ready loop job (same class band, higher priority), so
// LocalOutranksLoop is true and the runtime hold must come off — but Step
// still claims and ticks the loop job, because agent-run can never run it.
func TestStepClaimsLoopJobDespiteOutrankingLocalJob(t *testing.T) {
	params := sched.Params{
		Priorities:       map[string]int{agentjob.ClassFix: 100, agentjob.ClassBuild: 10},
		ReservationFloor: 200,
	}
	eng := fake.New(1)
	l, store, _ := newStepEnv(t, eng, params)

	// A ready local fix job at priority 100 and a ready loop fix job at
	// priority 0: the local one ranks first, exactly the shape that
	// starved the card round.
	ingestLocalJob(t, store, "loc1", agentjob.ClassFix, 100)
	ingestLoopJob(t, store, "card1", agentjob.ClassFix)
	scriptDone(t, eng, "card1")

	if !store.LocalOutranksLoop() {
		t.Fatal("setup: LocalOutranksLoop = false, want true (the local job must outrank the loop job)")
	}
	if err := l.Submit("card1"); err != nil {
		// Submit queues it for the loop's own ready list; the starvation
		// is in the store-side comparison, so drop back to the claim path
		// the task-runner's card round takes.
		_ = err
	}

	if ran, err := l.Step(context.Background()); err != nil {
		t.Fatalf("step: %v", err)
	} else if !ran {
		t.Errorf("step did not run: a ready outranking local job suppressed the claim (starved loop job regression)")
	}
	if s := statusOf(t, store, "card1"); s == agentjob.Ready {
		t.Errorf("loop job card1 is still %q: the loop claimed nothing while a local job only *ranked* higher", s)
	}
	// The hold still comes off, which is what the outrank rule was written
	// for: agent-run takes the local job off slot 0.
	if _, err := os.Stat(filepath.Join(store.Dir(), "runtime.hold")); !os.IsNotExist(err) {
		t.Errorf("runtime hold marker still present after syncHold (stat err = %v), want removed", err)
	}
	if s := statusOf(t, store, "loc1"); s != agentjob.Ready {
		t.Errorf("local job loc1 is %q, want ready (agent-run runs it, not loopd)", s)
	}
}

// TestStepStillYieldsToARunningLocalJob: the ELR-118 gate is untouched —
// while a local round is live on slot 0 the loop claims nothing, even when
// no local job outranks it.
func TestStepStillYieldsToARunningLocalJob(t *testing.T) {
	params := sched.Params{
		Priorities:       map[string]int{agentjob.ClassFix: 100, agentjob.ClassBuild: 10},
		ReservationFloor: 200,
	}
	eng := fake.New(1)
	l, store, _ := newStepEnv(t, eng, params)

	ingestLoopJob(t, store, "card1", agentjob.ClassBuild)
	scriptDone(t, eng, "card1")
	// A claimed local job whose PID is this test process: alive(), so
	// LocalRunning is true and slot 0 is busy.
	if _, err := store.Ingest(agentjob.Spec{
		ID: "loc1", Title: "loc1", Instructions: "loc1",
		Driver: agentjob.DriverLocal, Class: agentjob.ClassBackground,
		Workspace: "/ws/loc1",
	}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get("loc1")
	if err != nil {
		t.Fatal(err)
	}
	j.RanWith = agentjob.DriverLocal
	j.Status = agentjob.Running
	j.PID = os.Getpid()
	if err := store.SetStatus("loc1", j.State); err != nil {
		t.Fatal(err)
	}
	if !store.LocalRunning() {
		t.Fatal("setup: LocalRunning = false, want true")
	}

	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step = %v, %v; want false, nil (a live local round holds slot 0)", ran, err)
	}
	if s := statusOf(t, store, "card1"); s != agentjob.Ready {
		t.Errorf("loop job card1 is %q, want ready (loopd must not schedule over a running local job)", s)
	}
}