// The PreToolUse and Stop hooks of the tick (card ELR-132, M4.9c). The
// hooks are the real runtime/hooks runner (card ELR-131) driven by stub
// shell scripts in a temp dir; the loop is the same newTickEnv harness
// as the rest of the tick tests, with the runner wired into Deps.Hooks.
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
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/hooks"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// newHookEnv is newTickEnv with the given hook runner wired into the
// loop's Deps.
func newHookEnv(t *testing.T, eng engine.Engine, hk *hooks.Runner, tools ...ops.Tool) (*Loop, *agentjob.Store, *ops.Runner) {
	t.Helper()
	l, store, runner := newTickEnv(t, eng, tools...)
	l.deps.Hooks = hk
	return l, store, runner
}

// hookRunner writes a .claude/settings.json with one command under
// event (empty matcher: every tool / every fire) and returns a Runner
// that runs it from its temp dir, with env appended to the process
// environment.
func hookRunner(t *testing.T, event, cmd string, env ...string) *hooks.Runner {
	t.Helper()
	dir := t.TempDir()
	s := hooks.Settings{Hooks: map[string][]hooks.Group{event: {{
		Matcher: "",
		Hooks:   []hooks.Command{{Type: "command", Command: cmd}},
	}}}}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := hooks.LoadSettings(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	return &hooks.Runner{
		Settings:       st,
		Dir:            dir,
		Env:            append(os.Environ(), env...),
		DefaultTimeout: 10 * time.Second,
	}
}

// toolCallStep is one scripted engine step whose reply is a single
// tool call to the named tool with the given arguments.
func toolCallStep(id, name string, args string) fake.Step {
	return fake.Step{
		Reply: engine.Message{
			Role: "assistant",
			ToolCalls: []engine.ToolCall{
				{ID: id, Name: name, Arguments: json.RawMessage(args)},
			},
		},
		PromptTokens: 100, OutputTokens: 20,
	}
}

// TestPreToolUseBlockRecordsFailedOp: a PreToolUse hook that blocks
// stops the op before it starts — the op is recorded failed with the
// hook's reason as its result, it never runs, and the model is left a
// tool message to read on the next tick.
func TestPreToolUseBlockRecordsFailedOp(t *testing.T) {
	eng := fake.New(1)
	hk := hookRunner(t, "PreToolUse", `echo "no shell in this job" 1>&2; exit 2`)
	l, store, _ := newHookEnv(t, eng, hk, captureTool{name: "shell"})
	eng.Script(tickInstructions, toolCallStep("call_1", "shell", `{"cmd":"ls"}`))
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	jobOps, err := store.Ops(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobOps) != 1 {
		t.Fatalf("ops = %d, want 1", len(jobOps))
	}
	if jobOps[0].Status != agentjob.OpFailed {
		t.Errorf("op status = %q, want failed", jobOps[0].Status)
	}
	if jobOps[0].StartedAt != nil {
		t.Error("op has a started_at, want none (it never started)")
	}
	var res ops.Result
	if err := json.Unmarshal(jobOps[0].Result, &res); err != nil {
		t.Fatalf("op result = %s: %v", jobOps[0].Result, err)
	}
	if res.Status != agentjob.OpFailed || !strings.Contains(res.Error, "no shell in this job") {
		t.Errorf("op result = %+v, want failed with the hook's reason", res)
	}
	// The model sees the failure as a tool message on the next tick.
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 || msgs[len(msgs)-1].Role != "tool" {
		t.Fatalf("messages = %d, want a final tool message", len(msgs))
	}
	var tc toolContent
	if err := json.Unmarshal(msgs[len(msgs)-1].Content, &tc); err != nil {
		t.Fatalf("tool message = %s: %v", msgs[len(msgs)-1].Content, err)
	}
	if !strings.Contains(tc.Content, "no shell in this job") {
		t.Errorf("tool message = %q, want the hook's reason", tc.Content)
	}
	// The job goes back to ready for the next tick.
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready", j.Status)
	}
}

// TestPreToolUsePassStartsOp: a PreToolUse hook that passes lets the
// op start exactly as it would without hooks.
func TestPreToolUsePassStartsOp(t *testing.T) {
	got := make(chan ops.Call, 1)
	eng := fake.New(1)
	hk := hookRunner(t, "PreToolUse", `exit 0`)
	l, store, _ := newHookEnv(t, eng, hk, captureTool{
		name:  "shell",
		res:   ops.Result{Status: agentjob.OpDone, Output: "ok"},
		gotCh: got,
	})
	eng.Script(tickInstructions, toolCallStep("call_1", "shell", `{"cmd":"ls"}`))
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	select {
	case c := <-got:
		if c.OpID != "call_1" || c.Name != "shell" {
			t.Errorf("call = %+v, want call_1/shell", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the tool never received the call (the pass hook must not hold it)")
	}
	ops, err := store.Ops(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || ops[0].Status != agentjob.OpRunning || ops[0].StartedAt == nil {
		t.Errorf("ops = %+v, want one running op with a started_at", ops)
	}
}

// TestStopBlockContinuesTask: a Stop hook that blocks the finish step
// keeps the task going — the first tick does not finish it, and the
// tick after the hook lets through finishes it normally.
func TestStopBlockContinuesTask(t *testing.T) {
	eng := fake.New(1)
	dir := t.TempDir()
	// The stub blocks its first fire (no state file yet) and passes
	// after: the task can finish once the hook stops blocking.
	hk := hookRunner(t, "Stop",
		`if [ -f "$STOP_STATE" ]; then exit 0; fi; touch "$STOP_STATE"; echo "notes not written" 1>&2; exit 2`,
		"STOP_STATE="+filepath.Join(dir, "state"))
	l, store, _ := newHookEnv(t, eng, hk)
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "all done"}, PromptTokens: 100, OutputTokens: 10},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "all done, notes written"}, PromptTokens: 100, OutputTokens: 10},
	)
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Fatalf("after the Stop block the job is %q, want ready (it keeps going)", j.Status)
	}
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done, notes written" {
		t.Errorf("job is %q (summary %q), want done (summary %q)",
			j.Status, j.Summary, "all done, notes written")
	}
}

