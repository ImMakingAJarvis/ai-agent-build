// suspend_roundtrip_test.go is the roundtrip test of card m6-2h: a job
// with a 5000-token context survives the swap — the model suspends (its
// warm cache is saved and its slot erased), the engine restarts (slots
// empty, the snapshot files and the model identity kept), the model
// resumes — and the job's next tick refills its slot from the snapshot
// and finishes from there, not from scratch. The twin test: the
// restarted engine serves a different model, so the snapshot's
// fingerprint no longer matches — no restore, the snapshot ref is
// dropped, and the tick re-prefills and still finishes.
package loop

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// rtTool is a test tool that blocks in Run until release is closed: its
// op keeps running across the suspend and finishes only when the test
// says so (the card: the op finishes AFTER Suspend).
type rtTool struct {
	name    string
	res     ops.Result
	release chan struct{}
}

func (r rtTool) Spec() ops.Spec {
	return ops.Spec{Name: r.name, Description: "test tool", Class: ops.Quick}
}

func (r rtTool) Run(ctx context.Context, call ops.Call, progress func()) ops.Result {
	select {
	case <-r.release:
	case <-ctx.Done():
	}
	return r.res
}

// restoreUse is one RestoreSlot call the engine received: the slot and
// the snapshot name it was refilled from.
type restoreUse struct {
	slot int
	name string
}

// snapRec is the fake engine plus a record of the RestoreSlot and
// EraseSlot calls it received, in order (the fake records its saves in
// Saved() already).
type snapRec struct {
	*fake.Engine
	mu           sync.Mutex
	restoreCalls []restoreUse
	eraseCalls   []int
}

func (r *snapRec) RestoreSlot(ctx context.Context, slot int, name string) error {
	r.mu.Lock()
	r.restoreCalls = append(r.restoreCalls, restoreUse{slot: slot, name: name})
	r.mu.Unlock()
	return r.Engine.RestoreSlot(ctx, slot, name)
}

func (r *snapRec) EraseSlot(ctx context.Context, slot int) error {
	r.mu.Lock()
	r.eraseCalls = append(r.eraseCalls, slot)
	r.mu.Unlock()
	return r.Engine.EraseSlot(ctx, slot)
}

// restores returns the RestoreSlot calls so far, in order.
func (r *snapRec) restores() []restoreUse {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]restoreUse, len(r.restoreCalls))
	copy(out, r.restoreCalls)
	return out
}

// erases returns the slots the EraseSlot calls dropped, in order.
func (r *snapRec) erases() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int, len(r.eraseCalls))
	copy(out, r.eraseCalls)
	return out
}

// newRoundtripEnv builds a loop over a real file store, the given
// engine and the given tool, driving the "brain" model with two slots —
// the shape the swap roundtrip runs in. The slot manager reads the
// gateJobs map (gate_test.go), and the runner feeds finished ops back
// through HandleOpDone.
func newRoundtripEnv(t *testing.T, eng engine.Engine, tool ops.Tool) (*Loop, *agentjob.Store, *gateJobs) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: tickJobID, Title: "roundtrip job", Instructions: tickInstructions,
		Driver: "loop", Workspace: "/ws/" + tickJobID,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Slots = []int{0, 1}
	reg := ops.NewRegistry(tool)
	runner := &ops.Runner{Registry: reg}
	jobs := &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}}
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens}, eng, jobs)
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: runner, Registry: reg,
		Store: store, Config: cfg, Now: time.Now, Model: "brain",
	})
	runner.OnDone = func(jobID, opID string, res ops.Result) {
		if err := l.HandleOpDone(jobID, opID, res); err != nil {
			t.Errorf("HandleOpDone(%s, %s): %v", jobID, opID, err)
		}
	}
	return l, store, jobs
}

