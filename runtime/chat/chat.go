// Package chat is the server-side chat session core loopd's built-in
// chat drives (ELR-1, M9.7, card m9-7b): one session, one engine slot,
// bounded history, and the model reply read to the done chunk. The
// /ui/chat page (card m9-7a) talks to sessions through this package —
// the owner's text never leaves the server, and every session keeps its
// own engine slot warm for its whole life so the next turn reuses the
// conversation's KV cache.
//
// A session is created by Start, which takes a slot lease under the job
// id "chat:<id>" and holds it until Close releases it. Send appends the
// (redacted) owner message, builds [system, history...], calls the
// engine with the session's tool specs and CachePrompt true, and reads
// the stream to the done chunk exactly like the loop's ask does
// (runtime/loop/tick.go). The history is trimmed to Deps.MaxMessages
// (0 means 40); the system message is rebuilt on every turn and never
// trimmed.
//
// Card m9-7c adds the tool-call loop inside Send: when the reply
// carries tool calls, each one runs (submit_task — runtime/chat/submit.go
// — creates a real task through the api.TaskRequest path), the tool
// results go into the history as "tool" messages and the engine is
// called again, until a reply with no tool calls or the 8-round guard
// (which ends the turn with a note appended to the reply). Send returns
// the TaskRefs of the tasks the turn created.
//
// Card m9-7e makes the system text file-loaded: Deps.Instructions
// (cmd/loopd wires instructions.Load of runtime/instructions/chat.md)
// wins, a nil Instructions falls back to Deps.System, and when both
// are empty the built-in defaultChatSystem paragraph is used — the
// request always carries its system message.
package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// defaultMaxMessages is the history bound when Deps.MaxMessages is 0.
const defaultMaxMessages = 40

// defaultChatSystem is the built-in system text (card m9-7e): the
// one-paragraph fallback used when neither Deps.Instructions nor
// Deps.System provides one — the runtime's plan-to-tasks rules in
// short, so the request always carries a system message.
const defaultChatSystem = "You are the runtime's built-in chat, talking with the owner about the task queue. When the owner hands you a plan — pasted text or a path in the repo — read it and split it into small cards the way the runtime splits its own plans: one small change per card, the exact files it touches, signatures in the card, one runnable check, and a code card names its test file and test cases. Then call submit_task once per card in dependency order and report each created task id as you go. Never invent a plan the owner did not give you; if an existing task already covers a card, say so and skip it. Keep replies short."

// Deps are what a Chat needs: the engine the sessions talk to, the slot
// manager their leases come from, the redactor that scrubs the owner's
// text before it is stored, the history bound (0 means 40) and the
// system text (card m9-7e). The system text resolves in order:
// Instructions when it is set (an error fails the turn, an empty text
// falls through), then System, then the built-in defaultChatSystem
// paragraph — the request always carries a system message.
type Deps struct {
	Engine       engine.Engine
	Slots        *slot.Manager
	Redactor     *redact.Redactor
	MaxMessages  int
	System       string
	Instructions func() (string, error)
}

// Info describes one session for List.
type Info struct {
	ID       string    `json:"id"`
	Slot     int       `json:"slot"`
	Messages int       `json:"messages"`
	Created  time.Time `json:"created"`
}

// TaskRef names one task a turn created through submit_task (card
// m9-7c): the new task's id and title, so the page can stream the
// created tasks back without re-reading the store.
type TaskRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// maxToolRounds bounds the tool-call loop inside one Send: after this
// many executed tool rounds the turn ends with a note appended to the
// reply (a model that keeps calling tools never loops forever).
const maxToolRounds = 8

// toolRoundNote is appended to the reply when a turn hits the guard.
const toolRoundNote = "[note: stopped after 8 tool-call rounds without a final answer]"

// session is one chat conversation: the lease it holds for its life,
// its bounded history and its per-session tool specs. mu serializes the
// Sends on this session (the manager's map is guarded separately by
// Chat.mu); the owner message is appended before the Chat call and the
// model message after it, so a turn never interleaves with another.
type session struct {
	mu      sync.Mutex
	id      string
	lease   slot.Lease
	slot    int
	history []engine.Message
	tools   []engine.ToolSpec
	tokens  int // tokens of the last done chunk, for Close's Release
	created time.Time
}

