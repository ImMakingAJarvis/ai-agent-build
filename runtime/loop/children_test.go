// children_test.go covers card m8-1c: the parent parks on its open
// children. When every op is done but a child is still open, the loop
// leaves the parent waiting with wait_reason child instead of making it
// ready (and does not resubmit it); with no open children the parent goes
// ready, as before.
package loop

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// spawnScript is a first tick with one spawn-style tool call: the parent
// hands a brief to a child and the op finishes at once.
func spawnScript(callID, tool string) fake.Step {
	return fake.Step{
		Reply: engine.Message{
			Role: "assistant",
			ToolCalls: []engine.ToolCall{
				{ID: callID, Name: tool, Arguments: json.RawMessage(`{}`)},
			},
		},
		PromptTokens: 100, OutputTokens: 20,
	}
}

// readyCount is the length of the loop's in-memory ready list — the
// "not resubmitted" assertion.
func readyCount(l *Loop) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.ready)
}

// TestParkOnChild: a parent whose ops are all done but which still has an
// open child stays waiting with wait_reason child — not ready, and not
// resubmitted.
func TestParkOnChild(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{
		name: "spawn_task",
		res:  ops.Result{Status: agentjob.OpDone, Output: "spawned child-1"},
	})
	// The parent has one open child in the store (a freshly ingested job
	// is ready, which counts as open).
	if _, err := store.Ingest(agentjob.Spec{
		ID: "child-1", Title: "child", Instructions: "do the child thing",
		ParentID: tickJobID, Driver: "loop", Workspace: "/ws/child-1",
	}); err != nil {
		t.Fatal(err)
	}
	eng.Script(tickInstructions, spawnScript("call_1", "spawn_task"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	// The spawn op finishes: every op is done, but the child is open, so
	// the parent parks with wait_reason child.
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "spawned child-1"}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitChild {
		t.Errorf("parent is %q (wait_reason %q), want waiting (%s)",
			j.Status, j.WaitReason, agentjob.WaitChild)
	}
	if n := readyCount(l); n != 0 {
		t.Errorf("ready list has %d job(s), want 0 (a parked parent is not resubmitted)", n)
	}
}

// TestReadyWhenNoChildren: a parent with no children goes ready when its
// last op finishes — the existing behaviour, untouched by the child park.
func TestReadyWhenNoChildren(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{
		name: "spawn_task",
		res:  ops.Result{Status: agentjob.OpDone, Output: "spawned child-1"},
	})
	eng.Script(tickInstructions, spawnScript("call_1", "spawn_task"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "spawned child-1"}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Errorf("parent is %q (wait_reason %q), want ready with no wait reason",
			j.Status, j.WaitReason)
	}
	l.mu.Lock()
	ready := append([]string(nil), l.ready...)
	l.mu.Unlock()
	if len(ready) != 1 || ready[0] != tickJobID {
		t.Errorf("ready list = %v, want [%s]", ready, tickJobID)
	}
}
