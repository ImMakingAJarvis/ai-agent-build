package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// spawnStore opens a temp store with one parent ingested: driver loop,
// with a workspace (and, when given, want_model and priority).
func spawnStore(t *testing.T, wantModel string, priority int) *agentjob.Store {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	sp := agentjob.Spec{
		ID:           "parent-1",
		Title:        "parent job",
		Instructions: "the parent's work",
		Driver:       agentjob.DriverLoop,
		Workspace:    "/work/parent-1",
		WantModel:    wantModel,
		Priority:     priority,
	}
	if _, err := store.Ingest(sp); err != nil {
		t.Fatalf("ingest parent: %v", err)
	}
	return store
}

// spawnCall runs spawn_task for the named job with the given args.
func spawnCall(t *testing.T, store *agentjob.Store, jobID string, args string) ops.Result {
	t.Helper()
	return NewSpawnTask(store).Run(context.Background(), ops.Call{
		JobID: jobID,
		Args:  json.RawMessage(args),
	}, nil)
}

func TestSpawnChild(t *testing.T) {
	store := spawnStore(t, "", 0)
	res := spawnCall(t, store, "parent-1",
		`{"brief":"summarize the log","inputs":["a.txt","b.txt"]}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	if res.Output != "spawned parent-1-c1" {
		t.Fatalf("output %q", res.Output)
	}
	child, err := store.Get("parent-1-c1")
	if err != nil {
		t.Fatalf("child not ingested: %v", err)
	}
	if child.ParentID != "parent-1" {
		t.Errorf("parent_id %q", child.ParentID)
	}
	if child.RootID != "parent-1" { // parent had no root: its id is the root
		t.Errorf("root_id %q", child.RootID)
	}
	if child.Workspace != "/work/parent-1" {
		t.Errorf("workspace %q", child.Workspace)
	}
	if child.Driver != agentjob.DriverLoop {
		t.Errorf("driver %q", child.Driver)
	}
	want := "summarize the log\n\nInputs (read these):\n- a.txt\n- b.txt"
	if child.Instructions != want {
		t.Errorf("instructions %q, want %q", child.Instructions, want)
	}
}

func TestSpawnIDsIncrement(t *testing.T) {
	store := spawnStore(t, "", 0)
	first := spawnCall(t, store, "parent-1", `{"brief":"one"}`)
	second := spawnCall(t, store, "parent-1", `{"brief":"two"}`)
	if first.Output != "spawned parent-1-c1" {
		t.Errorf("first %q (err %q)", first.Output, first.Error)
	}
	if second.Output != "spawned parent-1-c2" {
		t.Errorf("second %q (err %q)", second.Output, second.Error)
	}
	if _, err := store.Get("parent-1-c1"); err != nil {
		t.Errorf("c1 missing: %v", err)
	}
	if _, err := store.Get("parent-1-c2"); err != nil {
		t.Errorf("c2 missing: %v", err)
	}
}

func TestSpawnNoBrief(t *testing.T) {
	store := spawnStore(t, "", 0)
	res := spawnCall(t, store, "parent-1", `{"inputs":["a.txt"]}`)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q, want failed", res.Status)
	}
	if res.Error != "brief is required" {
		t.Errorf("error %q", res.Error)
	}
	if _, err := store.Get("parent-1-c1"); err == nil {
		t.Error("no child may be ingested without a brief")
	}
}

func TestSpawnUnknownParent(t *testing.T) {
	store := spawnStore(t, "", 0)
	res := spawnCall(t, store, "ghost", `{"brief":"do it"}`)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q, want failed", res.Status)
	}
	if _, err := store.Get("ghost-c1"); err == nil {
		t.Error("no child may be ingested for an unknown parent")
	}
}

func TestSpawnModelAndPriority(t *testing.T) {
	store := spawnStore(t, "parent-model", 5)
	res := spawnCall(t, store, "parent-1",
		`{"brief":"with args","model":"arg-model","priority":9}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	child, err := store.Get("parent-1-c1")
	if err != nil {
		t.Fatalf("child missing: %v", err)
	}
	if child.WantModel != "arg-model" {
		t.Errorf("want_model %q, want arg-model", child.WantModel)
	}
	if child.Priority != 9 {
		t.Errorf("priority %d, want 9", child.Priority)
	}

	// Absent args: the parent's model and priority apply.
	res = spawnCall(t, store, "parent-1", `{"brief":"inherited"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	child, err = store.Get("parent-1-c2")
	if err != nil {
		t.Fatalf("child missing: %v", err)
	}
	if child.WantModel != "parent-model" {
		t.Errorf("want_model %q, want parent-model", child.WantModel)
	}
	if child.Priority != 5 {
		t.Errorf("priority %d, want 5", child.Priority)
	}
	if strings.Contains(child.Instructions, "Inputs") {
		t.Errorf("no inputs given, instructions %q", child.Instructions)
	}
}
