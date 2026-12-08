// compact.go is the compaction of long-lived conversations (cards
// m8-3d, m8-3e; M8.3d, M8.3e). The pure decisions — whether the tick
// compacts at all, where the keep window starts, and the transcript
// text the summary prompt receives — sit beside the wiring: the summary
// round, the rewritten log, and the snapshot and warm-slot drop. Only
// long-lived jobs compact: once the engine's measured context for the
// job reaches compact_at, the oldest messages are replaced by one
// summary, so the tick's continuing ask re-prefills from the compacted
// log.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// shouldCompact reports whether the job's conversation has grown past
// CompactAt and the job is marked long-lived.
func shouldCompact(cfg config.Config, job agentjob.Job) bool {
	if cfg.CompactAt <= 0 {
		return false
	}
	if !job.Spec.IsLongLived() {
		return false
	}
	// The context size the engine measured for the job's most recent
	// tick — the State field the tick records after each Chat — not a
	// sum of the per-message Tokens.
	return job.State.Tokens >= cfg.CompactAt
}

// splitPoint is the index of the first message the compaction keeps: the
// last CompactKeep messages, walked back while the message at the split
// is a tool result, so the kept tail never starts with a tool message
// (a tool result without its assistant call is an invalid conversation).
// Zero means nothing can be kept.
func splitPoint(msgs []agentjob.LoopMessage, keep int) int {
	b := len(msgs) - keep
	if b < 0 {
		b = 0
	}
	for b > 0 && msgs[b].Role == "tool" {
		b--
	}
	return b
}

// maxTranscriptRunes caps one message's text in the summary prompt.
const maxTranscriptRunes = 2000

// truncationMarker marks a message's text cut by capTranscript.
const truncationMarker = "...[truncated]"

// renderTranscript is the text the summary prompt receives: one
// 'ROLE: text' line per message, in order.
func renderTranscript(msgs []agentjob.LoopMessage) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(strings.ToUpper(m.Role))
		b.WriteString(": ")
		b.WriteString(capTranscript(messageText(m)))
		b.WriteByte('\n')
	}
	return b.String()
}

// messageText is one message reduced to the text the summary prompt
// receives: a user message's plain string, an assistant message's reply
// text plus the names of the tool calls it carries, a tool message's
// result. Content in an unexpected shape falls back to its raw bytes, so
// a log line never loses its text.
func messageText(m agentjob.LoopMessage) string {
	switch m.Role {
	case "user":
		var s string
		if err := json.Unmarshal(m.Content, &s); err != nil {
			return string(m.Content)
		}
		return s
	case "assistant":
		var a assistantContent
		if err := json.Unmarshal(m.Content, &a); err != nil {
			// A content that is a bare JSON string is a plain answer
			// with no tool calls — the same fallback the re-prefill
			// uses.
			var s string
			if serr := json.Unmarshal(m.Content, &s); serr != nil {
				return string(m.Content)
			}
			return s
		}
		text := a.Content
		names := make([]string, 0, len(a.ToolCalls))
		for _, tc := range a.ToolCalls {
			names = append(names, tc.Name)
		}
		if len(names) > 0 {
			if text != "" {
				text += " "
			}
			text += "(calls: " + strings.Join(names, ", ") + ")"
		}
		return text
	case "tool":
		var tc toolContent
		if err := json.Unmarshal(m.Content, &tc); err != nil {
			return string(m.Content)
		}
		return tc.Content
	default:
		return string(m.Content)
	}
}

// capTranscript cuts text to maxTranscriptRunes runes, marking the cut.
func capTranscript(s string) string {
	r := []rune(s)
	if len(r) <= maxTranscriptRunes {
		return s
	}
	return string(r[:maxTranscriptRunes]) + truncationMarker
}

// compactSummaryPrompt is the fixed prompt of the summary round (card
// m8-3e, M8.3e): it asks the model to compress the dropped head of a
// long-lived job's conversation into the note the job continues from.
const compactSummaryPrompt = `The conversation of a long-running job is being compacted so it can continue in a smaller context. The messages below are the oldest part of the conversation; your reply will replace them in the job's log. Summarize them so the job can continue: the goal, the decisions made, the files touched, the current state, and the open threads. At most 400 words.`

