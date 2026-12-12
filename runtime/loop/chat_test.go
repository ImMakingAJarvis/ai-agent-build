// chat_test.go covers card m5-5d: the loop answers one chat request on a
// slot of its own, beside the build ticks, without a store job. Chat waits
// for a slot (the reserved chat slot first), streams the reply through
// emit, releases the slot on every path, caps the reply at ChatMaxTokens,
// caches its prefix, runs no tools, and writes nothing to the job store.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// chatKey is the user message every chat test sends; the fake engine keys
// a conversation on the first user message's content.
const chatKey = "chat to me"

// newChatEnv is newTickEnv with two slots: the build ticks own slot 0 and
// the chat is reserved slot 1 (Config.ChatSlot), so a chat can run beside
// a held build tick.
func newChatEnv(t *testing.T, eng engine.Engine, tools ...ops.Tool) (*Loop, *agentjob.Store, *ops.Runner) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: tickJobID, Title: "chat test job", Instructions: tickInstructions,
		Driver: "loop", Workspace: "/ws/" + tickJobID,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Slots = []int{0, 1}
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

// reqCapture records the last ChatRequest it forwards to the wrapped
// engine (card m5-5d checks the MaxTokens, Slot and CachePrompt the chat
// path sends) and counts its Chat calls.
type reqCapture struct {
	engine.Engine
	mu    sync.Mutex
	last  engine.ChatRequest
	calls int
}

func (r *reqCapture) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	r.mu.Lock()
	r.last = req
	r.calls++
	r.mu.Unlock()
	return r.Engine.Chat(ctx, req)
}

func (r *reqCapture) lastReq() engine.ChatRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

func (r *reqCapture) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// stepClock advances a fixed step on every Now() call — the simulated
// clock a card that "never sleeps" tests with. value() reads the current
// time without advancing.
type stepClock struct {
	mu   sync.Mutex
	now  time.Time
	step time.Duration
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(c.step)
	return c.now
}

func (c *stepClock) value() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// TestChatStreamsChunks: Chat hands every chunk, including the Done chunk
// and the full reply message, to emit, and reports the reply's token
// counts.
func TestChatStreamsChunks(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hello world"},
		PromptTokens: 33, OutputTokens: 7,
	})
	var chunks []engine.Chunk
	res, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error {
			chunks = append(chunks, ch)
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("emit saw %d chunks, want 2 (text + Done)", len(chunks))
	}
	if chunks[0].Done || chunks[0].Text != "hello world" {
		t.Errorf("chunk[0] = %+v, want the text chunk", chunks[0])
	}
	if !chunks[1].Done || chunks[1].Message == nil || chunks[1].Message.Content != "hello world" {
		t.Errorf("chunk[1] = %+v, want the Done chunk carrying the full message", chunks[1])
	}
	if res.PromptTokens != 33 || res.OutputTokens != 7 {
		t.Errorf("result tokens = %d/%d, want 33/7", res.PromptTokens, res.OutputTokens)
	}
}

// TestChatUsesChatSlot: the engine sees the reserved chat slot, whatever
// the caller asked for — req.Slot is ignored.
func TestChatUsesChatSlot(t *testing.T) {
	eng := fake.New(2)
	capEng := &reqCapture{Engine: eng}
	l, _, _ := newChatEnv(t, capEng)
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "ok"},
		PromptTokens: 10, OutputTokens: 5,
	})
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{
			Slot:     0, // the caller's slot is ignored
			Messages: []engine.Message{{Role: "user", Content: chatKey}},
		},
		func(ch engine.Chunk) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := capEng.lastReq().Slot; got != l.deps.Config.ChatSlot {
		t.Errorf("the engine saw slot %d, want %d (the reserved chat slot)", got, l.deps.Config.ChatSlot)
	}
	if !capEng.lastReq().CachePrompt {
		t.Error("the engine saw CachePrompt false, want true (the chat path caches its prefix)")
	}
}

// TestChatBesideBuildTick: with slot 0 held by a build tick mid-round, the
// chat runs on the free slot 1 — beside the tick, not instead of it — and
// the tick keeps its slot.
func TestChatBesideBuildTick(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	// A build tick holds slot 0 (Acquire takes the lowest free slot) and
	// stays in its model round.
	if _, err := l.deps.Slots.Acquire(context.Background(), "build-tick"); err != nil {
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
		t.Fatalf("chat: %v", err)
	}
	if res.Slot != 1 {
		t.Errorf("the chat ran in slot %d, want 1 (slot 0 is the build tick's)", res.Slot)
	}
	if r := l.deps.Slots.Resident(); !r[0].Running {
		t.Errorf("slot 0 is no longer running a tick: %+v (the chat must not disturb it)", r)
	}
}

