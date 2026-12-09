// loop_test.go covers the card m3-4c additions to the loop (card
// ELR-31): repeated op events are no-ops, a job with several tool calls
// comes back ready only when the last one finishes, the budgets fail a
// job instead of ticking it, a step with no free slot leaves the ready
// list untouched, and a big result is spilled to a file.
package loop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// oneCallScript is a first tick with one tool call to the named tool.
func oneCallScript(callID, tool string) fake.Step {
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

// TestHandleOpDoneTwiceIsNoop: a repeated op event changes nothing —
// no second tool message, no state change.
func TestHandleOpDoneTwiceIsNoop(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}})
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	res := ops.Result{Status: agentjob.OpDone, Output: "ok"}
	if err := l.HandleOpDone(tickJobID, "call_1", res); err != nil {
		t.Fatalf("first HandleOpDone: %v", err)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := store.Get(tickJobID)

	if err := l.HandleOpDone(tickJobID, "call_1", res); err != nil {
		t.Fatalf("second HandleOpDone: %v", err)
	}
	msgs2, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs2) != len(msgs) {
		t.Errorf("messages = %d after the repeat, want %d (a repeated event adds nothing)", len(msgs2), len(msgs))
	}
	second, _ := store.Get(tickJobID)
	if second.Status != first.Status {
		t.Errorf("status = %q after the repeat, want %q", second.Status, first.Status)
	}
	var toolMsgs int
	for _, m := range msgs2 {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != 1 {
		t.Errorf("tool messages = %d, want 1", toolMsgs)
	}
}

// TestTwoToolCallsWaitForBoth: a tick with two tool calls leaves the job
// waiting until the LAST result arrives; only then is it ready again and
// back in the ready list.
func TestTwoToolCallsWaitForBoth(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng,
		captureTool{name: "shell"}, captureTool{name: "grep"})
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{
			Role: "assistant",
			ToolCalls: []engine.ToolCall{
				{ID: "call_1", Name: "shell", Arguments: json.RawMessage(`{}`)},
				{ID: "call_2", Name: "grep", Arguments: json.RawMessage(`{}`)},
			},
		},
		PromptTokens: 100, OutputTokens: 20,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}

	// The first result: the other op is still running, the job stays
	// waiting and is not submitted.
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "a"}); err != nil {
		t.Fatal(err)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Waiting {
		t.Fatalf("after the first result the job is %q, want waiting", j.Status)
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs after the first result, want 0", n)
	}

	// The second result: every op is done — ready, and submitted.
	if err := l.HandleOpDone(tickJobID, "call_2", ops.Result{Status: agentjob.OpDone, Output: "b"}); err != nil {
		t.Fatal(err)
	}
	j, _ := store.Get(tickJobID)
	if j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Errorf("job is %q (wait_reason %q), want ready with no wait reason", j.Status, j.WaitReason)
	}
	l.mu.Lock()
	ready := append([]string(nil), l.ready...)
	l.mu.Unlock()
	if len(ready) != 1 || ready[0] != tickJobID {
		t.Errorf("ready list = %v, want [%s]", ready, tickJobID)
	}
}

// TestBudgetFailsJob: a job at or over the token budget is failed with
// the budget error and removed from the ready list; the model is not
// asked again.
func TestBudgetFailsJob(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}})
	l.deps.Config.MaxTaskTokens = 100
	eng.Script(tickInstructions,
		oneCallScript("call_1", "shell"), // leaves the job at 120 tokens
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "late"}, PromptTokens: 100, OutputTokens: 10},
	)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 1 = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "ok"}); err != nil {
		t.Fatal(err)
	}

	// The token count is over the budget: the job is failed, not ticked.
	ran, err := l.Step(ctx)
	if err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if !ran {
		t.Error("step 2: the over-budget job was not processed")
	}
	j, _ := store.Get(tickJobID)
	if j.Status != agentjob.Failed {
		t.Errorf("job is %q, want failed", j.Status)
	}
	if j.Error != "budget: tick or token limit reached" {
		t.Errorf("error = %q, want the budget error", j.Error)
	}
	l.mu.Lock()
	n := len(l.ready)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("ready list has %d jobs, want 0", n)
	}
	if uses := eng.Timeline(); len(uses) != 1 {
		t.Errorf("timeline has %d chats, want 1 (the budget check runs before the model)", len(uses))
	}
}

