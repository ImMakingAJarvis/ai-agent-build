// capwindow_test.go proves card m6-4f: a task's capability op — a Long
// tool call that runs in the loop's process, outside the model —
// survives the swap window. The op is running when the window opens,
// the model suspends and resumes around it (the M6.2 Suspend/Resume
// path, the same call jarvis-swap out/in drives), the suspend leaves
// the op's waiter registered and the op's context uncancelled, the
// Result is delivered through the loop's router after the model is
// back, and the task continues with the artifact paths in its tool
// message. No production change was needed: Suspend touches only the
// model's marker, the ready list, the slots and the tick — never the
// ops Runner.
package loop

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
)

// capPub is the fake Publish the capability tool gets (card m6-4f): it
// records the envelopes instead of touching a broker.
type capPub struct {
	mu   sync.Mutex
	msgs []queue.Message
}

func (p *capPub) publish(ctx context.Context, capability string, m queue.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.msgs = append(p.msgs, m)
	return nil
}

func (p *capPub) messages() []queue.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]queue.Message, len(p.msgs))
	copy(out, p.msgs)
	return out
}

// capWaiterRegistered reports whether the loop's router still holds a
// waiter for (jobID, opID) — the registration the capability tool made
// through its Wait (the loop's AttachCapResult, as loopd wires it).
func capWaiterRegistered(l *Loop, jobID, opID string) bool {
	l.capMu.Lock()
	defer l.capMu.Unlock()
	_, ok := l.capWaiters[capKey(jobID, opID)]
	return ok
}

