// Tests for the chat session core (ELR-1, M9.7, card m9-7b). They run
// on the fake engine (runtime/engine/fake) and a real *slot.Manager
// over a small in-memory Jobs stub, the same shape the slot tests use:
// a recEngine wrapper records every ChatRequest the sessions make, so
// the slot, the message list and the tool specs are observable, and the
// fake's timeline records which slot each call ran in.
package chat

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// --- stubs ----------------------------------------------------------------

// memJobs is the small in-memory Jobs stub the slot manager talks to
// for the "chat:<id>" leases (a chat session is not a store job: Get
// misses, like the real store's first ask about an unknown id).
type memJobs struct {
	mu   sync.Mutex
	warm map[string]*int
}

func newMemJobs() *memJobs {
	return &memJobs{warm: map[string]*int{}}
}

func (j *memJobs) Get(id string) (slot.JobState, error) {
	// A chat session is not a store job: every Get misses, which the
	// manager treats as the empty state (no snapshot to restore).
	return slot.JobState{}, fmt.Errorf("memJobs: no job %q", id)
}

func (j *memJobs) SetSnapshot(id, file, fingerprint string, tokens int) error {
	return nil
}

func (j *memJobs) SetWarmSlot(id string, sp *int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.warm[id] = sp
	return nil
}

// recRequest is one ChatRequest the sessions made, as recorded by
// recEngine.
type recRequest struct {
	Slot        int
	Messages    []engine.Message
	Tools       []engine.ToolSpec
	CachePrompt bool
}

// recEngine wraps the fake engine and records every ChatRequest, in
// call order, so a test can assert what the request carried (the slot,
// the message list with the system message first, the tool specs).
type recEngine struct {
	*fake.Engine
	mu       sync.Mutex
	requests []recRequest
}

func (e *recEngine) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	e.mu.Lock()
	msgs := append([]engine.Message(nil), req.Messages...)
	e.requests = append(e.requests, recRequest{
		Slot:        req.Slot,
		Messages:    msgs,
		Tools:       append([]engine.ToolSpec(nil), req.Tools...),
		CachePrompt: req.CachePrompt,
	})
	e.mu.Unlock()
	return e.Engine.Chat(ctx, req)
}

func (e *recEngine) recorded() []recRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]recRequest(nil), e.requests...)
}

// newTest builds a Chat on a fake engine with two slots and the real
// slot manager, plus the engine wrapper and the jobs stub.
func newTest(t *testing.T, system string, maxMessages int) (*Chat, *recEngine, *memJobs, *slot.Manager) {
	t.Helper()
	fe := fake.New(2)
	rec := &recEngine{Engine: fe}
	jobs := newMemJobs()
	mgr := slot.New(slot.Config{Slots: []int{0, 1}}, fe, jobs)
	c := New(Deps{
		Engine:      rec,
		Slots:       mgr,
		Redactor:    redact.New(nil),
		MaxMessages: maxMessages,
		System:      system,
	})
	return c, rec, jobs, mgr
}

// --- tests ----------------------------------------------------------------

// TestStartAcquiresSlot: each Start takes a lease under "chat:<id>" —
// the manager shows both slots held and warm for their session, and a
// second Start takes a different slot.
func TestStartAcquiresSlot(t *testing.T) {
	ctx := context.Background()
	c, _, _, mgr := newTest(t, "sys", 0)

	id1, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !strings.HasPrefix(id1, "chat-") || len(id1) != len("chat-")+8 {
		t.Errorf("id %q is not chat-<8 hex>", id1)
	}
	id2, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if id1 == id2 {
		t.Fatalf("two Starts returned the same id %q", id1)
	}

	warm := mgr.Warm()
	if warm[0] != "chat:"+id1 && warm[1] != "chat:"+id1 {
		t.Errorf("slot for %s not warm in the manager: %v", id1, warm)
	}
	if warm[0] != "chat:"+id2 && warm[1] != "chat:"+id2 {
		t.Errorf("slot for %s not warm in the manager: %v", id2, warm)
	}
	var slot1, slot2 int
	for s, owner := range warm {
		switch owner {
		case "chat:" + id1:
			slot1 = s
		case "chat:" + id2:
			slot2 = s
		}
	}
	if slot1 == slot2 {
		t.Errorf("both sessions took slot %d", slot1)
	}
	for _, r := range mgr.Resident() {
		if !r.Running {
			t.Errorf("slot %d is not held (a Start lease must stay for the session's life)", r.Slot)
		}
	}
}

