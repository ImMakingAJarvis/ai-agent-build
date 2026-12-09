// chat_preempt_test.go covers card m5-5e: when every slot is busy, a
// waiting chat takes a slot back from a running build tick — the tick is
// cancelled mid-round through Loop.Preempt, the swap is recorded in the
// loop's budget, the 'chat.preempt' event is published, the preempted
// build goes back to ready and resumes on its own. The rules are
// sched.Preempt's: the priority gap (a chat never takes a voice or chat
// tick), the minimum run (injected clock), and zero Params meaning
// "never preempt".
package loop

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// setPreemptParams installs the preemption rules the m5-5e tests use: the
// loop's own config (so the priorities, the gap and the reservation are
// the defaults) with the minimum run shortened so a stepClock a few ms
// deep already clears it. minRunMs is the test's knob.
func setPreemptParams(t *testing.T, l *Loop, minRunMs int) {
	t.Helper()
	p := sched.FromConfig(l.deps.Config)
	p.MinRunMs = minRunMs
	l.deps.Params = p
}

// tickBlocker is a fake engine that, while blocked, blocks ONLY the build
// tick's conversation — the one keyed on tickInstructions — mid-stream
// (blockStream) and lets every other conversation, the chat's, through to
// the fake, so a chat that preempts a tick still streams its reply. The
// scripted step is always popped through the fake's own Chat, so the
// timeline is the fake's. Not blocked, every conversation goes through.
type tickBlocker struct {
	*fake.Engine
	mu    sync.Mutex
	block bool
}

func (b *tickBlocker) setBlock(v bool) {
	b.mu.Lock()
	b.block = v
	b.mu.Unlock()
}

func (b *tickBlocker) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	b.mu.Lock()
	block := b.block
	b.mu.Unlock()
	s, err := b.Engine.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	if !block {
		return s, nil
	}
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		if m.Content == tickInstructions {
			return &blockStream{ctx: ctx}, nil
		}
		break
	}
	return s, nil
}

// startBlockedBuild runs one Step in a goroutine against a blocked build
// tick of tickJobID and waits until the tick is in its model round
// (registered in l.ticking, holding slot 0). It returns the channel that
// closes when the Step returns — after the tick is preempted or
// unblocked.
func startBlockedBuild(t *testing.T, l *Loop, eng *tickBlocker) <-chan struct{} {
	t.Helper()
	eng.setBlock(true)
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "partial reply"},
		PromptTokens: 100, OutputTokens: 20,
	})
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = l.Step(context.Background())
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		l.preemptMu.Lock()
		_, in := l.ticking[tickJobID]
		l.preemptMu.Unlock()
		if in {
			return done
		}
		select {
		case <-done:
			t.Fatal("the build tick ended before it became preemptable")
		case <-time.After(time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the build tick never became preemptable")
		}
	}
}

// TestChatPreemptsBuild: with both slots busy, the chat takes slot 0 back
// from the blocked build tick, reports it in ChatResult, and the build
// job is rolled back to ready.
func TestChatPreemptsBuild(t *testing.T) {
	eng := fake.New(2)
	block := &tickBlocker{Engine: eng}
	l, store, _ := newChatEnv(t, block)
	clk := &stepClock{now: time.Unix(0, 0), step: time.Millisecond}
	l.deps.Now = clk.Now
	setPreemptParams(t, l, 5)
	// The config and poll values are set before the build starts: the
	// tick reads the loop's config while it runs (the compaction check),
	// so a write after startBlockedBuild would race it.
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	done := startBlockedBuild(t, l, block)
	// Slot 1 is held by a second blocked build: every slot is busy.
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hi"},
		PromptTokens: 10, OutputTokens: 5,
	})
	res, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if err != nil {
		t.Fatalf("Chat = %v, want the reply (the chat preempts the build tick)", err)
	}
	if res.Preempted != tickJobID {
		t.Errorf("Preempted = %q, want %q", res.Preempted, tickJobID)
	}
	if res.Slot != 0 {
		t.Errorf("the chat ran in slot %d, want 0 (the preempted build's slot)", res.Slot)
	}
	if res.Waited <= 0 {
		t.Errorf("Waited = %v, want > 0 (the chat waited for the slot to free)", res.Waited)
	}
	// The preempted tick rolled back: the job is ready again and the
	// Step that ran it has returned.
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("the build job is %q, want ready (a preemption rolls the tick back)", j.Status)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the preempted Step never returned")
	}
}

