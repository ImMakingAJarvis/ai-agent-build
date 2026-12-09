// suspend_test.go covers the model-suspend gate (card m6-2c): while the
// loop's model is suspended, Step starts no tick, parks every ready job
// on the model, and claims nothing.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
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

// storeBridge is the slot.Jobs view over the agent job store (the same
// adapter loopd wires in newDeps): the slot manager's snapshot and warm
// slot writes land in the store the loop's Suspend reads.
type storeBridge struct{ store *agentjob.Store }

func (b storeBridge) Get(id string) (slot.JobState, error) {
	job, err := b.store.Get(id)
	if err != nil {
		return slot.JobState{}, err
	}
	js := slot.JobState{ID: id, Running: job.Status == agentjob.Running, Tokens: job.Tokens}
	if job.Snapshot != nil {
		js.Snapshot = job.Snapshot.File
		js.SnapshotFingerprint = job.Snapshot.Fingerprint
	}
	return js, nil
}

func (b storeBridge) SetSnapshot(id, file, fingerprint string, tokens int) error {
	job, err := b.store.Get(id)
	if err != nil {
		return err
	}
	job.Snapshot = &agentjob.SnapshotRef{File: file, Fingerprint: fingerprint, Tokens: tokens}
	job.Tokens = tokens
	return b.store.SetStatus(id, job.State)
}

func (b storeBridge) SetWarmSlot(id string, s *int) error {
	job, err := b.store.Get(id)
	if err != nil {
		return err
	}
	job.WarmSlot = s
	return b.store.SetStatus(id, job.State)
}

// newSuspendSlotEnv is newSuspendEnv with the slot manager wired to the
// real job store through storeBridge (as loopd does) and returned, so
// the tests can warm slots and read the snapshots Suspend's EraseWarm
// saves (card m6-2f).
func newSuspendSlotEnv(t *testing.T, slots []int, eng engine.Engine) (*Loop, *agentjob.Store, *slot.Manager) {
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
	cfg.Slots = slots
	reg := ops.NewRegistry()
	runner := &ops.Runner{Registry: reg}
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, storeBridge{store: store})
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: runner, Registry: reg,
		Store: store, Config: cfg, Now: time.Now, Model: "brain",
	})
	return l, store, mgr
}