// TestSendRoundTripAppendsHistory: the owner and the model message
// both land in the history; the request carried the session's slot,
// CachePrompt true and the system message first.
func TestSendRoundTripAppendsHistory(t *testing.T) {
	ctx := context.Background()
	c, rec, _, mgr := newTest(t, "be brief", 0)

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	fe := rec.Engine
	fe.Script("hello", fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "hi there"},
		PromptTokens: 5,
		OutputTokens: 2,
	})

	reply, _, err := c.Send(ctx, id, "hello")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if reply.Role != "assistant" || reply.Content != "hi there" {
		t.Errorf("reply = %+v, want the scripted assistant message", reply)
	}

	reqs := rec.recorded()
	if len(reqs) != 1 {
		t.Fatalf("%d engine calls, want 1", len(reqs))
	}
	leaseSlot := mgr.Warm()
	var wantSlot int
	if leaseSlot[0] == "chat:"+id {
		wantSlot = 0
	} else {
		wantSlot = 1
	}
	if reqs[0].Slot != wantSlot {
		t.Errorf("request slot = %d, want the session's slot %d", reqs[0].Slot, wantSlot)
	}
	if !reqs[0].CachePrompt {
		t.Error("request CachePrompt = false, want true")
	}
	if len(reqs[0].Messages) != 2 {
		t.Fatalf("request has %d messages, want [system, user]", len(reqs[0].Messages))
	}
	if reqs[0].Messages[0].Role != "system" || reqs[0].Messages[0].Content != "be brief" {
		t.Errorf("first message = %+v, want the system message", reqs[0].Messages[0])
	}
	if reqs[0].Messages[1].Role != "user" || reqs[0].Messages[1].Content != "hello" {
		t.Errorf("second message = %+v, want the owner's text", reqs[0].Messages[1])
	}

	// The fake's timeline agrees on the slot the call ran in.
	tl := fe.Timeline()
	if len(tl) != 1 || tl[0].Slot != wantSlot {
		t.Errorf("timeline = %+v, want one call in slot %d", tl, wantSlot)
	}

	info := c.List()
	if len(info) != 1 {
		t.Fatalf("List has %d sessions, want 1", len(info))
	}
	if info[0].Messages != 2 {
		t.Errorf("history = %d messages, want 2 (owner + model)", info[0].Messages)
	}
	if info[0].Slot != wantSlot || info[0].ID != id {
		t.Errorf("Info = %+v, want slot %d id %s", info[0], wantSlot, id)
	}
	if info[0].Created.IsZero() {
		t.Error("Info.Created is zero")
	}
}

// TestSendTrimsHistory: with MaxMessages=3 the older messages are
// dropped and the system message is kept — the third turn's request
// starts with the system message and its second message is an assistant
// one (the first owner message is long gone).
func TestSendTrimsHistory(t *testing.T) {
	ctx := context.Background()
	c, rec, _, _ := newTest(t, "be brief", 3)

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Every turn sends the same text, so the fake's conversation key
	// (the first user message) stays "ping" across the trims.
	rec.Engine.Script("ping",
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r1"}},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r2"}},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r3"}},
	)

	for i := 0; i < 2; i++ {
		if _, _, err := c.Send(ctx, id, "ping"); err != nil {
			t.Fatalf("Send %d: %v", i+1, err)
		}
	}
	// Two turns appended four messages; the bound keeps the last three.
	if n := c.List()[0].Messages; n != 3 {
		t.Fatalf("history = %d messages after two turns, want 3", n)
	}

	if _, _, err := c.Send(ctx, id, "ping"); err != nil {
		t.Fatalf("Send 3: %v", err)
	}
	reqs := rec.recorded()
	last := reqs[len(reqs)-1]
	// The third turn built [system, a1, u2, a2, u3]: five messages, the
	// system first, and no owner message from turn 1 among them.
	if len(last.Messages) != 5 {
		t.Fatalf("third request has %d messages, want 5 (system + 3 kept + new owner)", len(last.Messages))
	}
	if last.Messages[0].Role != "system" || last.Messages[0].Content != "be brief" {
		t.Errorf("first message = %+v, want the system message (never trimmed)", last.Messages[0])
	}
	if last.Messages[1].Role != "assistant" {
		t.Errorf("second message = %+v, want the kept assistant message (older owner messages dropped)", last.Messages[1])
	}
}

