// Card m5-5d: the loop answers one chat request on a slot of its own,
// beside the build ticks, without a store job. Chat waits for a slot
// (the reserved chat slot first), streams the reply through emit, and
// releases the slot on every path. It takes no build-tick lease, is not
// gated by LocalRunning, and writes nothing to the job store: a tool
// call in the reply is handed to the caller in the Done chunk and never
// executed, queued or stored.
package loop

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// ErrChatBusy is returned by Chat when no slot came free within
// Config.ChatWaitMs.
var ErrChatBusy = errors.New("loop: no slot for chat")

// ChatResult reports the outcome of one Chat call. Slot and Warm name the
// slot the reply ran in and whether it reused a warm cache; the token
// counts are the reply's; Waited is the time the chat waited for a slot;
// Preempted is the job id whose tick was preempted to free a slot (""
// when none — card m5-5e fills it).
type ChatResult struct {
	Slot           int
	Warm           bool
	PromptTokens   int
	OutputTokens   int
	Waited         time.Duration
	Preempted      string
}

// chatClasses are the classes Chat accepts (card m5-5d). The API rejects
// anything else first; this is the guard. The class is for the metrics
// and for card m5-5e; it changes nothing else here.
var chatClasses = map[string]bool{"chat": true, "voice": true}

// chatPreempt tries to free a slot for the chat by taking one back from
// a running tick (card m5-5e). It offers the ready 'chat' candidate to
// sched.Preempt against the ticks in their model round (l.ticking) and
// the loop's swap budget (l.swaps); when sched names a preemption whose
// candidate is 'chat', it cancels the victim's tick with Preempt,
// records the swap in the budget (a reserved preemption spends none),
// publishes the 'chat.preempt' event and returns the victim's job id —
// which Chat reports in ChatResult.Preempted. It returns "" when
// nothing may be taken: Deps.Params is zero (preemption not configured),
// sched.Preempt names no chat preemption, or the victim's tick was no
// longer in its model round when Preempt reached it.
func (l *Loop) chatPreempt(class string) string {
	if l.deps.Params.Priorities == nil {
		return ""
	}
	now := l.deps.Now()
	cands := []sched.Candidate{{Task: sched.Task{ID: "chat", Class: class, ReadySince: now}}}
	l.preemptMu.Lock()
	var running []sched.Running
	for id, ti := range l.ticking {
		running = append(running, sched.Running{Task: id, Slot: ti.Slot, Class: ti.Class, StartedAt: ti.StartedAt})
	}
	swaps := l.swaps
	l.preemptMu.Unlock()
	var slots []sched.Slot
	for _, r := range l.deps.Slots.Resident() {
		slots = append(slots, sched.Slot{ID: r.Slot})
	}
	for _, p := range sched.Preempt(l.deps.Params, now, cands, running, slots, swaps) {
		if p.Candidate != "chat" {
			continue
		}
		if !l.Preempt(p.Victim) {
			return ""
		}
		if !p.Reserved {
			l.preemptMu.Lock()
			l.swaps = sched.RecordSwap(l.deps.Params, now, l.swaps, p.Slot)
			l.preemptMu.Unlock()
		}
		if l.deps.Publish != nil {
			l.deps.Publish(p.Victim, "chat.preempt", map[string]string{
				"job":   p.Victim,
				"slot":  strconv.Itoa(p.Slot),
				"class": class,
			})
		}
		// Card m5-5f bumps the chat-preemption metric here.
		l.deps.Metrics.chatPreempted()
		return p.Victim
	}
	return ""
}

// chatOutcome maps one Chat return to the outcome label of
// jarvis_loop_chat_total (card m5-5f): ok for a nil error, busy for
// ErrChatBusy, canceled when the context ended (ctx.Err() on any path),
// and error for anything else.
func chatOutcome(ctx context.Context, err error) string {
	switch {
	case err == nil:
		return chatOutcomeOK
	case errors.Is(err, ErrChatBusy):
		return chatOutcomeBusy
	case errors.Is(err, ctx.Err()):
		return chatOutcomeCanceled
	default:
		return chatOutcomeError
	}
}

