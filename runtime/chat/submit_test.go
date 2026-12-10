// Tests for the submit_task tool and the tool-call loop inside Send
// (ELR-1, M9.7, card m9-7c). A fake SubmitFunc records the TaskRequests
// the tool creates; the scripted fake engine plays one turn per step, so
// a turn whose first reply tool-calls and whose second reply is plain
// text runs exactly the loop the card describes.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// --- stubs ----------------------------------------------------------------

// recSubmit is the fake SubmitFunc: it records every TaskRequest and
// returns a sequential task id (or one fixed error for all calls). The
// tests run it on one goroutine, so it needs no lock.
type recSubmit struct {
	reqs  []api.TaskRequest
	err   error
	calls int
}

func (r *recSubmit) fn() SubmitFunc {
	return func(req api.TaskRequest) (string, error) {
		r.reqs = append(r.reqs, req)
		r.calls++
		if r.err != nil {
			return "", r.err
		}
		return fmt.Sprintf("task-%d", r.calls), nil
	}
}

// newSubmitTest builds a Chat wired with st over a fake engine and the
// real slot manager (the same shape chat_test.go's newTest uses).
func newSubmitTest(t *testing.T, st *SubmitTask) (*Chat, *recEngine) {
	t.Helper()
	fe := fake.New(2)
	rec := &recEngine{Engine: fe}
	mgr := slot.New(slot.Config{Slots: []int{0, 1}}, fe, newMemJobs())
	c := New(Deps{
		Engine:   rec,
		Slots:    mgr,
		Redactor: redact.New(nil),
	}, WithSubmit(st))
	return c, rec
}

// toolCallMsg is an assistant reply carrying one submit_task call.
func toolCallMsg(id, args string) engine.Message {
	return engine.Message{
		Role: "assistant",
		ToolCalls: []engine.ToolCall{{
			ID:        id,
			Name:      toolNameSubmit,
			Arguments: json.RawMessage(args),
		}},
	}
}

// --- tests ----------------------------------------------------------------

