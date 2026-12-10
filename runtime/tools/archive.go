// read_archive (ELR-1, M8.1e, card m8-1e-read-archive): a finished task's
// transcript is its own messages.jsonl, kept in the task's job directory —
// that is the archive. read_archive renders it back into one capped tool
// result: every message as lines, optionally filtered by a case-insensitive
// substring, capped at the spill line limits.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// ReadArchive is the read_archive tool (card m8-1e-read-archive).
type ReadArchive struct {
	Store *agentjob.Store
}

// NewReadArchive wires the tool to the store.
func NewReadArchive(store *agentjob.Store) *ReadArchive {
	return &ReadArchive{Store: store}
}

func (ReadArchive) Spec() ops.Spec {
	return ops.Spec{
		Name: "read_archive",
		Description: "Read a finished task's transcript (its archive) back as one " +
			"capped result: the full message log, optionally filtered by a " +
			"case-insensitive substring",
		Schema: schema(map[string]any{
			"task_id": map[string]any{
				"type":        "string",
				"description": "the task (job) id whose transcript to read",
			},
			"query": map[string]any{
				"type":        "string",
				"description": "optional case-insensitive substring; only matching lines are returned",
			},
		}, "task_id"),
		Class:      ops.Quick,
		ExpectFast: true,
	}
}

// archiveAssistant is the JSON object the loop stores as an assistant
// message's content (runtime/loop's assistantContent): the reply text and
// the tool calls it made.
type archiveAssistant struct {
	Content   string        `json:"content"`
	ToolCalls []archiveCall `json:"tool_calls"`
}

// archiveCall is one tool call in an assistant message's content.
type archiveCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// archiveTool is the JSON object the loop stores as a tool message's
// content (runtime/loop's toolContent): which call it answers and the
// text the model reads.
type archiveTool struct {
	ToolCallID string `json:"tool_call_id"`
	Content    string `json:"content"`
}

// Run renders the task's transcript to one capped result. A bad id (empty,
// or with a path in it) and an unknown task are failed results; otherwise
// the output is the transcript's lines — filtered by query when given,
// capped at searchMax lines, each cut to spillLineChars runes — joined
// with "\n". When the cap cut lines, the result ends with "… (N more
// lines)".
func (t *ReadArchive) Run(_ context.Context, c ops.Call, _ func()) ops.Result {
	var a struct {
		TaskID string `json:"task_id"`
		Query  string `json:"query"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return fail(fmt.Errorf("read_archive args: %w", err))
	}
	if !agentjob.ValidID(a.TaskID) {
		return fail(errors.New("bad task id"))
	}
	if _, err := t.Store.Get(a.TaskID); err != nil {
		return fail(errors.New("no such task"))
	}
	msgs, err := t.Store.Messages(a.TaskID)
	if err != nil {
		return fail(err)
	}

	lines := archiveLines(msgs)
	if a.Query != "" {
		q := strings.ToLower(a.Query)
		filtered := []string{}
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l), q) {
				filtered = append(filtered, l)
			}
		}
		lines = filtered
	}
	if len(lines) == 0 {
		if a.Query != "" {
			return done("(no matches)")
		}
		return done("(empty transcript)")
	}
	if len(lines) > searchMax {
		more := len(lines) - searchMax
		lines = lines[:searchMax]
		lines = append(lines, fmt.Sprintf("… (%d more lines)", more))
	}
	cut := make([]string, len(lines))
	for i, l := range lines {
		cut[i] = cutLine(l)
	}
	return done(strings.Join(cut, "\n"))
}

// archiveLines renders a task's message log to lines: a user message as
// its text, an assistant message as its content plus one "tool_call:
// <name> <args>" line per call, a tool message as its content. A message
// whose content is not the expected shape renders as its raw text, so a
// log line never vanishes.
func archiveLines(msgs []agentjob.LoopMessage) []string {
	lines := []string{}
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			var a archiveAssistant
			if err := json.Unmarshal(m.Content, &a); err != nil {
				lines = append(lines, splitLines(string(m.Content))...)
				continue
			}
			lines = append(lines, splitLines(a.Content)...)
			for _, tc := range a.ToolCalls {
				lines = append(lines,
					fmt.Sprintf("tool_call: %s %s", tc.Name, compactArgs(tc.Arguments)))
			}
		case "tool":
			var tc archiveTool
			if err := json.Unmarshal(m.Content, &tc); err != nil {
				lines = append(lines, splitLines(string(m.Content))...)
				continue
			}
			lines = append(lines, splitLines(tc.Content)...)
		default: // user and any other role: its text
			lines = append(lines, splitLines(messageText(m.Content))...)
		}
	}
	return lines
}

// messageText returns a message's content as plain text: a JSON string as
// the string itself, anything else as its raw text.
func messageText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

// compactArgs renders a tool call's arguments as one line: compacted JSON,
// trimmed (a call with no arguments reads as an empty string).
func compactArgs(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return s
	}
	return b.String()
}