// warmSlot leaves jobID's KV cache warm in a slot of the manager,
// holding tokens tokens: the test acquires a slot for the job and
// releases it. It returns the slot's number.
func warmSlot(t *testing.T, mgr *slot.Manager, jobID string, tokens int) int {
	t.Helper()
	lz, err := mgr.Acquire(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	mgr.Release(lz, tokens)
	return lz.Slot
}

// TestSuspendSnapshotsWarmSlots: a warm cache that reaches
// SnapshotMinTokens is saved to "<job>.bin" and then its slot is
// erased; the job's snapshot ref is set in the store and the result
// lists the job (card m6-2f).
func TestSuspendSnapshotsWarmSlots(t *testing.T) {
	eng := fake.New(1)
	l, store, mgr := newSuspendSlotEnv(t, []int{0}, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	slotN := warmSlot(t, mgr, tickJobID, 5000)

	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if _, ok := eng.Saved()[tickJobID+".bin"]; !ok {
		t.Errorf("the engine saved %v, want %q", eng.Saved(), tickJobID+".bin")
	}
	if n, err := eng.SlotTokens(slotN); err != nil || n != 0 {
		t.Errorf("slot %d holds %d tokens after Suspend, want it erased (SaveSlot before EraseSlot)",
			slotN, n)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Snapshot == nil || j.Snapshot.File != tickJobID+".bin" {
		t.Errorf("snapshot ref = %+v, want file %q", j.Snapshot, tickJobID+".bin")
	}
	if len(res.Snapshots) != 1 || res.Snapshots[0] != tickJobID {
		t.Errorf("Snapshots = %v, want [%s]", res.Snapshots, tickJobID)
	}
	if res.Erased != 1 {
		t.Errorf("Erased = %d, want 1", res.Erased)
	}
}

// TestSuspendSmallCacheNoSnapshot: a warm cache below SnapshotMinTokens
// is erased without being saved — nothing is recorded and the job keeps
// no snapshot ref (card m6-2f).
func TestSuspendSmallCacheNoSnapshot(t *testing.T) {
	eng := fake.New(1)
	l, store, mgr := newSuspendSlotEnv(t, []int{0}, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	slotN := warmSlot(t, mgr, tickJobID, 500)

	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if got := eng.Saved(); len(got) != 0 {
		t.Errorf("the engine saved %v, want no snapshot", got)
	}
	if n, err := eng.SlotTokens(slotN); err != nil || n != 0 {
		t.Errorf("slot %d holds %d tokens after Suspend, want it erased", slotN, n)
	}
	if len(res.Snapshots) != 0 {
		t.Errorf("Snapshots = %v, want none", res.Snapshots)
	}
	if res.Erased != 1 {
		t.Errorf("Erased = %d, want 1", res.Erased)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Snapshot != nil {
		t.Errorf("snapshot ref = %+v, want none", j.Snapshot)
	}
}

// TestSuspendPublishesEvents: each parked job gets one model.suspended
// event, carrying the model it is parked on (card m6-2f).
func TestSuspendPublishesEvents(t *testing.T) {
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
	type ev struct {
		id   string
		typ  string
		data map[string]string
	}
	var got []ev
	l.deps.Publish = func(jobID, typ string, data map[string]string) {
		got = append(got, ev{jobID, typ, data})
	}

	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Publish was called %d times, want once per parked job", len(got))
	}
	for i, id := range res.Parked {
		if got[i].id != id || got[i].typ != queue.EvModelSuspended {
			t.Errorf("event %d = %s %q, want %s %q", i, got[i].id, got[i].typ, id, queue.EvModelSuspended)
		}
		if got[i].data["model"] != "brain" {
			t.Errorf("event %d data = %v, want model=brain", i, got[i].data)
		}
	}
}

// TestSuspendSlotsColdAfter: after Suspend every slot is cold again —
// no warm job and no tokens left in the slot records (card m6-2f).
func TestSuspendSlotsColdAfter(t *testing.T) {
	eng := fake.New(2)
	l, store, mgr := newSuspendSlotEnv(t, []int{0, 1}, eng)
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
	warmSlot(t, mgr, tickJobID, 5000)
	warmSlot(t, mgr, "j2", 5000)

	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if res.Erased != 2 {
		t.Errorf("Erased = %d, want 2", res.Erased)
	}
	for _, r := range mgr.Resident() {
		if r.Job != "" || r.Tokens != 0 {
			t.Errorf("slot %d is still warm for %q with %d tokens, want cold",
				r.Slot, r.Job, r.Tokens)
		}
	}
}

// TestSuspendBusySlot: a slot still running a tick is left warm, and
// Suspend ends with ErrSuspendBusy — the marker stays set, so a retry
// continues (card m6-2f).
func TestSuspendBusySlot(t *testing.T) {
	eng := fake.New(1)
	l, store, mgr := newSuspendSlotEnv(t, []int{0}, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	lz, err := mgr.Acquire(context.Background(), tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	// The lease stays held: the slot runs a tick, Suspend must not touch it.

	res, err := l.Suspend(context.Background(), 10*time.Millisecond)
	if !errors.Is(err, ErrSuspendBusy) {
		t.Fatalf("Suspend = %v, want ErrSuspendBusy", err)
	}
	if !store.ModelSuspended("brain") {
		t.Error("the model marker is not set after a busy Suspend")
	}
	for _, r := range mgr.Resident() {
		if !r.Running || r.Job != tickJobID {
			t.Errorf("slot %d = %+v, want still running for %s", r.Slot, r, tickJobID)
		}
	}
	if res.Erased != 0 || len(res.Snapshots) != 0 {
		t.Errorf("busy Suspend erased %d slot(s) and snapshotted %v, want none",
			res.Erased, res.Snapshots)
	}
	mgr.Release(lz, 100)
}

// TestResumeReleasesWaiting: jobs parked on the model by Suspend go
// ready and back into the loop's ready list when it resumes; the
// result lists them (card m6-2g).
func TestResumeReleasesWaiting(t *testing.T) {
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
	if _, err := l.Suspend(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("Suspend: %v", err)
	}

	res, err := l.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(res.Released) != 2 || res.Released[0] != tickJobID || res.Released[1] != "j2" {
		t.Errorf("Released = %v, want [%s j2]", res.Released, tickJobID)
	}
	if len(res.StillWaiting) != 0 {
		t.Errorf("StillWaiting = %v, want none", res.StillWaiting)
	}
	for _, id := range []string{tickJobID, "j2"} {
		j, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != agentjob.Ready || j.WaitReason != "" {
			t.Errorf("%s is %q (wait_reason %q), want ready", id, j.Status, j.WaitReason)
		}
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 2 {
		t.Errorf("ready list has %d jobs, want 2", n)
	}
}

// TestResumeKeepsOpWaiting: a job with an operation still running stays
// waiting when the model resumes — now on the operation, not the model
// (card m6-2g, lifecycle rule 4).
func TestResumeKeepsOpWaiting(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Suspend(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if err := store.PutOp(tickJobID, agentjob.LoopOp{
		ID: "op1", Tool: "shell",
		Args:   json.RawMessage(`{"cmd":"sleep 1"}`),
		Status: agentjob.OpRunning,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := l.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(res.Released) != 0 {
		t.Errorf("Released = %v, want none — the job still has an open op", res.Released)
	}
	if len(res.StillWaiting) != 1 || res.StillWaiting[0] != tickJobID {
		t.Errorf("StillWaiting = %v, want [%s]", res.StillWaiting, tickJobID)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Errorf("job is %q (wait_reason %q), want waiting on the operation",
			j.Status, j.WaitReason)
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs, want 0", n)
	}
}

// TestResumeClearsMarker: the model's marker is off and the loop no
// longer reports suspended after Resume (card m6-2g).
func TestResumeClearsMarker(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Suspend(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if !store.ModelSuspended("brain") {
		t.Fatal("setup: the model marker is not set")
	}

	if _, err := l.Resume(context.Background()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if store.ModelSuspended("brain") {
		t.Error("the model marker is still set after Resume")
	}
	if l.Suspended() {
		t.Error("the loop reports suspended after Resume")
	}
}

// TestResumeWithoutSuspendIsNoop: with no marker and nothing waiting on
// the model, Resume is not an error and changes nothing (card m6-2g).
func TestResumeWithoutSuspendIsNoop(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}

	res, err := l.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume without a prior Suspend: %v, want no error", err)
	}
	if len(res.Released) != 0 || len(res.StillWaiting) != 0 {
		t.Errorf("Resume = %+v, want nothing released or still waiting", res)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Errorf("job is %q (wait_reason %q), want ready and untouched", j.Status, j.WaitReason)
	}
}

// TestResumeSweepsOrphan: the marker is already off but a job is still
// waiting on the model — a crash between the clear and the park — and
// Resume's sweep releases it (card m6-2g).
func TestResumeSweepsOrphan(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newSuspendEnv(t, eng)
	if store.ModelSuspended("brain") {
		t.Fatal("setup: the model marker is set")
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	st := j.State
	st.Status = agentjob.Waiting
	st.WaitReason = agentjob.WaitModel
	if err := store.SetStatus(tickJobID, st); err != nil {
		t.Fatal(err)
	}

	res, err := l.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(res.Released) != 1 || res.Released[0] != tickJobID {
		t.Errorf("Released = %v, want [%s]", res.Released, tickJobID)
	}
	if len(res.StillWaiting) != 0 {
		t.Errorf("StillWaiting = %v, want none", res.StillWaiting)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Errorf("job is %q (wait_reason %q), want ready", j.Status, j.WaitReason)
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 1 {
		t.Errorf("ready list has %d jobs, want 1", n)
	}
}

// TestResumePublishesEvents: each job the sweep settles gets one
// model.resumed event, carrying the model it was parked on (card
// m6-2g, as Suspend publishes model.suspended per parked job from
// m6-2f).
func TestResumePublishesEvents(t *testing.T) {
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
	if _, err := l.Suspend(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	type ev struct {
		id   string
		typ  string
		data map[string]string
	}
	var got []ev
	l.deps.Publish = func(jobID, typ string, data map[string]string) {
		got = append(got, ev{jobID, typ, data})
	}

	res, err := l.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	// Each released job also re-enters the ready list — card m9-2a
	// publishes a task.submitted per re-queue — so keep the model
	// events only.
	resumed := []ev{}
	for _, e := range got {
		if e.typ == queue.EvModelResumed {
			resumed = append(resumed, e)
		}
	}
	if len(resumed) != len(res.Released) {
		t.Fatalf("events = %+v, want one model.resumed per released job", got)
	}
	for i, id := range res.Released {
		if resumed[i].id != id {
			t.Errorf("event %d = %s, want %s", i, resumed[i].id, id)
		}
		if resumed[i].data["model"] != "brain" {
			t.Errorf("event %d data = %v, want model=brain", i, resumed[i].data)
		}
	}
}

// TestResumeNoModel: a loop without Deps.Model has no model to resume —
// an error, and the marker of some other model is left as it was
// (card m6-2g).
func TestResumeNoModel(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng) // Deps.Model is ""
	if err := store.SetModelSuspended("brain", true); err != nil {
		t.Fatal(err)
	}

	res, err := l.Resume(context.Background())
	if err == nil || err.Error() != "loop: no model to resume" {
		t.Fatalf("Resume = %+v, %v, want the no-model error", res, err)
	}
	if !store.ModelSuspended("brain") {
		t.Error("the marker of a model the loop does not drive was cleared")
	}
}