// TestCallPassesFieldsThrough: title, instructions, acceptance and
// depends_on land in the TaskRequest, and the new task's id is returned.
func TestCallPassesFieldsThrough(t *testing.T) {
	rs := &recSubmit{}
	st := NewSubmitTask(rs.fn())

	args := `{"title":"Card one","instructions":"Do the thing","acceptance":["check a","check b"],"depends_on":["task-1"]}`
	id, err := st.Call(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if id != "task-1" {
		t.Errorf("Call returned id %q, want task-1", id)
	}
	if len(rs.reqs) != 1 {
		t.Fatalf("submit got %d requests, want 1", len(rs.reqs))
	}
	got := rs.reqs[0]
	if got.Title != "Card one" || got.Instructions != "Do the thing" {
		t.Errorf("TaskRequest = %+v, want the card's title and instructions", got)
	}
	if len(got.Acceptance) != 2 || got.Acceptance[0] != "check a" || got.Acceptance[1] != "check b" {
		t.Errorf("Acceptance = %v, want [check a, check b]", got.Acceptance)
	}
	if len(got.DependsOn) != 1 || got.DependsOn[0] != "task-1" {
		t.Errorf("DependsOn = %v, want [task-1]", got.DependsOn)
	}
}

// TestCallRejectsEmptyTitle: an empty (or whitespace-only) title or
// instructions is rejected before the submit runs.
func TestCallRejectsEmptyTitle(t *testing.T) {
	rs := &recSubmit{}
	st := NewSubmitTask(rs.fn())

	for _, args := range []string{
		`{"title":"","instructions":"do"}`,
		`{"title":"   ","instructions":"do"}`,
		`{"title":"t","instructions":""}`,
		`{"title":"t","instructions":"   "}`,
	} {
		if _, err := st.Call(context.Background(), json.RawMessage(args)); err == nil {
			t.Errorf("Call(%s) returned no error", args)
		}
	}
	if rs.calls != 0 {
		t.Errorf("submit ran %d times despite the empty fields, want 0", rs.calls)
	}
}

// TestCallConflictSurfaces: a branch conflict (api.ErrConflict) comes
// back as an error the model can read — it still wraps ErrConflict and
// mentions the conflict.
func TestCallConflictSurfaces(t *testing.T) {
	rs := &recSubmit{err: fmt.Errorf("%w: branch loop/7 is used by live job task-9", api.ErrConflict)}
	st := NewSubmitTask(rs.fn())

	_, err := st.Call(context.Background(), json.RawMessage(`{"title":"t","instructions":"i"}`))
	if err == nil {
		t.Fatal("Call on a conflicting branch returned no error")
	}
	if !errors.Is(err, api.ErrConflict) {
		t.Errorf("error %v does not wrap api.ErrConflict", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "conflict") {
		t.Errorf("error %q does not mention the conflict", err)
	}
}

// TestTurnExecutesToolAndContinues: turn 1 replies with a submit_task
// call, turn 2 is plain text — Send executes the tool once (the task is
// created through the SubmitFunc), returns the final text and the
// TaskRef, and the second engine call carries the assistant tool-call
// message and the tool result in its history.
func TestTurnExecutesToolAndContinues(t *testing.T) {
	rs := &recSubmit{}
	st := NewSubmitTask(rs.fn())
	c, rec := newSubmitTest(t, st)

	id, err := c.Start(context.Background())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	c.SetTools(id, []engine.ToolSpec{st.Spec()})
	rec.Engine.Script("split this plan",
		fake.Step{Reply: toolCallMsg("call-1", `{"title":"Card one","instructions":"Do it"}`)},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "created task-1"}},
	)

	reply, refs, err := c.Send(context.Background(), id, "split this plan")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if reply.Content != "created task-1" {
		t.Errorf("reply = %q, want the second turn's text", reply.Content)
	}
	if len(reply.ToolCalls) != 0 {
		t.Errorf("reply carries %d tool calls, want 0", len(reply.ToolCalls))
	}
	if len(rs.reqs) != 1 || rs.reqs[0].Title != "Card one" {
		t.Errorf("submit got %+v, want one request for Card one", rs.reqs)
	}
	if len(refs) != 1 || refs[0].ID != "task-1" || refs[0].Title != "Card one" {
		t.Errorf("refs = %+v, want [{task-1 Card one}]", refs)
	}

	reqs := rec.recorded()
	if len(reqs) != 2 {
		t.Fatalf("%d engine calls, want 2 (tool call then final answer)", len(reqs))
	}
	msgs := reqs[1].Messages
	// The built-in system message leads (m9-7e): [system, user,
	// assistant-call, tool].
	if len(msgs) != 4 {
		t.Fatalf("second request has %d messages, want [system, user, assistant-call, tool]", len(msgs))
	}
	if len(msgs[2].ToolCalls) != 1 || msgs[2].ToolCalls[0].ID != "call-1" {
		t.Errorf("third message = %+v, want the assistant tool-call message", msgs[2])
	}
	if msgs[3].Role != "tool" || msgs[3].ToolCallID != "call-1" || msgs[3].Content != "task-1" {
		t.Errorf("fourth message = %+v, want the tool result task-1", msgs[3])
	}
	// History: user, assistant call, tool result, final assistant.
	if n := c.List()[0].Messages; n != 4 {
		t.Errorf("history = %d messages, want 4", n)
	}
}

// TestTurnBoundedIterations: an engine that always tool-calls stops at
// the guard — maxToolRounds+1 engine calls, maxToolRounds tasks created,
// and the reply carries the note.
func TestTurnBoundedIterations(t *testing.T) {
	rs := &recSubmit{}
	st := NewSubmitTask(rs.fn())
	c, rec := newSubmitTest(t, st)

	id, err := c.Start(context.Background())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	c.SetTools(id, []engine.ToolSpec{st.Spec()})
	steps := make([]fake.Step, maxToolRounds+4)
	for i := range steps {
		steps[i] = fake.Step{Reply: toolCallMsg(fmt.Sprintf("call-%d", i), `{"title":"t","instructions":"i"}`)}
	}
	rec.Engine.Script("loop forever", steps...)

	reply, refs, err := c.Send(context.Background(), id, "loop forever")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if n := len(rec.recorded()); n != maxToolRounds+1 {
		t.Errorf("%d engine calls, want %d (the guard)", n, maxToolRounds+1)
	}
	if rs.calls != maxToolRounds {
		t.Errorf("submit ran %d times, want %d", rs.calls, maxToolRounds)
	}
	if len(refs) != maxToolRounds {
		t.Errorf("refs = %d, want %d", len(refs), maxToolRounds)
	}
	if !strings.Contains(reply.Content, "note") {
		t.Errorf("reply %q carries no guard note", reply.Content)
	}
}
