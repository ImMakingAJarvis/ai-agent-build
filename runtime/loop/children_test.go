// children_test.go covers card m8-1c: the parent parks on its open
// children. When every op is done but a child is still open, the loop
// leaves the parent waiting with wait_reason child instead of making it
// ready (and does not resubmit it); with no open children the parent goes
// ready, as before.
package loop

import (
	"context"
	"encoding/json"
	"strings"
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

// --- card m8-1d: child results --------------------------------------------

// parkOnChild puts the parent into the state SweepChildren tends:
// waiting on its children.
func parkOnChild(t *testing.T, store *agentjob.Store) {
	t.Helper()
	if err := store.SetStatus(tickJobID, agentjob.State{
		Status: agentjob.Waiting, WaitReason: agentjob.WaitChild,
	}); err != nil {
		t.Fatal(err)
	}
}

// finishChild ingests one child of the parent and sets it to the given
// terminal status.
func finishChild(t *testing.T, store *agentjob.Store, id, status, summary, errMsg string) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{
		ID: id, Title: "child " + id, Instructions: "do " + id,
		ParentID: tickJobID, Driver: "loop", Workspace: "/ws/" + id,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(id, agentjob.State{Status: status, Summary: summary, Error: errMsg}); err != nil {
		t.Fatal(err)
	}
}

// childNotes returns the parent's user messages that are child result
// notes (the "[child ..." notes).
func childNotes(t *testing.T, store *agentjob.Store, parentID string) []string {
	t.Helper()
	msgs, err := store.Messages(parentID)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		var text string
		if err := json.Unmarshal(m.Content, &text); err != nil {
			continue
		}
		if strings.HasPrefix(text, "[child ") {
			notes = append(notes, text)
		}
	}
	return notes
}

// TestChildResultOnce: a done child delivers exactly one result note to
// its waiting parent, and the parent wakes when its last child is
// terminal — a second sweep changes nothing.
func TestChildResultOnce(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng)
	finishChild(t, store, "child-1", agentjob.Done, "did the child thing", "")
	parkOnChild(t, store)
	if err := l.SweepChildren(); err != nil {
		t.Fatal(err)
	}
	notes := childNotes(t, store, tickJobID)
	if len(notes) != 1 {
		t.Fatalf("parent has %d child notes after the first sweep, want 1: %q", len(notes), notes)
	}
	want := "[child child-1 done] did the child thing Transcript: read_archive(\"child-1\", \"<query>\")"
	if notes[0] != want {
		t.Errorf("note = %q, want %q", notes[0], want)
	}
	// The last child is terminal: the parent is ready again, with no
	// wait reason.
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Errorf("parent is %q (wait_reason %q), want ready with no wait reason",
			j.Status, j.WaitReason)
	}
	// A second sweep delivers nothing new.
	if err := l.SweepChildren(); err != nil {
		t.Fatal(err)
	}
	if n := len(childNotes(t, store, tickJobID)); n != 1 {
		t.Errorf("parent has %d child notes after the second sweep, want 1", n)
	}
}

// TestChildFailedNote: a failed child's note carries its error.
func TestChildFailedNote(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng)
	finishChild(t, store, "child-1", agentjob.Failed, "", "the child command exploded")
	parkOnChild(t, store)
	if err := l.SweepChildren(); err != nil {
		t.Fatal(err)
	}
	notes := childNotes(t, store, tickJobID)
	if len(notes) != 1 {
		t.Fatalf("parent has %d child notes, want 1: %q", len(notes), notes)
	}
	if !strings.HasPrefix(notes[0], "[child child-1 failed] ") ||
		!strings.Contains(notes[0], "the child command exploded") {
		t.Errorf("note %q does not carry the child's error", notes[0])
	}
}

// TestChildStillOpen: with one done and one running child, the done
// child's note is delivered and the parent keeps waiting on its
// children — not ready, not resubmitted; a second sweep re-delivers
// nothing.
func TestChildStillOpen(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng)
	finishChild(t, store, "child-1", agentjob.Done, "first one done", "")
	if _, err := store.Ingest(agentjob.Spec{
		ID: "child-2", Title: "child child-2", Instructions: "do child-2",
		ParentID: tickJobID, Driver: "loop", Workspace: "/ws/child-2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("child-2", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	parkOnChild(t, store)
	if err := l.SweepChildren(); err != nil {
		t.Fatal(err)
	}
	notes := childNotes(t, store, tickJobID)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "[child child-1 done] ") {
		t.Fatalf("notes = %q, want exactly the done child's note", notes)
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
		t.Errorf("ready list has %d job(s), want 0 (open children keep the parent parked)", n)
	}
	// A second sweep re-delivers nothing: the "[child <id> " prefix
	// keeps the note at one per child.
	if err := l.SweepChildren(); err != nil {
		t.Fatal(err)
	}
	if n := len(childNotes(t, store, tickJobID)); n != 1 {
		t.Errorf("parent has %d child notes after the second sweep, want 1", n)
	}
}