// TestStopBlockAppendsReasonAsUserMessage: the blocked finish leaves
// the model a user message carrying the hook's reason, prefixed so the
// loop can count its blocks.
func TestStopBlockAppendsReasonAsUserMessage(t *testing.T) {
	eng := fake.New(1)
	hk := hookRunner(t, "Stop", `echo "notes not written" 1>&2; exit 2`)
	l, store, _ := newHookEnv(t, eng, hk)
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "all done"}, PromptTokens: 100, OutputTokens: 10})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	last := msgs[len(msgs)-1]
	if last.Role != "user" {
		t.Fatalf("last message role = %q, want user", last.Role)
	}
	var note string
	if err := json.Unmarshal(last.Content, &note); err != nil {
		t.Fatalf("note content = %s: %v", last.Content, err)
	}
	if !strings.HasPrefix(note, stopBlockNotePrefix) {
		t.Errorf("note = %q, want the %q prefix", note, stopBlockNotePrefix)
	}
	if !strings.Contains(note, "notes not written") {
		t.Errorf("note = %q, want the hook's reason", note)
	}
}

// TestStopHookActiveFromSecondBlock: the Stop payload carries
// stop_hook_active — false on the first block, true from the second
// consecutive one on, the same field Claude Code sends.
func TestStopHookActiveFromSecondBlock(t *testing.T) {
	eng := fake.New(1)
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload")
	hk := hookRunner(t, "Stop",
		`cat >> "$STOP_PAYLOAD"; echo >> "$STOP_PAYLOAD"; echo "still blocked" 1>&2; exit 2`,
		"STOP_PAYLOAD="+payload)
	l, _, _ := newHookEnv(t, eng, hk)
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 100, OutputTokens: 10},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 100, OutputTokens: 10})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	b, err := os.ReadFile(payload)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("payload file has %d lines, want 2 (one per block): %q", len(lines), b)
	}
	type stopPayload struct {
		SessionID string `json:"session_id"`
		Active    bool   `json:"stop_hook_active"`
	}
	var p1, p2 stopPayload
	if err := json.Unmarshal([]byte(lines[0]), &p1); err != nil {
		t.Fatalf("payload 1 = %s: %v", lines[0], err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &p2); err != nil {
		t.Fatalf("payload 2 = %s: %v", lines[1], err)
	}
	if p1.SessionID != tickJobID || p1.Active {
		t.Errorf("payload 1 = %+v, want session %s and stop_hook_active false", p1, tickJobID)
	}
	if p2.SessionID != tickJobID || !p2.Active {
		t.Errorf("payload 2 = %+v, want session %s and stop_hook_active true", p2, tickJobID)
	}
}

// TestStopBlockedMaxTimesFailsTask: after MaxStopBlocks consecutive
// blocks the task is finished as failed with the hook's last reason —
// a hook that never lets go cannot loop it forever.
func TestStopBlockedMaxTimesFailsTask(t *testing.T) {
	eng := fake.New(1)
	hk := hookRunner(t, "Stop", `echo "never" 1>&2; exit 2`)
	l, store, _ := newHookEnv(t, eng, hk)
	l.deps.Config.MaxStopBlocks = 2
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 100, OutputTokens: 10},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 100, OutputTokens: 10})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Fatalf("after one block the job is %q, want ready", j.Status)
	}
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Failed {
		t.Fatalf("after %d blocks the job is %q, want failed", l.deps.Config.MaxStopBlocks, j.Status)
	}
	if !strings.Contains(j.Error, "2 times in a row") || !strings.Contains(j.Error, "never") {
		t.Errorf("job error = %q, want the block count and the hook's reason", j.Error)
	}
}

// TestNilHooksFinishesNormally: with no runner wired the finish step
// runs as before — the reply ends the job.
func TestNilHooksFinishesNormally(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng) // Deps.Hooks stays nil
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "all done"}, PromptTokens: 100, OutputTokens: 10})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
}

// TestStopPassFinishes: a Stop hook that passes does not hold the
// finish back.
func TestStopPassFinishes(t *testing.T) {
	eng := fake.New(1)
	hk := hookRunner(t, "Stop", `exit 0`)
	l, store, _ := newHookEnv(t, eng, hk)
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "all done"}, PromptTokens: 100, OutputTokens: 10})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
}

// TestMaxStopBlocksValidated: the config default is 5 and Validate
// rejects a value below 1.
func TestMaxStopBlocksValidated(t *testing.T) {
	if got := config.Default().MaxStopBlocks; got != 5 {
		t.Errorf("Default().MaxStopBlocks = %d, want 5", got)
	}
	c := config.Default()
	c.MaxStopBlocks = 0
	if err := c.Validate(); err == nil {
		t.Error("Validate() = nil with MaxStopBlocks 0, want an error")
	}
	c.MaxStopBlocks = 1
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v with MaxStopBlocks 1, want nil", err)
	}
}
