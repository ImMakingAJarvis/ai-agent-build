// preempt_test.go covers card M5.3e: a tick can be cancelled while it is
// in its model round. Preempt cancels the stream with cause ErrPreempted,
// the tick discards the partial reply (no message, no op, no token count,
// no runtime note), the slot goes back with the pre-tick token count, the
// job goes back to ready, and Step treats the preemption like a no-slot
// step — not an error, and the job stays first in the ready list.
package loop

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// blockEngine is a fake engine that, while blocked, returns from Chat a
// stream that yields two text chunks and then blocks until the context
// is done (card M5.3e) — a reply still streaming when Preempt lands.
// The scripted step is popped through the fake's own Chat, so the
// timeline and the slot token accounting are the fake's. Not blocked,
// Chat behaves like the plain fake.
type blockEngine struct {
	*fake.Engine
	mu    sync.Mutex
	block bool
}

// setBlock turns the blocking on or off between ticks.
func (b *blockEngine) setBlock(v bool) {
	b.mu.Lock()
	b.block = v
	b.mu.Unlock()
}

func (b *blockEngine) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	b.mu.Lock()
	block := b.block
	b.mu.Unlock()
	if !block {
		return b.Engine.Chat(ctx, req)
	}
	if _, err := b.Engine.Chat(ctx, req); err != nil {
		return nil, err
	}
	return &blockStream{ctx: ctx}, nil
}

// blockStream yields two text chunks and then blocks until the context
// is done, reporting its error (card M5.3e).
type blockStream struct {
	ctx context.Context
	n   int
}

func (s *blockStream) Recv() (engine.Chunk, error) {
	if s.n < 2 {
		s.n++
		return engine.Chunk{Text: "partial "}, nil
	}
	<-s.ctx.Done()
	return engine.Chunk{}, s.ctx.Err()
}

func (s *blockStream) Close() error { return nil }

// preemptedStep runs one Step in a goroutine and preempts its tick as
// soon as the tick is in its model round: it polls Preempt until the call
// that returns true — the one that cancels the stream — then waits for
// the Step to settle.
func preemptedStep(t *testing.T, l *Loop) (bool, error) {
	t.Helper()
	done := make(chan struct{})
	var (
		ran     bool
		stepErr error
	)
	go func() {
		ran, stepErr = l.Step(context.Background())
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !l.Preempt(tickJobID) {
		select {
		case <-done:
			t.Fatal("Step returned before its tick became preemptable")
		case <-time.After(time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the tick never became preemptable")
		}
	}
	<-done
	return ran, stepErr
}

// TestPreemptMidStream: a tick cancelled while its reply is streaming
// records nothing of the partial reply — no assistant message, no
// runtime note, no token count — the slot goes back with the pre-tick
// count, the job goes back to ready, and Step reports that nothing ran.
func TestPreemptMidStream(t *testing.T) {
	eng := fake.New(1)
	block := &blockEngine{Engine: eng}
	l, store, _ := newTickEnv(t, block)
	// The first tick is an empty reply: it checkpoints 910 tokens (900 +
	// 10) in the job and in the slot's warm cache. The second tick is
	// the one Preempt catches mid-stream.
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: ""}, PromptTokens: 900, OutputTokens: 10},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "partial reply text"}, PromptTokens: 100, OutputTokens: 20},
	)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	// Tick 1: the empty reply, checkpointed; the job comes back ready
	// and Step re-offers it.
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step 1 = %v, %v", ran, err)
	}
	msgs1, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	// Block the stream: tick 2 is the one Preempt catches mid-stream.
	block.setBlock(true)

	// Tick 2: blocked mid-stream, preempted.
	if ran, stepErr := preemptedStep(t, l); stepErr != nil || ran {
		t.Fatalf("step 2 = %v, %v, want (false, nil) — a preemption is not an error", ran, stepErr)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status = %q, want ready", j.Status)
	}
	if j.Tokens != 910 {
		t.Errorf("tokens = %d, want 910 (the pre-tick count)", j.Tokens)
	}
	// Nothing of the partial reply was recorded: no new assistant
	// message, no new [runtime] note.
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != len(msgs1) {
		t.Errorf("messages = %d after the preemption, want %d (nothing of the partial reply is recorded)", len(msgs), len(msgs1))
	}
	for _, m := range msgs {
		if strings.Contains(string(m.Content), "partial reply text") {
			t.Errorf("the partial reply leaked into the log: %q", m.Content)
		}
	}
	// The slot went back with the pre-tick count: evicting the warm
	// cache saves a snapshot, and a snapshot is saved only when the
	// released count reaches SnapshotMinTokens (900). A release with
	// the aborted round's 0 tokens would save nothing.
	if _, err := l.deps.Slots.Acquire(context.Background(), "other"); err != nil {
		t.Errorf("slot not released: Acquire(other) = %v", err)
	}
	saved := eng.Saved()
	if _, ok := saved[tickJobID+".bin"]; !ok {
		t.Errorf("eviction saved no snapshot (saved = %v): the slot did not go back with the pre-tick token count", saved)
	}
}

