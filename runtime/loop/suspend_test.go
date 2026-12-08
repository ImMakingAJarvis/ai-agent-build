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

// holdEngine wraps a fake engine (card m6-2d): every Chat returns a
// stream that blocks on the release channel at its first Recv and then
// replays the fake's scripted reply — a tick held mid-reply until the
// test closes release. The step is popped through the fake's own Chat,
// so the timeline and slot accounting are the fake's.
type holdEngine struct {
	*fake.Engine
	release chan struct{}
}

func (h *holdEngine) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	s, err := h.Engine.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	return &holdStream{next: s, release: h.release, ctx: ctx}, nil
}

// holdStream blocks on release until it is closed, then delegates; if
// the tick's context is cancelled first — a preemption (card m6-2e) —
// Recv returns the context error instead, so a preempted tick's model
// round ends even though the stream was never released.
type holdStream struct {
	next    engine.Stream
	release chan struct{}
	ctx     context.Context
}

func (s *holdStream) Recv() (engine.Chunk, error) {
	select {
	case <-s.release:
	case <-s.ctx.Done():
		return engine.Chunk{}, s.ctx.Err()
	}
	return s.next.Recv()
}

func (s *holdStream) Close() error { return s.next.Close() }

// startBlockedTick runs one Step in a goroutine against a blocked stream
// and waits until the tick is inside the stream (TickJob reports the
// job), so the test can inspect the loop mid-tick. It returns the done
// channel of the Step goroutine.
func startBlockedTick(t *testing.T, l *Loop, eng *fake.Engine) <-chan struct{} {
	t.Helper()
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = l.Step(context.Background())
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for l.TickJob() != tickJobID {
		select {
		case <-done:
			t.Fatal("Step returned before its tick reached the stream")
		case <-time.After(time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the tick never reached the stream")
		}
	}
	return done
}

// TestTickJobDuringTick: while a tick is blocked mid-reply, TickJob
// reports the job id; after the reply is released and the tick ends, it
// is "" again (card m6-2d).
func TestTickJobDuringTick(t *testing.T) {
	eng := fake.New(1)
	hold := &holdEngine{Engine: eng, release: make(chan struct{})}
	l, _, _ := newSuspendEnv(t, hold)
	done := startBlockedTick(t, l, eng)

	if got := l.TickJob(); got != tickJobID {
		t.Fatalf("TickJob during the tick = %q, want %q", got, tickJobID)
	}
	close(hold.release)
	<-done
	if got := l.TickJob(); got != "" {
		t.Errorf("TickJob after the tick = %q, want \"\"", got)
	}
}

// TestWaitTickEndTrue: with a tick blocked mid-reply, WaitTickEnd
// returns true shortly after the release — within 1 s (card m6-2d).
func TestWaitTickEndTrue(t *testing.T) {
	eng := fake.New(1)
	hold := &holdEngine{Engine: eng, release: make(chan struct{})}
	l, _, _ := newSuspendEnv(t, hold)
	done := startBlockedTick(t, l, eng)

	close(hold.release)
	start := time.Now()
	if !l.WaitTickEnd(context.Background(), 10*time.Second) {
		t.Fatal("WaitTickEnd = false after the release, want true")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("WaitTickEnd took %v after the release, want under 1 s", d)
	}
	<-done
}

// TestWaitTickEndTimesOut: with the tick still blocked, WaitTickEnd
// returns false when max passes (card m6-2d).
func TestWaitTickEndTimesOut(t *testing.T) {
	eng := fake.New(1)
	hold := &holdEngine{Engine: eng, release: make(chan struct{})}
	l, _, _ := newSuspendEnv(t, hold)
	done := startBlockedTick(t, l, eng)

	if l.WaitTickEnd(context.Background(), 50*time.Millisecond) {
		t.Error("WaitTickEnd = true while the tick is still running, want false")
	}
	close(hold.release)
	<-done
}

// TestWaitTickEndIdle: with no tick running, WaitTickEnd returns true at
// once — even with max 0, the single check (card m6-2d).
func TestWaitTickEndIdle(t *testing.T) {
	eng := fake.New(1)
	l, _, _ := newSuspendEnv(t, eng)
	if !l.WaitTickEnd(context.Background(), 0) {
		t.Error("WaitTickEnd with no tick and max 0 = false, want true")
	}
}

// TestSuspendIdleParksReady: with no tick running, Suspend sets the
// marker and parks every ready job on the model; the result lists the
// ids it parked (card m6-2e).
func TestSuspendIdleParksReady(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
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

	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if res.Preempted != "" {
		t.Errorf("Preempted = %q, want \"\" (no tick was running)", res.Preempted)
	}
	if len(res.Parked) != 2 || res.Parked[0] != tickJobID || res.Parked[1] != "j2" {
		t.Errorf("Parked = %v, want [%s j2]", res.Parked, tickJobID)
	}
	if !store.ModelSuspended("brain") {
		t.Error("the model marker is not set after Suspend")
	}
	for _, id := range []string{tickJobID, "j2"} {
		j, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
			t.Errorf("%s is %q (wait_reason %q), want waiting on the model",
				id, j.Status, j.WaitReason)
		}
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs, want 0", n)
	}
}

