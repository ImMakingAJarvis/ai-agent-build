// suspend_devices_test.go covers per-model suspension (card m6-5c): with
// devices registered, suspending a model parks only the ready tasks that
// run on that model, and tasks on the other devices keep ticking; with no
// devices the single-model behaviour of card m6-2c holds unchanged.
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

// suspendDeviceEnv builds a loop the way deviceEnv (tick_devices_test.go)
// does — two fake engines, one real slot manager per device — but also
// names the loop's own model (model-1, the "brain"), so Resume can clear
// the suspended model's marker and release what was parked on it.
func suspendDeviceEnv(t *testing.T) (*Loop, *agentjob.Store, *fake.Engine, *fake.Engine) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	jobs := func() *gateJobs { return &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}} }
	mainEng, eng1, eng2 := fake.New(2), fake.New(2), fake.New(2)
	mainSlots := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens}, mainEng, jobs())
	mgr1 := slot.New(slot.Config{Slots: []int{1, 2}}, eng1, jobs())
	mgr2 := slot.New(slot.Config{Slots: []int{1, 2}}, eng2, jobs())
	l := New(Deps{
		Engine:   mainEng,
		Slots:    mainSlots,
		Registry: ops.NewRegistry(),
		Store:    store,
		Config:   cfg,
		Now:      time.Now,
		Model:    "model-1", // the loop's own model: the brain on dev-1
		ModelReg: devicesFile(),
		Devices: map[string]DeviceSet{
			"dev-1": {Engine: eng1, Slots: mgr1},
			"dev-2": {Engine: eng2, Slots: mgr2},
		},
	})
	return l, store, eng1, eng2
}

// TestSuspendParksOnlyItsModel: two devices, suspend model A (the loop's
// own model, model-1). A's ready task stays parked and the marker is set;
// a task on model B ticks and completes through the window. Resume A — A's
// task then ticks.
func TestSuspendParksOnlyItsModel(t *testing.T) {
	l, store, eng1, eng2 := suspendDeviceEnv(t)
	for _, spec := range []agentjob.Spec{
		{ID: "j-a", Title: "task a", Instructions: "task A", Driver: "loop", Workspace: "/ws/j-a", WantModel: "model-1"},
		{ID: "j-b", Title: "task b", Instructions: "task B", Driver: "loop", Workspace: "/ws/j-b", WantModel: "model-2"},
	} {
		if _, err := store.Ingest(spec); err != nil {
			t.Fatal(err)
		}
	}
	eng2.Script("task B", fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "B done"}, PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.Submit("j-a"); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("j-b"); err != nil {
		t.Fatal(err)
	}

	// Suspend model A: the marker goes on model-1 (the loop's own model).
	if err := store.SetModelSuspended("model-1", true); err != nil {
		t.Fatal(err)
	}

	// Step: model A's task parks; model B's task ticks and completes.
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatalf("step: %v", err)
	}
	ja, err := store.Get("j-a")
	if err != nil {
		t.Fatal(err)
	}
	if ja.Status != agentjob.Waiting || ja.WaitReason != agentjob.WaitModel {
		t.Errorf("j-a is %q (wait_reason %q), want parked on the model (%q)",
			ja.Status, ja.WaitReason, agentjob.WaitModel)
	}
	if !store.ModelSuspended("model-1") {
		t.Error("the model-1 marker is not set after suspending model A")
	}
	jb, err := store.Get("j-b")
	if err != nil {
		t.Fatal(err)
	}
	if jb.Status != agentjob.Done || jb.Summary != "B done" {
		t.Errorf("j-b is %q (summary %q), want done (summary %q)", jb.Status, jb.Summary, "B done")
	}

	// Resume A: the marker clears and A's parked task is released, then it
	// ticks and completes on its own device.
	if _, err := l.Resume(context.Background()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if store.ModelSuspended("model-1") {
		t.Error("the model-1 marker is still set after resume")
	}
	eng1.Script("task A", fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "A done"}, PromptTokens: 100, OutputTokens: 10,
	})
	if _, err := l.Step(context.Background()); err != nil {
		t.Fatalf("step after resume: %v", err)
	}
	ja, err = store.Get("j-a")
	if err != nil {
		t.Fatal(err)
	}
	if ja.Status != agentjob.Done || ja.Summary != "A done" {
		t.Errorf("j-a after resume is %q (summary %q), want done (summary %q)",
			ja.Status, ja.Summary, "A done")
	}
}

// TestNoDevicesUnchanged: with no devices registered, suspending the loop
// model parks every ready task and starts no tick — exactly the
// single-model behaviour card m6-2c's tests already assert.
func TestNoDevicesUnchanged(t *testing.T) {
	eng := fake.New(1)
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}})
	l := New(Deps{
		Engine: eng, Slots: mgr, Registry: ops.NewRegistry(),
		Store: store, Config: cfg, Now: time.Now, Model: "brain",
	})
	for _, spec := range []agentjob.Spec{
		{ID: "j-x", Title: "x", Instructions: "x", Driver: "loop", Workspace: "/ws/j-x"},
		{ID: "j-y", Title: "y", Instructions: "y", Driver: "loop", Workspace: "/ws/j-y"},
	} {
		if _, err := store.Ingest(spec); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Submit("j-x"); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("j-y"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetModelSuspended("brain", true); err != nil {
		t.Fatal(err)
	}

	ran, err := l.Step(context.Background())
	if err != nil {
		t.Fatalf("step: %v", err)
	}
	if ran {
		t.Error("Step ran a tick while the loop model is suspended, want none")
	}
	for _, id := range []string{"j-x", "j-y"} {
		j, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitModel {
			t.Errorf("%s is %q (wait_reason %q), want parked on the model (%q)",
				id, j.Status, j.WaitReason, agentjob.WaitModel)
		}
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs, want 0", n)
	}
}