// TestPreemptNoTickReturnsFalse: Preempt on a job that has no tick in
// its model round — here, no tick at all — is false.
func TestPreemptNoTickReturnsFalse(t *testing.T) {
	eng := fake.New(1)
	l, _, _ := newTickEnv(t, eng)
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 10, OutputTokens: 10,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if l.Preempt(tickJobID) {
		t.Error("Preempt returned true for a job with no tick in its model round")
	}
}

// TestPreemptAfterAskReturnsFalse: a tick that is already past its model
// round — the tool-calls reply is checkpointed — cannot be preempted.
func TestPreemptAfterAskReturnsFalse(t *testing.T) {
	eng := fake.New(1)
	l, _, _ := newTickEnv(t, eng, captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}})
	eng.Script(tickInstructions, oneCallScript("call_1", "shell"))
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if l.Preempt(tickJobID) {
		t.Error("Preempt returned true for a tick already past ask")
	}
}

// TestPreemptedTickCounted: a preempted tick is counted under the
// "preempted" outcome of loopd_ticks_total.
func TestPreemptedTickCounted(t *testing.T) {
	eng := fake.New(1)
	block := &blockEngine{Engine: eng}
	block.setBlock(true)
	l, _, _ := newTickEnv(t, block)
	m, _ := NewMetrics()
	l.deps.Metrics = m
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "partial reply text"}, PromptTokens: 100, OutputTokens: 20},
	)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	if ran, stepErr := preemptedStep(t, l); stepErr != nil || ran {
		t.Fatalf("step = %v, %v, want (false, nil)", ran, stepErr)
	}
	if got := testutil.ToFloat64(m.TicksTotal.WithLabelValues(tickOutcomePreempted)); got != 1 {
		t.Errorf("ticks_total{outcome=preempted} = %v, want 1", got)
	}
}

// TestPreemptThenResubmit: after a preemption the job is still first in
// the ready list: the next Step runs it, and it reaches its normal
// outcome.
func TestPreemptThenResubmit(t *testing.T) {
	eng := fake.New(1)
	block := &blockEngine{Engine: eng}
	block.setBlock(true)
	l, store, _ := newTickEnv(t, block)
	eng.Script(tickInstructions,
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "partial reply text"}, PromptTokens: 100, OutputTokens: 20},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "all done"}, PromptTokens: 100, OutputTokens: 10},
	)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	// Tick 1: preempted mid-stream.
	if ran, stepErr := preemptedStep(t, l); stepErr != nil || ran {
		t.Fatalf("step 1 = %v, %v, want (false, nil)", ran, stepErr)
	}
	// The stream unblocks: the same job runs on to its normal end.
	block.setBlock(false)
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step 2 = %v, %v", ran, err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
}