// TestSendRedactsOwnerText: a secret-shaped string in the owner's text
// is redacted before it reaches the engine or the history.
func TestSendRedactsOwnerText(t *testing.T) {
	ctx := context.Background()
	c, rec, _, _ := newTest(t, "", 0)

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	secret := "ghp_" + strings.Repeat("a", 36) // a GitHub token shape
	want := "use token [redacted] now"
	rec.Engine.Script(want, fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "ok"},
	})

	if _, _, err := c.Send(ctx, id, "use token "+secret+" now"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	reqs := rec.recorded()
	if len(reqs) != 1 {
		t.Fatalf("%d engine calls, want 1", len(reqs))
	}
	// The request is [system, user]: with no Deps text set the built-in
	// default paragraph leads (m9-7e), the owner's message second.
	if reqs[0].Messages[0].Role != "system" || reqs[0].Messages[0].Content != defaultChatSystem {
		t.Errorf("first message = %+v, want the built-in system message", reqs[0].Messages[0])
	}
	got := reqs[0].Messages[1]
	if got.Content != want {
		t.Errorf("user message = %q, want %q", got.Content, want)
	}
	if strings.Contains(got.Content, "ghp_") {
		t.Errorf("user message still carries the token: %q", got.Content)
	}
}

// TestSendUnknownSession: a Send on an id that was never started (or
// was closed) errors and never reaches the engine.
func TestSendUnknownSession(t *testing.T) {
	ctx := context.Background()
	c, rec, _, _ := newTest(t, "", 0)

	if _, _, err := c.Send(ctx, "chat-deadbeef", "hello"); err == nil {
		t.Fatal("Send on an unknown session returned no error")
	}
	if reqs := rec.recorded(); len(reqs) != 0 {
		t.Errorf("engine got %d requests, want 0", len(reqs))
	}
	if len(rec.Engine.Timeline()) != 0 {
		t.Error("fake engine timeline is not empty")
	}
}

// TestConcurrentSendSerialized: two Sends on one session never
// interleave — the second request sees the first turn's model message
// in the history (message counts 2 then 4 with the system message).
func TestConcurrentSendSerialized(t *testing.T) {
	ctx := context.Background()
	c, rec, _, _ := newTest(t, "sys", 0)

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec.Engine.Script("ping",
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r1"}, Delay: 10 * time.Millisecond},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r2"}, Delay: 10 * time.Millisecond},
	)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, errs[i] = c.Send(ctx, id, "ping")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Send %d: %v", i, err)
		}
	}

	reqs := rec.recorded()
	if len(reqs) != 2 {
		t.Fatalf("%d engine calls, want 2", len(reqs))
	}
	// Serialized: the first call saw [system, owner] (2 messages); the
	// second saw the first turn complete, so [system, owner, model,
	// owner] (4). Interleaved sends would both see 2.
	if len(reqs[0].Messages) != 2 || len(reqs[1].Messages) != 4 {
		t.Errorf("message counts = [%d %d], want [2 4] (serial turns)",
			len(reqs[0].Messages), len(reqs[1].Messages))
	}
	if n := c.List()[0].Messages; n != 4 {
		t.Errorf("history = %d messages, want 4", n)
	}
}

// TestCloseReleasesSlot: Close drops the session (Send after it
// errors) and the manager no longer shows the slot as held.
func TestCloseReleasesSlot(t *testing.T) {
	ctx := context.Background()
	c, rec, _, mgr := newTest(t, "", 0)

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	var slot int
	for s, owner := range mgr.Warm() {
		if owner == "chat:"+id {
			slot = s
		}
	}

	c.Close(id)

	for _, r := range mgr.Resident() {
		if r.Slot == slot && r.Running {
			t.Errorf("slot %d is still held after Close", slot)
		}
	}
	if _, _, err := c.Send(ctx, id, "hello"); err == nil {
		t.Error("Send after Close returned no error")
	}
	if len(c.List()) != 0 {
		t.Errorf("List has %d sessions after Close, want 0", len(c.List()))
	}
	if len(rec.recorded()) != 0 {
		t.Error("engine got a request for the closed session")
	}
	// Closing an unknown id is a no-op, not a panic.
	c.Close("chat-nope")
}