// waitFor polls until f holds or the timeout passes; the tests use it to
// wait for the op's goroutine to finish the settle.
func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestSuspendRestartResumeRestores is the whole promise (card m6-2h): a
// job with a 5000-token context survives the swap and continues from
// its snapshot, not from scratch.
func TestSuspendRestartResumeRestores(t *testing.T) {
	eng := fake.New(2)
	rec := &snapRec{Engine: eng}
	release := make(chan struct{})
	l, store, jobs := newRoundtripEnv(t, rec, rtTool{
		name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}, release: release,
	})
	eng.Script(tickInstructions,
		fake.Step{
			Reply: engine.Message{
				Role: "assistant",
				ToolCalls: []engine.ToolCall{
					{ID: "call_1", Name: "shell", Arguments: json.RawMessage(`{"cmd":"ls"}`)},
				},
			},
			PromptTokens: 4900, OutputTokens: 100, // a 5000-token context
		},
		fake.Step{
			Reply:        engine.Message{Role: "assistant", Content: "done"},
			PromptTokens: 5000, OutputTokens: 10,
		},
	)

	// Tick 1: the tool call. The job waits on its op, which keeps
	// running.
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Fatalf("after tick 1 the job is %q (wait %q), want waiting (%s)",
			j.Status, j.WaitReason, agentjob.WaitOperation)
	}

	// Suspend the model. The job is waiting on its op, so the park leaves
	// it; its warm slot is saved and erased — the engine is about to die.
	if _, err := l.Suspend(context.Background(), 0); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if saved := eng.Saved(); saved[tickJobID+".bin"] != 5000 {
		t.Fatalf("Saved = %v, want %q with the 5000-token cache", saved, tickJobID+".bin")
	}
	if got := rec.erases(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("EraseSlot calls = %v, want the one for the job's slot 0", got)
	}
	if key, _ := eng.SlotKey(0); key != "" {
		t.Fatalf("slot 0 still holds %q after Suspend", key)
	}
	if js, _ := jobs.Get(tickJobID); js.Snapshot != tickJobID+".bin" || js.SnapshotFingerprint == "" {
		t.Fatalf("the job's snapshot ref is %q/%q, want %q with a fingerprint",
			js.Snapshot, js.SnapshotFingerprint, tickJobID+".bin")
	}

	// The op finishes AFTER the suspend: HandleOpDone must leave the job
	// waiting on the model, not ready.
	close(release)
	waitFor(t, "the job parked on the model", func() bool {
		j, err := store.Get(tickJobID)
		return err == nil && j.WaitReason == agentjob.WaitModel
	})
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
		t.Fatalf("after the op the job is %q (wait %q), want waiting (%s)",
			j.Status, j.WaitReason, agentjob.WaitModel)
	}

	// The engine restarts: every slot comes back empty, the snapshot
	// files and the model identity are kept.
	for _, s := range []int{0, 1} {
		if err := eng.EraseSlot(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := eng.Saved()[tickJobID+".bin"]; !ok {
		t.Fatal("the restart dropped the snapshot file")
	}

	// Resume: the marker clears and the job — with no open ops — goes
	// ready and is submitted.
	res, err := l.Resume(context.Background())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(res.Released) != 1 || res.Released[0] != tickJobID {
		t.Fatalf("Released = %v, want [%s]", res.Released, tickJobID)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Fatalf("after Resume the job is %q, want ready", j.Status)
	}

	// Tick 2: the slot is refilled from the job's snapshot — the tick
	// runs under a lease with Restored true — and the final reply
	// finishes the job from its restored context.
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	rs := rec.restores()
	if len(rs) != 1 || rs[0].slot != 0 || rs[0].name != tickJobID+".bin" {
		t.Fatalf("RestoreSlot calls = %+v, want slot 0 from %q", rs, tickJobID+".bin")
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Done || j.Summary != "done" {
		t.Fatalf("after tick 2 the job is %q (summary %q), want done (summary %q)",
			j.Status, j.Summary, "done")
	}
}

// TestSuspendRestartOtherModelDropsSnapshot: the twin — the restarted
// engine serves a different model, so the job's snapshot fingerprint no
// longer matches: no restore, the snapshot ref is dropped from the
// store, and the tick re-prefills and finishes anyway.
func TestSuspendRestartOtherModelDropsSnapshot(t *testing.T) {
	eng := fake.New(2)
	rec := &snapRec{Engine: eng}
	release := make(chan struct{})
	l, store, jobs := newRoundtripEnv(t, rec, rtTool{
		name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}, release: release,
	})
	eng.Script(tickInstructions,
		fake.Step{
			Reply: engine.Message{
				Role: "assistant",
				ToolCalls: []engine.ToolCall{
					{ID: "call_1", Name: "shell", Arguments: json.RawMessage(`{"cmd":"ls"}`)},
				},
			},
			PromptTokens: 4900, OutputTokens: 100,
		},
		fake.Step{
			Reply:        engine.Message{Role: "assistant", Content: "done"},
			PromptTokens: 5000, OutputTokens: 10,
		},
	)

	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if _, err := l.Suspend(context.Background(), 0); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if saved := eng.Saved(); saved[tickJobID+".bin"] != 5000 {
		t.Fatalf("Saved = %v, want the 5000-token snapshot", saved)
	}
	close(release)
	waitFor(t, "the job parked on the model", func() bool {
		j, err := store.Get(tickJobID)
		return err == nil && j.WaitReason == agentjob.WaitModel
	})

	// The engine restarts with a different model: the slots are empty,
	// the snapshot files are kept, but the fingerprint changed.
	for _, s := range []int{0, 1} {
		if err := eng.EraseSlot(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	eng.SetInfo(engine.ModelInfo{ID: "other-model", ContextTokens: 131072})

	if _, err := l.Resume(context.Background()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	// The fingerprint mismatch: no restore, the snapshot ref is dropped
	// from the store, and the tick re-prefills.
	if rs := rec.restores(); len(rs) != 0 {
		t.Fatalf("RestoreSlot calls = %+v, want none (fingerprint mismatch)", rs)
	}
	if js, _ := jobs.Get(tickJobID); js.Snapshot != "" || js.SnapshotFingerprint != "" {
		t.Fatalf("the job's snapshot ref is %q/%q, want cleared", js.Snapshot, js.SnapshotFingerprint)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Done || j.Summary != "done" {
		t.Fatalf("after tick 2 the job is %q (summary %q), want done (summary %q)",
			j.Status, j.Summary, "done")
	}
	if tl := eng.Timeline(); len(tl) != 2 {
		t.Fatalf("Chat calls = %d, want 2 (the tick re-prefills)", len(tl))
	}
}
