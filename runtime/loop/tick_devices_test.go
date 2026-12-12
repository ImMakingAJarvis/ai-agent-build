package loop

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// devicesFile is the model registry the device tests resolve against:
// two local models, one per device (card m6-5a's device wiring).
func devicesFile() *registry.File {
	return &registry.File{
		Models: []registry.Model{
			{ID: "model-1", Device: "dev-1"},
			{ID: "model-2", Device: "dev-2"},
		},
		Devices: []registry.Device{
			{ID: "dev-1", Engine: "llama.cpp", Endpoint: "http://127.0.0.1:11434", Slots: 2},
			{ID: "dev-2", Engine: "llama.cpp", Endpoint: "http://127.0.0.1:11435", Slots: 2},
		},
	}
}

// deviceEnv builds a loop whose legacy Engine/Slots pair (the fallback)
// is mainEng/mainSlots, and whose Deps.Devices hold one fake engine and
// one real slot manager per device: dev-1 on eng1/mgr1, dev-2 on
// eng2/mgr2. The fake engines key a conversation on the user message's
// content, so each task's instructions double as its script key.
func deviceEnv(t *testing.T) (*Loop, *agentjob.Store, *fake.Engine, *fake.Engine, *fake.Engine, *slot.Manager, *slot.Manager) {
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
		ModelReg: devicesFile(),
		Devices: map[string]DeviceSet{
			"dev-1": {Engine: eng1, Slots: mgr1},
			"dev-2": {Engine: eng2, Slots: mgr2},
		},
	})
	return l, store, mainEng, eng1, eng2, mgr1, mgr2
}

// TestBackendFor: a model that names a device gets that device's engine
// and slot manager; an unknown model, a model with no want-model, and a
// loop with no devices registered all fall back to the loop's own pair.
func TestBackendFor(t *testing.T) {
	l, _, mainEng, eng1, eng2, mgr1, mgr2 := deviceEnv(t)

	// A job whose model names device 2 gets engine 2 and its slot
	// manager — and device 1 the same way.
	if eng, slots := l.backendFor("model-2"); eng != eng2 || slots != mgr2 {
		t.Errorf("backendFor(model-2) = %T/%p, want dev-2's engine and slot manager", eng, slots)
	}
	if eng, slots := l.backendFor("model-1"); eng != eng1 || slots != mgr1 {
		t.Errorf("backendFor(model-1) = %T/%p, want dev-1's engine and slot manager", eng, slots)
	}

	// An unknown model falls back to the loop's own pair.
	if eng, slots := l.backendFor("unknown"); eng != mainEng || slots != mainSlots(t, l) {
		t.Errorf("backendFor(unknown) = %T/%p, want the loop's own pair", eng, slots)
	}
	// No want-model (empty) falls back too.
	if eng, slots := l.backendFor(""); eng != mainEng || slots != mainSlots(t, l) {
		t.Errorf("backendFor(\"\") = %T/%p, want the loop's own pair", eng, slots)
	}

	// A loop with no devices registered falls back even for a known model.
	nd := New(Deps{Engine: mainEng, Slots: mainSlots(t, l), ModelReg: devicesFile()})
	if eng, slots := nd.backendFor("model-2"); eng != mainEng || slots != mainSlots(t, l) {
		t.Errorf("no-devices backendFor(model-2) = %T/%p, want the loop's own pair", eng, slots)
	}
}

// mainSlots keeps the fallback pair out of deviceEnv's return list: the
// loop's own Slots field.
func mainSlots(t *testing.T, l *Loop) *slot.Manager { return l.deps.Slots }

// TestTickRunsOnSeparateDevices: two ready tasks, one per device; the
// tick drives each on its own device — each fake engine records its own
// Chat call (the legacy engine sees none) and each slot manager
// acquires and releases its own slot — and both tasks complete.
func TestTickRunsOnSeparateDevices(t *testing.T) {
	l, store, mainEng, eng1, eng2, mgr1, mgr2 := deviceEnv(t)
	for _, spec := range []agentjob.Spec{
		{ID: "j-a", Title: "task a", Instructions: "task A", Driver: "loop", Workspace: "/ws/j-a", WantModel: "model-1"},
		{ID: "j-b", Title: "task b", Instructions: "task B", Driver: "loop", Workspace: "/ws/j-b", WantModel: "model-2"},
	} {
		if _, err := store.Ingest(spec); err != nil {
			t.Fatal(err)
		}
	}
	eng1.Script("task A", fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "A done"}, PromptTokens: 100, OutputTokens: 10,
	})
	eng2.Script("task B", fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "B done"}, PromptTokens: 100, OutputTokens: 10,
	})

	if err := l.tick(context.Background(), "j-a"); err != nil {
		t.Fatalf("tick j-a: %v", err)
	}
	if err := l.tick(context.Background(), "j-b"); err != nil {
		t.Fatalf("tick j-b: %v", err)
	}

	// Each device engine recorded exactly its own task's Chat call, and
	// the legacy engine was never asked.
	if uses := eng1.Timeline(); len(uses) != 1 || uses[0].Key != "task A" {
		t.Errorf("dev-1 engine timeline = %+v, want exactly task A", uses)
	}
	if uses := eng2.Timeline(); len(uses) != 1 || uses[0].Key != "task B" {
		t.Errorf("dev-2 engine timeline = %+v, want exactly task B", uses)
	}
	if uses := mainEng.Timeline(); len(uses) != 0 {
		t.Errorf("legacy engine timeline = %+v, want no calls", uses)
	}

	// Each slot manager acquired and released its own slot: a probe job
	// can take one on each device.
	if _, err := mgr1.Acquire(context.Background(), "probe-1"); err != nil {
		t.Errorf("dev-1 slot not released: %v", err)
	}
	if _, err := mgr2.Acquire(context.Background(), "probe-2"); err != nil {
		t.Errorf("dev-2 slot not released: %v", err)
	}

	// Both tasks complete, each on its own device.
	for id, want := range map[string]string{"j-a": "A done", "j-b": "B done"} {
		j, err := store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != agentjob.Done || j.Summary != want {
			t.Errorf("%s is %q (summary %q), want done (%q)", id, j.Status, j.Summary, want)
		}
	}
}
