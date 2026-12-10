// errorside_wire_test.go covers card m8-2d: the wiring of the M8.2
// decision into the error path of HandleOpDone. A failed or timed-out
// op whose error text is longer than error_inline_bytes ("big"), or
// whose identical call has now failed error_repeat times ("repeat"),
// with on_error side_task, gets its error saved to a handle and a fix
// child spawned through spawn_task: the parent's tool message is one
// short status line naming the handle and the child, and the parent
// parks on its open child (M8.1c). When neither trigger fires — or
// on_error is off — no child is spawned and the inline spill path is
// unchanged.
package loop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
)

// newWireEnv is newTickEnv with the spawn_task tool registered against
// the same store, so the error path can spawn a fix child: the parent
// is the tickJobID job ingested with a Workspace, and the extra tools
// (the failing call) are the runner's tools.
func newWireEnv(t *testing.T, eng engine.Engine, extra ...ops.Tool) (*Loop, *agentjob.Store) {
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
	reg := ops.NewRegistry(append(extra, tools.NewSpawnTask(store))...)
	runner := &ops.Runner{Registry: reg}
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}})
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: runner, Registry: reg,
		Store: store, Config: cfg, Now: time.Now,
	})
	return l, store
}

// lastToolMessage returns the toolContent of the last tool message in
// the job's log.
func lastToolMessage(t *testing.T, store *agentjob.Store, jobID string) toolContent {
	t.Helper()
	msgs, err := store.Messages(jobID)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		var tc toolContent
		if err := json.Unmarshal(msgs[i].Content, &tc); err != nil {
			t.Fatalf("tool message content %s: %v", msgs[i].Content, err)
		}
		return tc
	}
	t.Fatal("no tool message in the log")
	return toolContent{}
}

// TestErrorSideTaskWireBig: a failed op with a big error (longer than
// error_inline_bytes) spawns child j1-c1 with the fix brief; the
// parent's tool message is the short status line, not the full error,
// and the parent ends waiting with wait_reason child.
func TestErrorSideTaskWireBig(t *testing.T) {
	big := strings.Repeat("boom ", 100) // 500 bytes, over the 100-byte limit
	eng := fake.New(1)
	l, store := newWireEnv(t, eng,
		captureTool{name: "shell", res: ops.Result{Status: agentjob.OpFailed, Error: big}})
	l.deps.Config.OnError = "side_task"
	l.deps.Config.ErrorInlineBytes = 100
	l.deps.Config.ErrorRepeat = 10
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpFailed, Error: big}); err != nil {
		t.Fatalf("HandleOpDone: %v", err)
	}

	// The child exists, is the parent's first child, and starts with
	// the packed fix brief naming the tool and the saved error's handle.
	child, err := store.Get(tickJobID + "-c1")
	if err != nil {
		t.Fatalf("child %s-c1 is missing: %v", tickJobID, err)
	}
	if child.ParentID != tickJobID || child.Workspace != "/ws/"+tickJobID {
		t.Errorf("child parent/workspace = %q/%q, want %q/%q", child.ParentID, child.Workspace, tickJobID, "/ws/"+tickJobID)
	}
	handle := filepath.Join(store.JobDir(tickJobID), "ops", "call_1.full")
	if !strings.Contains(child.Instructions, "The failing call is shell") {
		t.Errorf("the child's brief does not name the failing call:\n%s", child.Instructions)
	}
	if !strings.Contains(child.Instructions, handle) {
		t.Errorf("the child's brief does not name the error handle %s:\n%s", handle, child.Instructions)
	}
	if !strings.Contains(child.Instructions, "search_output") {
		t.Errorf("the child's brief does not point at search_output:\n%s", child.Instructions)
	}

	// The full error was saved under the handle.
	full, err := os.ReadFile(handle)
	if err != nil {
		t.Fatalf("the saved error is missing: %v", err)
	}
	if string(full) != "ERROR: "+big {
		t.Errorf("the saved error is %d bytes, want the %d-byte error text", len(full), len("ERROR: "+big))
	}

	// The parent's tool message is the one short status line — not the
	// full error — and the parent parks on its open child.
	tc := lastToolMessage(t, store, tickJobID)
	want := "[error " + handle + "] shell failed (1 time(s), big); fix side-task " + tickJobID + "-c1 spawned"
	if tc.Content != want {
		t.Errorf("tool message = %q, want %q", tc.Content, want)
	}
	if strings.Contains(tc.Content, big[:20]) {
		t.Errorf("the tool message keeps part of the big error")
	}
	j, _ := store.Get(tickJobID)
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitChild {
		t.Errorf("parent is %q (wait_reason %q), want waiting on its child", j.Status, j.WaitReason)
	}
}