// compactIfNeeded compacts the job's conversation when it has grown
// past CompactAt (card m8-3e, M8.3e): the oldest messages are replaced
// by one summary, and the job's snapshot and warm slot are invalidated,
// so the tick's continuing ask re-prefills the compacted conversation
// cold. It reports whether it compacted, so the tick can rebuild its
// checkpoint from the post-compaction state. A job that needs no
// compaction — not tagged, CompactAt off, below the threshold, or a
// log shorter than the keep window — is left alone. Any failure,
// including an empty summary, is returned before the second write: the
// log is either untouched or fully rewritten, and the tick's caller
// rolls the tick back, so the next tick retries on the same log.
func (l *Loop) compactIfNeeded(ctx context.Context, jobID string, eng engine.Engine, slots *slot.Manager, lease slot.Lease) (bool, error) {
	job, err := l.deps.Store.Get(jobID)
	if err != nil {
		return false, err
	}
	if !shouldCompact(l.deps.Config, job) {
		return false, nil
	}
	saved, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return false, err
	}
	b := splitPoint(saved, l.deps.Config.CompactKeep)
	if b == 0 {
		// The log is shorter than the keep window: nothing to summarize
		// yet — the job keeps growing until it has more.
		return false, nil
	}
	summary, outTok, err := l.summarize(ctx, eng, lease.Slot, saved[:b])
	if err != nil {
		return false, err
	}
	// The new log: the summary as one user message at the front,
	// carrying the summary round's output tokens, then the kept tail.
	// ReplaceMessages renumbers the Seq from 1 and writes the file
	// atomically.
	head, err := json.Marshal("[runtime] compacted summary of the first " + strconv.Itoa(b) + " messages: " + summary)
	if err != nil {
		return false, err
	}
	newLog := make([]agentjob.LoopMessage, 0, len(saved)-b+1)
	newLog = append(newLog, agentjob.LoopMessage{Role: "user", Content: head, Tokens: outTok})
	newLog = append(newLog, saved[b:]...)
	if err := l.deps.Store.ReplaceMessages(jobID, newLog); err != nil {
		return false, err
	}
	// Invalidate the snapshot: the snapshot file and the slot's KV
	// cache hold the pre-compaction conversation, which no longer
	// matches the log. The reference is cleared by the stale-drop
	// convention — the same empty reference the slot manager records —
	// so the next acquisition finds nothing to restore.
	st := job.State
	st.Snapshot = &agentjob.SnapshotRef{}
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return false, err
	}
	// Forget the manager's warm record and erase the engine's slot: the
	// slot still holds the pre-compaction conversation, and the
	// tick's continuing ask re-prefills the compacted conversation
	// cold.
	slots.Forget(jobID)
	if err := eng.EraseSlot(ctx, lease.Slot); err != nil {
		return false, err
	}
	l.deps.Metrics.countCompaction()
	return true, nil
}

// summarize runs the compaction's summary round: the fixed prompt plus
// the transcript of msgs, in slotNum, with no tools and no prompt
// cache — a one-off round that must not touch the job's conversation
// prefix. It reads the stream to the Done chunk and returns the
// chunk's Message content and the round's output tokens. An empty
// summary is an error: the dropped head would be lost without its
// replacement.
func (l *Loop) summarize(ctx context.Context, eng engine.Engine, slotNum int, msgs []agentjob.LoopMessage) (string, int, error) {
	stream, err := eng.Chat(ctx, engine.ChatRequest{
		Slot: slotNum,
		Messages: []engine.Message{
			{Role: "system", Content: compactSummaryPrompt},
			{Role: "user", Content: renderTranscript(msgs)},
		},
		CachePrompt: false,
	})
	if err != nil {
		return "", 0, err
	}
	defer stream.Close()

	var (
		summary string
		outTok  int
		done    bool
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
				summary = ch.Message.Content
			}
			outTok = ch.OutputTokens
			done = true
		case errors.Is(rerr, io.EOF):
			err = errors.New("engine: stream ended before the done chunk")
		}
		if err != nil || done {
			break
		}
	}
	if err != nil {
		return "", 0, err
	}
	if strings.TrimSpace(summary) == "" {
		return "", 0, errors.New("loop: the compaction summary is empty")
	}
	return summary, outTok, nil
}
