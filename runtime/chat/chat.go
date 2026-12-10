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
// trimmed. m9-7c adds the tool-call loop and the task refs inside Send.
package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// defaultMaxMessages is the history bound when Deps.MaxMessages is 0.
const defaultMaxMessages = 40

// Deps are what a Chat needs: the engine the sessions talk to, the slot
// manager their leases come from, the redactor that scrubs the owner's
// text before it is stored, the history bound (0 means 40) and the
// system instruction text (m9-7e makes it file-loaded; empty means no
// system message).
type Deps struct {
	Engine      engine.Engine
	Slots       *slot.Manager
	Redactor    *redact.Redactor
	MaxMessages int
	System      string
}

// Info describes one session for List.
type Info struct {
	ID       string    `json:"id"`
	Slot     int       `json:"slot"`
	Messages int       `json:"messages"`
	Created  time.Time `json:"created"`
}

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
	sessions map[string]*session
}

// New returns a Chat for d. A MaxMessages of 0 (or less) means
// defaultMaxMessages.
func New(d Deps) *Chat {
	max := d.MaxMessages
	if max <= 0 {
		max = defaultMaxMessages
	}
	return &Chat{deps: d, maxMsgs: max, sessions: map[string]*session{}}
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
// and the stream is read to the done chunk like the loop's ask does. The
// model message is appended and the history trimmed to the bound (the
// system message is never trimmed). Sends on one session are serial;
// m9-7c adds the tool-call loop and the TaskRef return.
func (c *Chat) Send(ctx context.Context, id, text string) (engine.Message, error) {
	c.mu.Lock()
	s, ok := c.sessions[id]
	c.mu.Unlock()
	if !ok {
		return engine.Message{}, fmt.Errorf("chat: unknown session %q", id)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.history = append(s.history, engine.Message{
		Role:    "user",
		Content: c.deps.Redactor.Apply(text),
	})

	msgs := make([]engine.Message, 0, len(s.history)+1)
	if c.deps.System != "" {
		msgs = append(msgs, engine.Message{Role: "system", Content: c.deps.System})
	}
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

	s.history = append(s.history, reply)
	if len(s.history) > c.maxMsgs {
		s.history = s.history[len(s.history)-c.maxMsgs:]
	}
	return reply, nil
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