// TestSuspendWaitsForTickWithinGrace: a tick blocked mid-reply that
// finishes within the grace is not preempted — it ends as its reply
// dictates, and the park takes only what is still ready (card m6-2e).
func TestSuspendWaitsForTickWithinGrace(t *testing.T) {
	eng := fake.New(1)
	hold := &holdEngine{Engine: eng, release: make(chan struct{})}
	l, store, _ := newSuspendEnv(t, hold)
	if _, err := store.Ingest(agentjob.Spec{
		ID: "j2", Title: "second job", Instructions: "count to four",
		Driver: "loop", Workspace: "/ws/j2",
	}); err != nil {
		t.Fatal(err)
	}
	// The running tick and the ready job behind it.
	done := startBlockedTick(t, l, eng)
	if err := l.Submit("j2"); err != nil {
		t.Fatal(err)
	}
	// Release the stream well inside the 2 s grace.
	time.Sleep(100 * time.Millisecond)
	close(hold.release)

	res, err := l.Suspend(context.Background(), 2*time.Second)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if res.Preempted != "" {
		t.Errorf("Preempted = %q, want \"\" (the tick finished within the grace)", res.Preempted)
	}
	if len(res.Parked) != 1 || res.Parked[0] != "j2" {
		t.Errorf("Parked = %v, want [j2] — the running job ended as its reply dictated", res.Parked)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("%s is %q (summary %q), want done (summary %q)",
			tickJobID, j.Status, j.Summary, "all done")
	}
	j2, err := store.Get("j2")
	if err != nil {
		t.Fatal(err)
	}
	if j2.Status != agentjob.Waiting || j2.WaitReason != agentjob.WaitModel {
		t.Errorf("j2 is %q (wait_reason %q), want waiting on the model", j2.Status, j2.WaitReason)
	}
	<-done
}

// TestSuspendPreemptsAfterGrace: a tick that does not finish within the
// grace is preempted — its partial reply is discarded, the job goes back
// to ready and the park moves it to waiting on the model (card m6-2e).
func TestSuspendPreemptsAfterGrace(t *testing.T) {
	eng := fake.New(1)
	hold := &holdEngine{Engine: eng, release: make(chan struct{})}
	l, store, _ := newSuspendEnv(t, hold)
	done := startBlockedTick(t, l, eng)

	res, err := l.Suspend(context.Background(), 50*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if res.Preempted != tickJobID {
		t.Errorf("Preempted = %q, want %q", res.Preempted, tickJobID)
	}
	if len(res.Parked) != 1 || res.Parked[0] != tickJobID {
		t.Errorf("Parked = %v, want [%s] — the preempted job went back to ready and was parked",
			res.Parked, tickJobID)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
		t.Errorf("job is %q (wait_reason %q), want waiting on the model", j.Status, j.WaitReason)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Role == "assistant" {
			t.Errorf("an assistant message was written for the preempted reply: %s", m.Content)
		}
	}
	<-done
}

// TestSuspendTwiceIdempotent: a second Suspend just continues — the
// marker is already set, no tick runs, nothing is left ready to park
// (card m6-2e).
func TestSuspendTwiceIdempotent(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("first Suspend: %v", err)
	}
	if len(res.Parked) != 1 || res.Parked[0] != tickJobID || res.Preempted != "" {
		t.Fatalf("first Suspend = %+v, want the job parked and nothing preempted", res)
	}
	res2, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("second Suspend: %v", err)
	}
	if len(res2.Parked) != 0 || res2.Preempted != "" {
		t.Errorf("second Suspend = %+v, want nothing parked and nothing preempted", res2)
	}
	if !store.ModelSuspended("brain") {
		t.Error("the model marker is not set after the second Suspend")
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
		t.Errorf("job is %q (wait_reason %q), want waiting on the model", j.Status, j.WaitReason)
	}
}

// TestSuspendNoModel: a loop without Deps.Model has no model to suspend
// (card m6-2e).
func TestSuspendNoModel(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng) // Deps.Model is ""
	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err == nil || err.Error() != "loop: no model to suspend" {
		t.Fatalf("Suspend = %+v, %v, want the no-model error", res, err)
	}
	if store.ModelSuspended("brain") {
		t.Error("a marker was set for a model the loop does not drive")
	}
}