// TestChatPreemptRespectsMinRun: a tick younger than MinRunMs is not
// eligible to be taken back — with the injected clock the build tick is
// never old enough during the chat's whole wait, so the chat gives up
// and nothing is touched.
func TestChatPreemptRespectsMinRun(t *testing.T) {
	eng := fake.New(2)
	block := &tickBlocker{Engine: eng}
	l, _, _ := newChatEnv(t, block)
	clk := &stepClock{now: time.Unix(0, 0), step: time.Millisecond}
	l.deps.Now = clk.Now
	// The minimum run (100 fake ms) outlives the chat's whole wait
	// (20 fake ms).
	setPreemptParams(t, l, 100)
	// The config and poll values are set before the build starts: the
	// tick reads the loop's config while it runs (the compaction check),
	// so a write after startBlockedBuild would race it.
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	done := startBlockedBuild(t, l, block)
	defer func() {
		// Unblock the tick so the test ends with no running Step.
		if !l.Preempt(tickJobID) {
			t.Error("the build tick was no longer preemptable after the chat gave up")
		}
		<-done
	}()
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	_, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if !errors.Is(err, ErrChatBusy) {
		t.Fatalf("Chat = %v, want ErrChatBusy (no tick has run MinRunMs yet)", err)
	}
	// Nothing was taken: the tick keeps its slot and its registration,
	// and no swap was recorded.
	l.preemptMu.Lock()
	_, in := l.ticking[tickJobID]
	swaps := l.swaps
	l.preemptMu.Unlock()
	if !in {
		t.Error("the build tick was unregistered although it was never preempted")
	}
	if len(swaps) != 0 {
		t.Errorf("swaps = %v, want none (nothing was preempted)", swaps)
	}
	if r := l.deps.Slots.Resident(); !r[0].Running || !r[1].Running {
		t.Errorf("slots changed: %+v (the blocked build tick must keep its slot)", r)
	}
}

// TestChatDoesNotPreemptVoiceOrChat: the priority gap keeps a chat (base
// 90) from taking back a voice tick (base 100) or another chat tick
// (base 90) — chatPreempt returns "" against both.
func TestChatDoesNotPreemptVoiceOrChat(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	clk := &stepClock{now: time.Unix(0, 0), step: time.Millisecond}
	l.deps.Now = clk.Now
	p := sched.FromConfig(l.deps.Config)
	p.MinRunMs = 0 // the minimum run is not the point here: the gap is
	l.deps.Params = p
	// Two ticks in their model round, started long ago: one voice, one
	// chat.
	past := clk.value().Add(-time.Hour)
	l.preemptMu.Lock()
	l.ticking = map[string]tickInfo{
		"voice-job": {Class: "voice", Slot: 0, StartedAt: past},
		"chat-job":  {Class: "chat", Slot: 1, StartedAt: past},
	}
	l.preemptMu.Unlock()
	for _, class := range []string{"chat", "voice"} {
		if got := l.chatPreempt(class); got != "" {
			t.Errorf("chatPreempt(%q) = %q, want \"\" (a %s never takes a voice or chat tick back)", class, got, class)
		}
	}
	l.preemptMu.Lock()
	swaps := l.swaps
	l.preemptMu.Unlock()
	if len(swaps) != 0 {
		t.Errorf("swaps = %v, want none (nothing was preempted)", swaps)
	}
}