// TestStepNoSlot: with every slot taken, Step runs nothing and leaves
// the job first in the ready list.
func TestStepNoSlot(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng)
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "x"},
		PromptTokens: 10, OutputTokens: 10,
	})
	lease, err := l.deps.Slots.Acquire(context.Background(), "busy")
	if err != nil {
		t.Fatalf("holding the only slot: %v", err)
	}
	defer l.deps.Slots.Release(lease, 0)

	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	ran, err := l.Step(context.Background())
	if err != nil {
		t.Fatalf("step: %v", err)
	}
	if ran {
		t.Error("step ran with no slot free")
	}
	l.mu.Lock()
	var first string
	n := len(l.ready)
	if n > 0 {
		first = l.ready[0]
	}
	l.mu.Unlock()
	if n != 1 || first != tickJobID {
		t.Errorf("ready list = %d jobs (first %q), want [%s]", n, first, tickJobID)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready", j.Status)
	}
	if uses := eng.Timeline(); len(uses) != 0 {
		t.Errorf("timeline has %d chats, want 0", len(uses))
	}
}

// TestBigOutputIsSpilled: a 100 KB result never enters the tool message
// whole — the message stays under 12 KB and the full text is in the
// .full file.
func TestBigOutputIsSpilled(t *testing.T) {
	lines := make([]string, 0, 5000)
	for i := 0; i < 5000; i++ {
		lines = append(lines, "line of output " + strings.Repeat("x", 10))
	}
	big := strings.Join(lines, "\n")
	if len(big) < 100*1024 {
		t.Fatalf("test output is %d bytes, want at least 100 KB", len(big))
	}

	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: big}); err != nil {
		t.Fatal(err)
	}

	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	var tc toolContent
	found := false
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		if err := json.Unmarshal(msgs[i].Content, &tc); err != nil {
			t.Fatalf("tool message content %s: %v", msgs[i].Content, err)
		}
		found = true
		break
	}
	if !found {
		t.Fatal("no tool message in the log")
	}
	if tc.ToolCallID != "call_1" {
		t.Errorf("tool_call_id = %q, want call_1", tc.ToolCallID)
	}
	if len(tc.Content) >= 12*1024 {
		t.Errorf("the tool message is %d bytes, want under 12 KB", len(tc.Content))
	}

	full, err := os.ReadFile(filepath.Join(store.JobDir(tickJobID), "ops", "call_1.full"))
	if err != nil {
		t.Fatalf("the .full file is missing: %v", err)
	}
	if string(full) != big {
		t.Errorf("the .full file is %d bytes, want the full %d-byte output", len(full), len(big))
	}
}

// TestToolOutputIsRedacted: a token in the tool output is replaced by
// "[redacted]" in the tool message and the .full file — neither keeps
// the token (card ELR-91).
func TestToolOutputIsRedacted(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36) // a made-up token
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	l.deps.Redact = redact.New(nil).Apply
	l.deps.Config.SpillBytes = 10 // tiny, so the output always spills
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "token " + token}); err != nil {
		t.Fatal(err)
	}

	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	var tc toolContent
	found := false
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		if err := json.Unmarshal(msgs[i].Content, &tc); err != nil {
			t.Fatalf("tool message content %s: %v", msgs[i].Content, err)
		}
		found = true
		break
	}
	if !found {
		t.Fatal("no tool message in the log")
	}
	if strings.Contains(tc.Content, token) {
		t.Errorf("the tool message keeps the token")
	}
	if !strings.Contains(tc.Content, "[redacted]") {
		t.Errorf("the tool message has no [redacted]: %q", tc.Content)
	}

	full, err := os.ReadFile(filepath.Join(store.JobDir(tickJobID), "ops", "call_1.full"))
	if err != nil {
		t.Fatalf("the .full file is missing: %v", err)
	}
	if strings.Contains(string(full), token) {
		t.Errorf("the .full file keeps the token")
	}
	if !strings.Contains(string(full), "[redacted]") {
		t.Errorf("the .full file has no [redacted]")
	}
}

