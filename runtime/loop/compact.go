// compact.go holds the pure decisions of compaction (card m8-3d, M8.3d):
// whether the tick compacts at all, where the keep window starts, and the
// transcript text the summary prompt receives. Only long-lived jobs
// compact: once the engine's measured context for the job reaches
// compact_at, the oldest messages are replaced by one summary and the
// snapshot and warm slot are dropped, so the next tick re-prefills from
// the compacted log. The wiring — the summary round and the snapshot and
// warm-slot drop — comes in a later card.
package loop

import (
	"encoding/json"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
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