// TestSetToolsSendsSpecs: a session with tools set sends them on every
// request; a session without tools sends none.
func TestSetToolsSendsSpecs(t *testing.T) {
	ctx := context.Background()
	c, rec, _, _ := newTest(t, "", 0)

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec.Engine.Script("ping",
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r1"}},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "r2"}},
	)

	if _, _, err := c.Send(ctx, id, "ping"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	specs := []engine.ToolSpec{{
		Name:        "submit_task",
		Description: "Create one runtime task from a plan card.",
		Schema:      []byte(`{"type":"object"}`),
	}}
	c.SetTools(id, specs)
	if _, _, err := c.Send(ctx, id, "ping"); err != nil {
		t.Fatalf("Send 2: %v", err)
	}

	reqs := rec.recorded()
	if len(reqs) != 2 {
		t.Fatalf("%d engine calls, want 2", len(reqs))
	}
	if len(reqs[0].Tools) != 0 {
		t.Errorf("first request carried %d tools, want none", len(reqs[0].Tools))
	}
	if len(reqs[1].Tools) != 1 || reqs[1].Tools[0].Name != "submit_task" {
		t.Errorf("second request tools = %+v, want the session's submit_task spec", reqs[1].Tools)
	}
}

// newInstrTest builds a Chat over the given Deps on a fresh fake engine
// and slot manager, filling in the engine wrapper, the manager and the
// redactor (the m9-7e instruction tests).
func newInstrTest(t *testing.T, d Deps) (*Chat, *recEngine) {
	t.Helper()
	fe := fake.New(2)
	rec := &recEngine{Engine: fe}
	mgr := slot.New(slot.Config{Slots: []int{0, 1}}, fe, newMemJobs())
	d.Engine = rec
	d.Slots = mgr
	d.Redactor = redact.New(nil)
	return New(d), rec
}

// TestInstructionsLandAsFirstSystemMessage: with Deps.Instructions set
// (m9-7e — loopd wires instructions.Load of runtime/instructions/chat.md),
// its text is the first system message of the engine request, ahead of
// Deps.System, and the owner's message follows it.
func TestInstructionsLandAsFirstSystemMessage(t *testing.T) {
	ctx := context.Background()
	c, rec := newInstrTest(t, Deps{
		System:       "deps system",
		Instructions: func() (string, error) { return "loaded chat instructions", nil },
	})

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec.Engine.Script("hello", fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "ok"},
	})
	if _, _, err := c.Send(ctx, id, "hello"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	reqs := rec.recorded()
	if len(reqs) != 1 {
		t.Fatalf("%d engine calls, want 1", len(reqs))
	}
	if len(reqs[0].Messages) != 2 {
		t.Fatalf("request has %d messages, want [system, user]", len(reqs[0].Messages))
	}
	first := reqs[0].Messages[0]
	if first.Role != "system" || first.Content != "loaded chat instructions" {
		t.Errorf("first message = %+v, want the instruction text as the system message", first)
	}
	if reqs[0].Messages[1].Role != "user" || reqs[0].Messages[1].Content != "hello" {
		t.Errorf("second message = %+v, want the owner's text", reqs[0].Messages[1])
	}
}

// TestDefaultSystemWhenBothEmpty: with no Instructions and no System,
// the built-in defaultChatSystem paragraph is the first system message
// (m9-7e — the request always carries one).
func TestDefaultSystemWhenBothEmpty(t *testing.T) {
	ctx := context.Background()
	c, rec := newInstrTest(t, Deps{})

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec.Engine.Script("hello", fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "ok"},
	})
	if _, _, err := c.Send(ctx, id, "hello"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	reqs := rec.recorded()
	if len(reqs) != 1 {
		t.Fatalf("%d engine calls, want 1", len(reqs))
	}
	first := reqs[0].Messages[0]
	if first.Role != "system" || first.Content != defaultChatSystem {
		t.Errorf("first message = %+v, want the built-in default system text", first)
	}
}

// TestInstructionsErrorFailsTurn: an error from Deps.Instructions fails
// the turn before the engine is called — the request never goes out.
func TestInstructionsErrorFailsTurn(t *testing.T) {
	ctx := context.Background()
	c, rec := newInstrTest(t, Deps{
		Instructions: func() (string, error) {
			return "", fmt.Errorf("instructions: runtime/instructions/chat.md: no such file")
		},
	})

	id, err := c.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, _, err = c.Send(ctx, id, "hello")
	if err == nil {
		t.Fatal("Send with a failing Instructions returned no error")
	}
	if !strings.Contains(err.Error(), "instructions") {
		t.Errorf("error %q does not mention the instructions", err)
	}
	if reqs := rec.recorded(); len(reqs) != 0 {
		t.Errorf("engine got %d requests, want 0", len(reqs))
	}
}