// Chat is the set of live sessions. New returns an empty one; sessions
// live until Close drops them.
type Chat struct {
	mu       sync.Mutex
	deps     Deps
	maxMsgs  int
	submit   *SubmitTask // m9-7c: the submit_task executor (WithSubmit)
	sessions map[string]*session
}

// Option customizes a Chat at construction (card m9-7c adds WithSubmit).
type Option func(*Chat)

// WithSubmit wires the submit_task tool (card m9-7c): its Call executes
// the submit_task tool calls the model makes on every session. The tool
// spec still reaches the model through SetTools — loopd's wiring sets
// both.
func WithSubmit(st *SubmitTask) Option {
	return func(c *Chat) { c.submit = st }
}

// New returns a Chat for d. A MaxMessages of 0 (or less) means
// defaultMaxMessages.
func New(d Deps, opts ...Option) *Chat {
	max := d.MaxMessages
	if max <= 0 {
		max = defaultMaxMessages
	}
	c := &Chat{deps: d, maxMsgs: max, sessions: map[string]*session{}}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Start creates a session: a fresh id chat-<8 hex>, a slot lease taken
// under the job id "chat:<id>", and an empty history. The lease is held
// for the session's whole life — the slot stays warm for it — until
// Close releases it.
func (c *Chat) Start(ctx context.Context) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("chat: session id: %w", err)
	}
	id := "chat-" + hex.EncodeToString(b[:])
	lease, err := c.deps.Slots.Acquire(ctx, "chat:"+id)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.sessions[id] = &session{
		id:      id,
		lease:   lease,
		slot:    lease.Slot,
		created: time.Now(),
	}
	c.mu.Unlock()
	return id, nil
}