// TestErrorSideTaskWireRepeat: a small error whose identical call has
// now failed error_repeat times spawns a child; the first failure took
// the inline path, the second fires the repeat trigger.
func TestErrorSideTaskWireRepeat(t *testing.T) {
	small := "disk full" // 16 bytes with the ERROR: prefix, under the limit
	eng := fake.New(1)
	l, store := newWireEnv(t, eng,
		captureTool{name: "shell", res: ops.Result{Status: agentjob.OpFailed, Error: small}})
	l.deps.Config.OnError = "side_task"
	l.deps.Config.ErrorInlineBytes = 100
	l.deps.Config.ErrorRepeat = 2
	// The model retries the same call after the first failure: same
	// tool and args, so the second failure is a repeat.
	eng.Script(tickInstructions,
		oneCallScript("call_1", "shell"),
		oneCallScript("call_2", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 1 = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpFailed, Error: small}); err != nil {
		t.Fatalf("first HandleOpDone: %v", err)
	}
	if _, err := store.Get(tickJobID + "-c1"); err == nil {
		t.Fatal("the first failure spawned a child; it should stay inline")
	}
	if tc := lastToolMessage(t, store, tickJobID); tc.Content != "ERROR: "+small {
		t.Errorf("first tool message = %q, want the inline %q", tc.Content, "ERROR: "+small)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Fatalf("after the first failure the parent is %q, want ready", j.Status)
	}

	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 2 = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_2", ops.Result{Status: agentjob.OpFailed, Error: small}); err != nil {
		t.Fatalf("second HandleOpDone: %v", err)
	}

	// The repeat fired: the child exists and the tool message is the
	// status line naming both failures and the child.
	if _, err := store.Get(tickJobID + "-c1"); err != nil {
		t.Fatalf("the repeated failure did not spawn a child: %v", err)
	}
	tc := lastToolMessage(t, store, tickJobID)
	handle := filepath.Join(store.JobDir(tickJobID), "ops", "call_2.full")
	want := "[error " + handle + "] shell failed (2 time(s), repeat); fix side-task " + tickJobID + "-c1 spawned"
	if tc.Content != want {
		t.Errorf("tool message = %q, want %q", tc.Content, want)
	}
	j, _ := store.Get(tickJobID)
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitChild {
		t.Errorf("parent is %q (wait_reason %q), want waiting on its child", j.Status, j.WaitReason)
	}
}

// TestErrorSideTaskWireInline: a small first-time error spawns no
// child; the parent's tool message is the inline ERROR text.
func TestErrorSideTaskWireInline(t *testing.T) {
	small := "disk full"
	eng := fake.New(1)
	l, store := newWireEnv(t, eng,
		captureTool{name: "shell", res: ops.Result{Status: agentjob.OpFailed, Error: small}})
	l.deps.Config.OnError = "side_task"
	l.deps.Config.ErrorInlineBytes = 100
	l.deps.Config.ErrorRepeat = 2
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpFailed, Error: small}); err != nil {
		t.Fatalf("HandleOpDone: %v", err)
	}
	if _, err := store.Get(tickJobID + "-c1"); err == nil {
		t.Fatal("a first-time small error spawned a child; it should stay inline")
	}
	tc := lastToolMessage(t, store, tickJobID)
	if tc.Content != "ERROR: "+small {
		t.Errorf("tool message = %q, want the inline %q", tc.Content, "ERROR: "+small)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Errorf("parent is %q (wait_reason %q), want ready with no wait reason", j.Status, j.WaitReason)
	}
}

// TestErrorSideTaskWireOff: on_error off spawns no child even for a big
// error; the inline spill path runs as before.
func TestErrorSideTaskWireOff(t *testing.T) {
	big := strings.Repeat("boom ", 100)
	eng := fake.New(1)
	l, store := newWireEnv(t, eng,
		captureTool{name: "shell", res: ops.Result{Status: agentjob.OpFailed, Error: big}})
	l.deps.Config.OnError = "off"
	l.deps.Config.ErrorInlineBytes = 100
	l.deps.Config.ErrorRepeat = 2
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpFailed, Error: big}); err != nil {
		t.Fatalf("HandleOpDone: %v", err)
	}
	if _, err := store.Get(tickJobID + "-c1"); err == nil {
		t.Fatal("on_error off spawned a child for a big error")
	}
	tc := lastToolMessage(t, store, tickJobID)
	if strings.Contains(tc.Content, "fix side-task") {
		t.Errorf("the tool message is a status line, not the inline error: %q", tc.Content)
	}
	if !strings.HasPrefix(tc.Content, "ERROR: "+big[:10]) {
		t.Errorf("the tool message does not carry the inline error: %q", tc.Content)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Errorf("parent is %q, want ready", j.Status)
	}
}