// Chat answers one chat request on a slot of its own, beside the build
// ticks (card m5-5d). class must be "chat" or "voice". The reply is
// capped at Config.ChatMaxTokens, its prefix is cached, and the slot is
// the manager's to choose. Chat waits for a slot for at most
// Config.ChatWaitMs (ErrChatBusy when none frees up, ctx.Err() when the
// context is done), then streams the reply through emit and releases the
// slot. It does not take the loop's mu for the stream, is not gated by
// LocalRunning, and writes nothing to the job store.
func (l *Loop) Chat(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) (ChatResult, error) {
	if !chatClasses[class] {
		l.deps.Metrics.chatDone(class, chatOutcomeError, 0)
		return ChatResult{}, fmt.Errorf("loop: chat class %q is not \"chat\" or \"voice\"", class)
	}
	// Shape the request for the chat path: cap the reply, cache the
	// prefix, and let the slot manager pick the slot (req.Slot is
	// ignored and overwritten below).
	if req.MaxTokens <= 0 || req.MaxTokens > l.deps.Config.ChatMaxTokens {
		req.MaxTokens = l.deps.Config.ChatMaxTokens
	}
	req.CachePrompt = true

	// Wait for a slot: the reserved chat slot first. When none is free,
	// chatPreempt is offered a chance to free one by preempting a build
	// tick (card m5-5e) before the next poll — once it has taken a
	// victim the calls stop, so a second poll cannot take a second tick
	// back while the first one is still giving its slot back. Time comes
	// from l.deps.Now.
	var (
		lease     slot.Lease
		preempted string
	)
	start := l.deps.Now()
	for {
		var err error
		lease, err = l.deps.Slots.AcquireChat(ctx, l.deps.Config.ChatSlot)
		if err == nil {
			break
		}
		if !errors.Is(err, slot.ErrNoSlot) {
			l.deps.Metrics.chatDone(class, chatOutcome(ctx, err), l.deps.Now().Sub(start))
			return ChatResult{}, err
		}
		if preempted == "" {
			preempted = l.chatPreempt(class)
		}
		if d := l.deps.Now().Sub(start); d >= time.Duration(l.deps.Config.ChatWaitMs)*time.Millisecond {
			l.deps.Metrics.chatDone(class, chatOutcomeBusy, d)
			return ChatResult{}, ErrChatBusy
		}
		select {
		case <-ctx.Done():
			l.deps.Metrics.chatDone(class, chatOutcomeCanceled, l.deps.Now().Sub(start))
			return ChatResult{}, ctx.Err()
		case <-time.After(l.chatPoll):
		}
	}
	waited := l.deps.Now().Sub(start)

	// The slot is ours: stream the reply and release the slot on every
	// path. On success it goes back with the reply's token count, so the
	// next turn of the conversation reuses the warm prefix; on any error
	// it goes back with 0, so the next chat does not trust a
	// half-written cache.
	req.Slot = lease.Slot
	stream, err := l.deps.Engine.Chat(ctx, req)
	if err != nil {
		l.deps.Slots.Release(lease, 0)
		l.deps.Metrics.chatDone(class, chatOutcome(ctx, err), waited)
		return ChatResult{}, err
	}
	var (
		prompt   int
		output   int
	)
	for {
		chunk, err := stream.Recv()
		if err != nil {
			stream.Close()
			l.deps.Slots.Release(lease, 0)
			l.deps.Metrics.chatDone(class, chatOutcome(ctx, err), waited)
			return ChatResult{}, err
		}
		if err := emit(chunk); err != nil {
			stream.Close()
			l.deps.Slots.Release(lease, 0)
			l.deps.Metrics.chatDone(class, chatOutcome(ctx, err), waited)
			return ChatResult{}, err
		}
		if chunk.Err != nil {
			// A mid-stream failure: the stream ends without a Done chunk.
			stream.Close()
			l.deps.Slots.Release(lease, 0)
			l.deps.Metrics.chatDone(class, chatOutcome(ctx, chunk.Err), waited)
			return ChatResult{}, chunk.Err
		}
		if chunk.Done {
			prompt, output = chunk.PromptTokens, chunk.OutputTokens
			break
		}
	}
	l.deps.Slots.Release(lease, prompt+output)
	l.deps.Metrics.chatDone(class, chatOutcomeOK, waited)
	return ChatResult{
		Slot:         lease.Slot,
		Warm:         lease.Warm,
		PromptTokens: prompt,
		OutputTokens: output,
		Waited:       waited,
		Preempted:    preempted,
	}, nil
}
