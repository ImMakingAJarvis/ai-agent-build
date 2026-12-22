package loop

import (
	"context"
	"os"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// A claim the loop no longer holds (restart, failed half way) is taken
// again, and a claim that keeps getting lost ends the job.
func TestLostClaimIsRequeued(t *testing.T) {
	l, store, _ := newTickEnv(t, fake.New(1), captureTool{name: "shell"})
	for i := 0; i <= maxReclaims; i++ {
		id, err := l.ClaimNext()
		if err != nil || id != tickJobID {
			t.Fatalf("claim %d = %q, %v", i, id, err)
		}
		l.ready = nil // lose it, as a restart does
	}
	if id, err := l.ClaimNext(); err != nil || id != "" {
		t.Fatalf("claim after the cap = %q, %v", id, err)
	}
	if s := statusOf(t, store, tickJobID); s != agentjob.Failed {
		t.Fatalf("job is %q, want failed", s)
	}
}

// When the scheduler ticks a job that is not first, the first one stays in
// the list.
func TestStepKeepsTheJobItDidNotTick(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newStepEnv(t, eng, sched.Params{
		Priorities:       map[string]int{agentjob.ClassFix: 100, agentjob.ClassBuild: 10},
		ReservationFloor: 200,
	})
	ingestLoopJob(t, store, "b1", agentjob.ClassBuild)
	ingestLoopJob(t, store, "f1", agentjob.ClassFix)
	scriptDone(t, eng, "f1")
	for _, id := range []string{"b1", "f1"} {
		if err := l.Submit(id); err != nil {
			t.Fatal(err)
		}
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	for _, id := range l.ready {
		if id == "b1" {
			return
		}
	}
	t.Fatalf("b1 fell out of the ready list: %v", l.ready)
}

// A job killed while queued in the loop is dropped, not run.
func TestStepDropsAKilledJob(t *testing.T) {
	l, store, _ := newTickEnv(t, fake.New(1), captureTool{name: "shell"})
	if _, err := l.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := store.Resolve(tickJobID, agentjob.ResolveCancel, agentjob.Claimed); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if s := statusOf(t, store, tickJobID); s != agentjob.Skipped || len(l.ready) != 0 {
		t.Fatalf("job is %q, ready list %v", s, l.ready)
	}
}

// A busy loop still takes back a claim it lost, and runs it.
func TestStepRequeuesALostClaimWhileBusy(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newStepEnv(t, eng, sched.Params{})
	ingestLoopJob(t, store, "a1", agentjob.ClassBuild)
	if id, err := l.ClaimNext(); err != nil || id != "a1" {
		t.Fatalf("claim = %q, %v", id, err)
	}
	l.ready = nil // lose it
	ingestLoopJob(t, store, "b1", agentjob.ClassBuild)
	if err := l.Submit("b1"); err != nil {
		t.Fatal(err)
	}
	scriptDone(t, eng, "a1") // either may be ticked first
	scriptDone(t, eng, "b1")
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := statusOf(t, store, "a1"); s == agentjob.Claimed {
		t.Fatalf("lost claim is still %q", s)
	}
	if statusOf(t, store, "a1") == agentjob.Done {
		return
	}
	for _, id := range l.ready {
		if id == "a1" {
			return
		}
	}
	t.Fatalf("a1 was neither run nor listed: %v", l.ready)
}

// A local fix that outranks the loop's work takes slot 0: the hold comes
// off so agent-run runs it. The loop keeps working its own job — the two
// runtimes claim disjoint sets (agentjob.Store.Next refuses DriverLoop,
// NextLoop takes only DriverLoop), so idling the loop here could not make
// the local job run sooner; it only starved it. A *running* local round is
// the real contention and TestStepClaimsNothingOverALocalJob covers it.
//
// This test used to assert "the loop claims and ticks nothing". That half
// was ELR-118's outrank rule going past the hold it was written for, and
// on 2026-12-18 it starved a Plane card round for the whole 45-minute
// task-runner bound (15 ready local fix jobs at priority 100 against the
// card's fix-class priority-0 loop job); see step_outrank_test.go.
func TestStepYieldsToAHigherLocalJob(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newStepEnv(t, eng, sched.Params{})
	scriptDone(t, eng, "r1")
	ingestLoopJob(t, store, "r1", agentjob.ClassBuild)
	if _, err := store.ClaimLoop("r1", "round"); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("r1"); err != nil {
		t.Fatal(err)
	}
	if err := l.syncHold(); err != nil {
		t.Fatal(err)
	}
	if !agentjob.RuntimeHold(store.Dir()) && !holdMarker(store) {
		t.Fatal("hold should be on with a claimed loop job")
	}
	if _, err := store.Ingest(agentjob.Spec{ID: "f1", Title: "f1", Instructions: "x",
		Driver: agentjob.DriverLocal, Class: agentjob.ClassFix, Priority: 1000}); err != nil {
		t.Fatal(err)
	}
	if !store.LocalOutranksLoop() {
		t.Fatal("setup: the local fix at priority 1000 should outrank the loop's build job")
	}
	if ran, err := l.Step(context.Background()); err != nil {
		t.Fatalf("step = %v", err)
	} else if !ran {
		t.Fatal("step did not run: the loop idled while a local job only ranked higher")
	}
	if holdMarker(store) {
		t.Fatal("hold still on while a higher local job waits")
	}
	if s := statusOf(t, store, "r1"); s == agentjob.Claimed {
		t.Fatalf("r1 is still %q: the loop ticked nothing while a local job only ranked higher", s)
	}
}

func holdMarker(s *agentjob.Store) bool {
	_, err := os.Stat(agentjob.RuntimeHoldPath(s.Dir()))
	return err == nil
}