// pubRec captures the calls a test makes to Deps.Publish (card m9-2a).
type pubRec struct {
	mu     sync.Mutex
	events []pubEvent
}

type pubEvent struct {
	jobID string
	typ   string
	data  map[string]string
}

func (p *pubRec) Publish(jobID, typ string, data map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, pubEvent{jobID, typ, data})
}

func (p *pubRec) all() []pubEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]pubEvent(nil), p.events...)
}

// newAcceptEnv is newTickEnv's environment with an acceptance command in
// the spec, so a final answer settles through the accept op — the
// loop's Done finish point (card m9-2a).
func newAcceptEnv(t *testing.T, eng engine.Engine, tools ...ops.Tool) (*Loop, *agentjob.Store, *ops.Runner) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: tickJobID, Title: "tick job", Instructions: tickInstructions,
		Driver: "loop", Workspace: "/ws/" + tickJobID, Acceptance: []string{"true"},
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
		Store: store, Config: cfg, Now: time.Now,
	})
	return l, store, runner
}

// TestTaskSubmittedAndDoneEvents: a submit publishes task.submitted with
// no data, and a pass through the accept op publishes task.done with the
// status and the last assistant text as summary (card m9-2a).
func TestTaskSubmittedAndDoneEvents(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newAcceptEnv(t, eng, captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}})
	rec := &pubRec{}
	l.deps.Publish = rec.Publish
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "accept-1", ops.Result{Status: agentjob.OpDone, Output: "ok"}); err != nil {
		t.Fatalf("HandleOpDone: %v", err)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Done {
		t.Fatalf("job is %q, want done", j.Status)
	}
	events := rec.all()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want task.submitted then task.done", events)
	}
	if events[0].typ != queue.EvTaskSubmitted || events[0].jobID != tickJobID || events[0].data != nil {
		t.Errorf("first event = %+v, want task.submitted with no data", events[0])
	}
	if events[1].typ != queue.EvTaskDone || events[1].jobID != tickJobID {
		t.Fatalf("second event = %+v, want task.done", events[1])
	}
	if events[1].data["status"] != agentjob.Done || events[1].data["summary"] != "all done" {
		t.Errorf("task.done payload = %v, want status %q and summary %q", events[1].data, agentjob.Done, "all done")
	}
}

// TestTaskFailedEvent: a job the budget fails publishes task.done with
// status failed and the job's title as summary — the log's last
// assistant message is a tool call with no text (card m9-2a).
func TestTaskFailedEvent(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}})
	l.deps.Config.MaxTaskTokens = 100
	rec := &pubRec{}
	l.deps.Publish = rec.Publish
	eng.Script(tickInstructions,
		oneCallScript("call_1", "shell"), // leaves the job at 120 tokens
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "late"}, PromptTokens: 100, OutputTokens: 10},
	)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 1 = %v, %v", ran, err)
	}
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "ok"}); err != nil {
		t.Fatal(err)
	}
	// Over the token budget: the job is failed, not ticked.
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 2 = %v, %v", ran, err)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Failed {
		t.Fatalf("job is %q, want failed", j.Status)
	}
	events := rec.all()
	if len(events) < 2 {
		t.Fatalf("events = %+v, want at least task.submitted and task.done", events)
	}
	if events[0].typ != queue.EvTaskSubmitted || events[0].jobID != tickJobID || events[0].data != nil {
		t.Errorf("first event = %+v, want task.submitted with no data", events[0])
	}
	last := events[len(events)-1]
	if last.typ != queue.EvTaskDone || last.jobID != tickJobID {
		t.Fatalf("last event = %+v, want task.done", last)
	}
	if last.data["status"] != agentjob.Failed || last.data["summary"] != "tick job" {
		t.Errorf("task.done payload = %v, want status %q and summary %q", last.data, agentjob.Failed, "tick job")
	}
	var doneCount int
	for _, e := range events {
		if e.typ == queue.EvTaskDone {
			doneCount++
		}
	}
	if doneCount != 1 {
		t.Errorf("task.done events = %d, want 1", doneCount)
	}
}