// TestChatNoToolsRun: a tool call in the reply is passed to the caller in
// the Done chunk's Message and never executed or stored — no runner op, no
// store op.
func TestChatNoToolsRun(t *testing.T) {
	eng := fake.New(2)
	capEng := &reqCapture{Engine: eng}
	tool := captureTool{name: "shell", res: ops.Result{Status: agentjob.OpDone, Output: "ok"}}
	l, store, runner := newChatEnv(t, capEng, tool)
	eng.Script(chatKey, fake.Step{
		Reply: engine.Message{
			Role:      "assistant",
			ToolCalls: []engine.ToolCall{{ID: "call_1", Name: "shell", Arguments: json.RawMessage(`{"cmd":"ls"}`)}},
		},
		PromptTokens: 10, OutputTokens: 5,
	})
	sawTool := false
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error {
			if ch.Done && ch.Message != nil && len(ch.Message.ToolCalls) == 1 && ch.Message.ToolCalls[0].Name == "shell" {
				sawTool = true
			}
			return nil
		}); err != nil {
		t.Fatal(err)
	}
	if !sawTool {
		t.Error("emit did not receive the tool call in the Done chunk's Message")
	}
	if running := runner.Running(); len(running) != 0 {
		t.Errorf("the runner has %d ops running, want none (a chat runs no tools)", len(running))
	}
	if ops, err := store.Ops(tickJobID); err != nil || len(ops) != 0 {
		t.Errorf("ops = %d (err %v), want none", len(ops), err)
	}
}

// TestChatBusyAfterWait: with every slot held by blocked build ticks, Chat
// gives up after Config.ChatWaitMs with ErrChatBusy — and changes nothing.
func TestChatBusyAfterWait(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	// Both slots are held by blocked build ticks: no slot will free up.
	if _, err := l.deps.Slots.Acquire(context.Background(), "b0"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	clk := &stepClock{now: time.Unix(0, 0), step: 5 * time.Millisecond}
	l.deps.Now = clk.Now
	before := clk.value()
	_, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if !errors.Is(err, ErrChatBusy) {
		t.Fatalf("Chat = %v, want ErrChatBusy", err)
	}
	if got := clk.value().Sub(before); got < 20*time.Millisecond {
		t.Errorf("Chat gave up after %v of fake time, want >= 20ms", got)
	}
	if r := l.deps.Slots.Resident(); !r[0].Running || !r[1].Running {
		t.Errorf("slots changed: %+v (the blocked build ticks must keep their slots)", r)
	}
}

// TestChatClampsMaxTokens: a MaxTokens of 0 or above the cap comes out as
// Config.ChatMaxTokens.
func TestChatClampsMaxTokens(t *testing.T) {
	eng := fake.New(2)
	capEng := &reqCapture{Engine: eng}
	l, _, _ := newChatEnv(t, capEng)
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "ok"},
		PromptTokens: 10, OutputTokens: 5,
	})
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{
			MaxTokens: 9999,
			Messages:  []engine.Message{{Role: "user", Content: chatKey}},
		},
		func(ch engine.Chunk) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := capEng.lastReq().MaxTokens; got != l.deps.Config.ChatMaxTokens {
		t.Errorf("the engine saw max_tokens %d, want %d (clamped to the chat cap)", got, l.deps.Config.ChatMaxTokens)
	}
}

// TestChatEmitErrorStops: an emit error stops the stream and comes back as
// Chat's error, and the slot is released — the next chat gets a slot.
func TestChatEmitErrorStops(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hello world"},
		PromptTokens: 10, OutputTokens: 5,
	})
	emitErr := errors.New("emit failed")
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return emitErr }); !errors.Is(err, emitErr) {
		t.Fatalf("Chat = %v, want the emit error", err)
	}
	// The lease is released: the next chat gets a slot and streams fine.
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "second"},
		PromptTokens: 10, OutputTokens: 5,
	})
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil }); err != nil {
		t.Fatalf("the next Chat could not get a slot: %v", err)
	}
}

// TestChatBadClass: a class that is not "chat" or "voice" is refused
// before the engine is called, and the error names it.
func TestChatBadClass(t *testing.T) {
	eng := fake.New(2)
	capEng := &reqCapture{Engine: eng}
	l, _, _ := newChatEnv(t, capEng)
	_, err := l.Chat(context.Background(), "fix",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if err == nil {
		t.Fatal(`Chat accepted class "fix", want an error naming it`)
	}
	if n := capEng.callCount(); n != 0 {
		t.Errorf("the engine was called %d times, want 0 (the bad class is refused before the engine)", n)
	}
}

// TestChatNoStoreWrites: a chat writes nothing to the job store — no new
// job, no message, no op.
func TestChatNoStoreWrites(t *testing.T) {
	eng := fake.New(2)
	l, store, _ := newChatEnv(t, eng)
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "ok"},
		PromptTokens: 10, OutputTokens: 5,
	})
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil }); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != tickJobID {
		t.Fatalf("store has %d jobs, want only the env's job", len(jobs))
	}
	if msgs, err := store.Messages(tickJobID); err != nil || len(msgs) != 0 {
		t.Errorf("the job has %d messages (err %v), want none (a chat writes no log)", len(msgs), err)
	}
	if ops, err := store.Ops(tickJobID); err != nil || len(ops) != 0 {
		t.Errorf("ops = %d (err %v), want none", len(ops), err)
	}
}