// TestCapabilityOpSurvivesSwapWindow (card m6-4f): a capability op is
// running when the model suspends; the suspend leaves the op and its
// waiter untouched, the Result arrives through the router after the
// resume, and the task's next model call reads the artifact paths.
func TestCapabilityOpSurvivesSwapWindow(t *testing.T) {
	eng := fake.New(1)
	rec := &recEngine{Engine: eng}
	pub := &capPub{}
	capTool := &tools.CapabilityTool{
		Publish:       pub.publish,
		ArtifactsRoot: t.TempDir(),
	}
	l, store, runner := newSuspendEnv(t, rec, capTool)
	// Wait is the loop's own router (the loopd wiring, card m6-4d): it
	// registers the per-op waiter and delivers nothing until the router
	// delivers — there is no worker in this test, so nothing arrives
	// until the test itself delivers the Result below.
	capTool.Wait = l.AttachCapResult
	runner.OnDone = func(jobID, opID string, res ops.Result) {
		if err := l.HandleOpDone(jobID, opID, res); err != nil {
			t.Errorf("HandleOpDone(%s, %s): %v", jobID, opID, err)
		}
	}
	eng.Script(tickInstructions,
		fake.Step{
			Reply: engine.Message{
				Role: "assistant",
				ToolCalls: []engine.ToolCall{{
					ID: "call_cap", Name: "capability",
					Arguments: json.RawMessage(`{"capability":"image.generate","input":{"prompt":"a cat"}}`),
				}},
			},
			PromptTokens: 100, OutputTokens: 20,
		},
		fake.Step{
			Reply:        engine.Message{Role: "assistant", Content: "rendered, done"},
			PromptTokens: 100, OutputTokens: 10,
		},
	)
	ctx := context.Background()
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	// Tick 1: the model asks for the capability; the op starts in the
	// Runner and blocks on its waiter.
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("tick 1 = %v, %v, want a tick", ran, err)
	}
	waitFor(t, "the capability op to register its waiter", func() bool {
		return capWaiterRegistered(l, tickJobID, "call_cap")
	})
	if got := runner.Running(); len(got) != 1 || got[0] != "call_cap" {
		t.Fatalf("Runner.Running = %v, want [call_cap]", got)
	}
	if !capWaiterRegistered(l, tickJobID, "call_cap") {
		t.Fatal("no waiter registered for the capability op")
	}
	msgs := pub.messages()
	if len(msgs) != 1 || msgs[0].Capability != "image.generate" ||
		msgs[0].CorrelationID != "call_cap" ||
		msgs[0].ReplyTo != queue.TaskReplyQueue(tickJobID) {
		t.Fatalf("published envelopes = %+v, want one image.generate envelope for call_cap on the task's reply queue", msgs)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Fatalf("after tick 1 the job is %q (wait %q), want waiting (%s)",
			j.Status, j.WaitReason, agentjob.WaitOperation)
	}

	// The swap window opens: the model suspends (M6.2's jarvis-swap out
	// path — the loop's Suspend), the engine is about to die. The job
	// waits on its op, so the park leaves it; the op lives outside the
	// model call, so the suspend must not touch it.
	if _, err := l.Suspend(ctx, 0); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if !store.ModelSuspended("brain") {
		t.Fatal("the model marker is not set after Suspend")
	}
	// A cancelled op context would surface at once: the tool's wait
	// would take ctx.Done, the op would finish cancelled and its waiter
	// would be cancelled with it. Give that a moment to show up.
	time.Sleep(50 * time.Millisecond)
	if got := runner.Running(); len(got) != 1 || got[0] != "call_cap" {
		t.Fatalf("Runner.Running after Suspend = %v, want [call_cap] — the suspend cancelled the op's context", got)
	}
	if !capWaiterRegistered(l, tickJobID, "call_cap") {
		t.Fatal("the capability waiter is gone after Suspend — the suspend cancelled the op")
	}
	op, err := store.GetOp(tickJobID, "call_cap")
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != agentjob.OpRunning {
		t.Fatalf("op status after Suspend = %q, want %q", op.Status, agentjob.OpRunning)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Fatalf("after Suspend the job is %q (wait %q), want still waiting (%s) — the park leaves a job that waits on an op",
			j.Status, j.WaitReason, agentjob.WaitOperation)
	}

	// The model comes back: the marker clears. The job still waits on
	// its op — the sweep releases only what waits on the model.
	if _, err := l.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if store.ModelSuspended("brain") {
		t.Fatal("the model marker is still set after Resume")
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitOperation {
		t.Fatalf("after Resume the job is %q (wait %q), want still waiting (%s) — its op is still open",
			j.Status, j.WaitReason, agentjob.WaitOperation)
	}

	// The Result arrives after the brain is back, the way the
	// taskreplies consumer would deliver it: through the router, by
	// correlation id.
	errc := make(chan error, 1)
	go func() {
		errc <- l.deliverCapResults(tickJobID, queue.Result{
			CorrelationID: "call_cap",
			Status:        queue.ResultOK,
			Summary:       "rendered",
			Artifacts:     []string{"/a.png"},
			Worker:        "image.generate@gpu/fake",
		})
	}()
	waitFor(t, "the op to finish and the job to be ready", func() bool {
		j, err := store.Get(tickJobID)
		if err != nil || j.Status != agentjob.Ready {
			return false
		}
		op, err := store.GetOp(tickJobID, "call_cap")
		return err == nil && op.Finished()
	})
	if err := <-errc; err != nil {
		t.Fatalf("delivery through the router: %v", err)
	}

	// The op finished done and HandleOpDone ran: the tool message in
	// the log carries the artifact paths.
	op, err = store.GetOp(tickJobID, "call_cap")
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != agentjob.OpDone {
		t.Fatalf("op status = %q, want %q", op.Status, agentjob.OpDone)
	}
	log, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	var toolMsgs []string
	for _, m := range log {
		if m.Role != "tool" {
			continue
		}
		var tc toolContent
		if err := json.Unmarshal(m.Content, &tc); err != nil {
			t.Fatalf("tool message content %s: %v", m.Content, err)
		}
		toolMsgs = append(toolMsgs, tc.Content)
	}
	if len(toolMsgs) != 1 || !strings.Contains(toolMsgs[0], "/a.png") {
		t.Fatalf("tool messages = %v, want one containing /a.png", toolMsgs)
	}

	// The task is ready and submitted — its model context intact: the
	// next tick runs under the resumed model and the model call itself
	// carries the tool message with the artifact paths.
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready || j.WaitReason != "" {
		t.Fatalf("job is %q (wait %q), want ready with no wait reason", j.Status, j.WaitReason)
	}
	l.mu.Lock()
	ready := append([]string(nil), l.ready...)
	l.mu.Unlock()
	if len(ready) != 1 || ready[0] != tickJobID {
		t.Fatalf("ready list = %v, want [%s]", ready, tickJobID)
	}
	if _, err := l.Step(ctx); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	reqs := rec.requests()
	if len(reqs) != 2 {
		t.Fatalf("the engine saw %d chat request(s), want 2", len(reqs))
	}
	found := false
	for _, m := range reqs[1].Messages {
		if m.Role == "tool" && strings.Contains(m.Content, "/a.png") {
			found = true
			break
		}
	}
	if !found {
		t.Error("the second model call carries no tool message with /a.png")
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Done {
		t.Errorf("job is %q after tick 2, want done", j.Status)
	}
}
