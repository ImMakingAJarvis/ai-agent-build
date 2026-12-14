// Card ELR-118 (M4.5c): until M5 the loop runtime and agent-run share
// one engine slot, so Step idles — claims nothing, starts no tick —
// while a live local job runs, and resumes when it is done. Ops that
// are already running keep going: their results still land through
// HandleOpDone, which the gate does not touch.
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

// startLocalJob puts a live "local" job in the store, the way agent-run
// claims it on slot 0: claimed, RanWith local, this process's PID.
func startLocalJob(t *testing.T, s *agentjob.Store, id string) {
	t.Helper()
	if _, err := s.Ingest(agentjob.Spec{ID: id, Title: id, Instructions: id}); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	if _, err := s.Claim(id, "round", "local", 0); err != nil {
		t.Fatalf("claim %s: %v", id, err)
	}
}

func TestStepIdlesWhileLocalJobRunning(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	// A local job holds slot 0.
	startLocalJob(t, store, "local1")

	// The ready list is non-empty, but Step must claim nothing and start
	// no tick.
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("step while a local job runs = %v, %v; want false, nil", ran, err)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Fatalf("job is %q while the local job runs, want ready (nothing claimed)", j.Status)
	}

	// The local job finishes: the same queued job ticks on the next step.
	if err := store.SetStatus("local1", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatalf("set done: %v", err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step after the local job finished = %v, %v; want a tick", ran, err)
	}
}

func TestStepResumesWhenLocalJobDone(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	startLocalJob(t, store, "local1")
	if err := store.SetStatus("local1", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatalf("set done: %v", err)
	}
	// Nothing queued yet: the first step claims, the second ticks — the
	// scheduler runs through as if the local job was never there.
	if ran, err := l.Step(context.Background()); err != nil || ran {
		t.Fatalf("first step = %v, %v; want the claim (false, nil)", ran, err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("second step = %v, %v; want the tick", ran, err)
	}
}

func TestOpDoneStillHandledWhileLocalRunning(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	// A loop job mid-tick, with one shell op in flight.
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{
			Role: "assistant",
			ToolCalls: []engine.ToolCall{
				{ID: "call_1", Name: "shell", Arguments: json.RawMessage(`{"cmd":"echo hi"}`)},
			},
		},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("start tick: %v, %v", ran, err)
	}
	// Now a local job takes the slot: the running op must still finish.
	startLocalJob(t, store, "local1")
	if err := l.HandleOpDone(tickJobID, "call_1", ops.Result{Status: agentjob.OpDone, Output: "hi"}); err != nil {
		t.Fatalf("HandleOpDone while a local job runs: %v", err)
	}
	op, err := store.GetOp(tickJobID, "call_1")
	if err != nil {
		t.Fatalf("get op: %v", err)
	}
	if op.Status != agentjob.OpDone {
		t.Fatalf("op is %q, want done", op.Status)
	}
	if j, _ := store.Get(tickJobID); j.Status != agentjob.Ready {
		t.Fatalf("job is %q after its op finished, want ready (result handled)", j.Status)
	}
}