// TestChatPreemptedBuildResumes: after the chat took its slot back, the
// preempted build runs on to its normal end on its own — no re-queue, no
// re-submit.
func TestChatPreemptedBuildResumes(t *testing.T) {
	eng := fake.New(2)
	block := &tickBlocker{Engine: eng}
	l, store, _ := newChatEnv(t, block)
	clk := &stepClock{now: time.Unix(0, 0), step: time.Millisecond}
	l.deps.Now = clk.Now
	setPreemptParams(t, l, 5)
	// The config and poll values are set before the build starts: the
	// tick reads the loop's config while it runs (the compaction check),
	// so a write after startBlockedBuild would race it.
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	done := startBlockedBuild(t, l, block)
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hi"},
		PromptTokens: 10, OutputTokens: 5,
	})
	res, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if err != nil || res.Preempted != tickJobID {
		t.Fatalf("Chat = %+v, %v — the chat must have preempted the build tick", res, err)
	}
	<-done
	// The build resumes on its own: the stream unblocks, the same job
	// is still first in the ready list, and the next Step runs it to
	// its normal end.
	block.setBlock(false)
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("the resume step = %v, %v, want (true, nil)", ran, err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("the build job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
}

// TestChatPreemptZeroParamsNever: with Deps.Params left zero, chatPreempt
// never preempts — the chat waits out Config.ChatWaitMs and gets
// ErrChatBusy.
func TestChatPreemptZeroParamsNever(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	// Deps.Params is left zero: preemption is not configured.
	if _, err := l.deps.Slots.Acquire(context.Background(), "b0"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	clk := &stepClock{now: time.Unix(0, 0), step: time.Millisecond}
	l.deps.Now = clk.Now
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	_, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if !errors.Is(err, ErrChatBusy) {
		t.Fatalf("Chat = %v, want ErrChatBusy (zero Params never preempts)", err)
	}
	if got := l.chatPreempt("chat"); got != "" {
		t.Errorf("chatPreempt = %q, want \"\" with zero Params", got)
	}
}

// TestChatPreemptEvent: a successful preemption publishes one
// 'chat.preempt' event, carrying the victim's job id, the slot and the
// chat's class.
func TestChatPreemptEvent(t *testing.T) {
	eng := fake.New(2)
	block := &tickBlocker{Engine: eng}
	l, _, _ := newChatEnv(t, block)
	clk := &stepClock{now: time.Unix(0, 0), step: time.Millisecond}
	l.deps.Now = clk.Now
	setPreemptParams(t, l, 5)
	var (
		mu    sync.Mutex
		typs  []string
		datas []map[string]string
	)
	l.deps.Publish = func(jobID, typ string, data map[string]string) {
		mu.Lock()
		typs = append(typs, typ)
		datas = append(datas, data)
		mu.Unlock()
	}
	// The config and poll values are set before the build starts: the
	// tick reads the loop's config while it runs (the compaction check),
	// so a write after startBlockedBuild would race it.
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	done := startBlockedBuild(t, l, block)
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hi"},
		PromptTokens: 10, OutputTokens: 5,
	})
	res, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if err != nil || res.Preempted != tickJobID {
		t.Fatalf("Chat = %+v, %v — the chat must have preempted the build tick", res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	// The preempted tick re-queues its job, which card m9-2a publishes
	// as task.submitted — the event under test is the chat.preempt.
	preempt := -1
	for i, typ := range typs {
		if typ == "chat.preempt" {
			preempt = i
		}
	}
	if preempt < 0 {
		t.Fatalf("events = %v, want one \"chat.preempt\"", typs)
	}
	d := datas[preempt]
	if d["job"] != tickJobID || d["slot"] != "0" || d["class"] != "chat" {
		t.Errorf("event data = %v, want job=%s slot=0 class=chat", d, tickJobID)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the preempted Step never returned")
	}
}