// Send runs one turn on session id: the owner's text is redacted and
// appended as a user message, [system, history...] goes to the engine in
// the session's slot with the session's tool specs and CachePrompt true,
// and the stream is read to the done chunk like the loop's ask does.
// When the reply carries tool calls (card m9-7c), each one runs —
// submit_task creates a real task and its id becomes the tool message's
// content, an unknown name gets an error tool message — the tool results
// are appended to the history and the engine is called again, until a
// reply with no tool calls or the maxToolRounds guard (which ends the
// turn with a note appended to the reply). The model message is appended
// and the history trimmed to the bound (the system message is never
// trimmed). Send returns the TaskRefs of the tasks the turn created.
// Sends on one session are serial.
func (c *Chat) Send(ctx context.Context, id, text string) (engine.Message, []TaskRef, error) {
	c.mu.Lock()
	s, ok := c.sessions[id]
	c.mu.Unlock()
	if !ok {
		return engine.Message{}, nil, fmt.Errorf("chat: unknown session %q", id)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.history = append(s.history, engine.Message{
		Role:    "user",
		Content: c.deps.Redactor.Apply(text),
	})

	var refs []TaskRef
	reply, err := c.ask(ctx, s)
	if err != nil {
		return engine.Message{}, nil, err
	}

	for rounds := 0; len(reply.ToolCalls) > 0; rounds++ {
		if rounds >= maxToolRounds {
			reply.Content = strings.TrimSpace(reply.Content + "\n\n" + toolRoundNote)
			break
		}
		s.history = append(s.history, reply)
		for _, call := range reply.ToolCalls {
			content, ref := c.execTool(ctx, call)
			if ref != nil {
				refs = append(refs, *ref)
			}
			s.history = append(s.history, engine.Message{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    content,
			})
		}
		reply, err = c.ask(ctx, s)
		if err != nil {
			return engine.Message{}, nil, err
		}
	}

	s.history = append(s.history, reply)
	if len(s.history) > c.maxMsgs {
		s.history = s.history[len(s.history)-c.maxMsgs:]
	}
	return reply, refs, nil
}

// systemText resolves the text of the system message (card m9-7e):
// Deps.Instructions when it is set — its error fails the turn, an
// empty text falls through — else Deps.System, else the built-in
// defaultChatSystem paragraph. The caller holds s.mu; the result is
// byte-identical on every turn of a session whose sources do not
// change, so the engine's prompt cache keeps hitting.
func (c *Chat) systemText() (string, error) {
	if c.deps.Instructions != nil {
		text, err := c.deps.Instructions()
		if err != nil {
			return "", fmt.Errorf("chat: instructions: %w", err)
		}
		if text != "" {
			return text, nil
		}
	}
	if c.deps.System != "" {
		return c.deps.System, nil
	}
	return defaultChatSystem, nil
}

// ask builds [system, history...] for s and reads one streamed reply
// from the engine, done chunk included (the loop's ask, runtime/loop/
// tick.go). The caller holds s.mu.
func (c *Chat) ask(ctx context.Context, s *session) (engine.Message, error) {
	sys, err := c.systemText()
	if err != nil {
		return engine.Message{}, err
	}
	msgs := make([]engine.Message, 0, len(s.history)+1)
	msgs = append(msgs, engine.Message{Role: "system", Content: sys})
	msgs = append(msgs, s.history...)

	stream, err := c.deps.Engine.Chat(ctx, engine.ChatRequest{
		Slot:        s.slot,
		Messages:    msgs,
		Tools:       c.tools(s),
		CachePrompt: true,
	})
	if err != nil {
		return engine.Message{}, err
	}
	defer stream.Close()

	var (
		reply engine.Message
		done  bool
	)
	for {
		ch, rerr := stream.Recv()
		switch {
		case rerr != nil && !errors.Is(rerr, io.EOF):
			err = rerr
		case ch.Err != nil:
			err = ch.Err
		case ch.Done:
			if ch.Message != nil {
				reply = *ch.Message
			}
			s.tokens = ch.PromptTokens + ch.OutputTokens
			done = true
		case errors.Is(rerr, io.EOF):
			err = errors.New("engine: stream ended before the done chunk")
		}
		if err != nil || done {
			break
		}
	}
	if err != nil {
		return engine.Message{}, err
	}
	return reply, nil
}

// execTool runs one tool call of a turn and returns the tool message's
// content and — for a successful submit_task — the TaskRef to report.
// Only submit_task is registered; an unknown name gets an error
// message the model can read.
func (c *Chat) execTool(ctx context.Context, call engine.ToolCall) (string, *TaskRef) {
	if call.Name != toolNameSubmit {
		return fmt.Sprintf("error: unknown tool %q", call.Name), nil
	}
	if c.submit == nil {
		return "error: submit_task is not wired on this chat", nil
	}
	id, err := c.submit.Call(ctx, call.Arguments)
	if err != nil {
		return "error: " + err.Error(), nil
	}
	ref := &TaskRef{ID: id}
	var a struct {
		Title string `json:"title"`
	}
	if json.Unmarshal(call.Arguments, &a) == nil {
		ref.Title = a.Title
	}
	return id, ref
}

// Close releases the session's slot lease and drops it. Closing an
// unknown id does nothing.
func (c *Chat) Close(id string) {
	c.mu.Lock()
	s, ok := c.sessions[id]
	delete(c.sessions, id)
	c.mu.Unlock()
	if !ok {
		return
	}
	// The session lock, so a Send still in flight finishes (and leaves
	// its final token count) before the lease is released.
	s.mu.Lock()
	lease, tokens := s.lease, s.tokens
	s.mu.Unlock()
	c.deps.Slots.Release(lease, tokens)
}

// List returns one Info per live session, oldest first.
func (c *Chat) List() []Info {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Info, 0, len(c.sessions))
	for _, s := range c.sessions {
		s.mu.Lock()
		n := len(s.history)
		s.mu.Unlock()
		out = append(out, Info{ID: s.id, Slot: s.slot, Messages: n, Created: s.created})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created.Equal(out[j].Created) {
			return out[i].ID < out[j].ID
		}
		return out[i].Created.Before(out[j].Created)
	})
	return out
}

// SetTools sets the session's tool specs (m9-7c's submit_task lives
// here); a session without tools sends none. Setting the tools of an
// unknown id does nothing.
func (c *Chat) SetTools(id string, specs []engine.ToolSpec) {
	c.mu.Lock()
	s, ok := c.sessions[id]
	c.mu.Unlock()
	if !ok {
		return
	}
	s.mu.Lock()
	s.tools = append([]engine.ToolSpec(nil), specs...)
	s.mu.Unlock()
}

// tools returns the session's tool specs as a copy; the caller holds
// s.mu. A session without tools returns nil, so the request carries no
// tools at all.
func (c *Chat) tools(s *session) []engine.ToolSpec {
	if len(s.tools) == 0 {
		return nil
	}
	out := make([]engine.ToolSpec, len(s.tools))
	copy(out, s.tools)
	return out
}
