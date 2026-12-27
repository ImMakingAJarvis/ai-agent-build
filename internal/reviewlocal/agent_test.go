package reviewlocal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const reviewTestVerdict = "```review-verdict\n{\"verdict\":\"approve\",\"summary\":\"The change is sound.\",\"comments\":[]}\n```"

type reviewTestRequest struct {
	msgs      []Message
	tools     []any
	maxTokens int
}

// scriptedReviewChat plays back replies and keeps a copy of every request.
type scriptedReviewChat struct {
	replies    []Reply
	requests   []reviewTestRequest
	repeatLast bool
	calls      int
}

func (s *scriptedReviewChat) Chat(ctx context.Context, msgs []Message, tools []any, maxTokens int) (Reply, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	copied := make([]Message, len(msgs))
	for i, msg := range msgs {
		copied[i] = msg
		copied[i].ToolCalls = append([]ToolCall(nil), msg.ToolCalls...)
	}
	s.requests = append(s.requests, reviewTestRequest{
		msgs: copied, tools: append([]any(nil), tools...), maxTokens: maxTokens,
	})
	if len(s.replies) == 0 {
		return Reply{}, errors.New("no scripted reply")
	}
	index := s.calls
	if index >= len(s.replies) {
		if !s.repeatLast {
			return Reply{}, errors.New("no scripted reply")
		}
		index = len(s.replies) - 1
	}
	s.calls++
	return s.replies[index], nil
}

func reviewTestCall(id, name, args string) ToolCall {
	c := ToolCall{ID: id, Type: "function"}
	c.Function.Name, c.Function.Arguments = name, args
	return c
}

func reviewTestReply(content string, tokens int, calls ...ToolCall) Reply {
	return Reply{Message: Message{Content: content, ToolCalls: calls}, Tokens: tokens}
}

func reviewTestAgent(root string, chat Chat) *Agent {
	return &Agent{Model: chat, Tools: &Runner{Worktree: root, ReadOnly: true}}
}

func TestAgentReview(t *testing.T) {
	t.Run("read then verdict", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}"), 0o644); err != nil {
			t.Fatal(err)
		}
		chat := &scriptedReviewChat{replies: []Reply{
			reviewTestReply("", 10, reviewTestCall("read", "read_file", `{"path":"main.go"}`)),
			reviewTestReply(reviewTestVerdict, 20),
		}}
		agent := reviewTestAgent(root, chat)
		got, err := agent.Review(context.Background(), 7, "feat/review")
		if err != nil || got != reviewTestVerdict {
			t.Fatalf("Review = %q, %v; want the verdict", got, err)
		}
		if len(chat.requests) != 2 {
			t.Fatalf("requests = %d, want 2", len(chat.requests))
		}
		first := chat.requests[0]
		if first.msgs[0].Role != "system" || first.msgs[0].Content != Rules(true) {
			t.Errorf("first system message = %+v, want Rules(true)", first.msgs[0])
		}
		if first.maxTokens != maxTurnTokens {
			t.Errorf("max tokens = %d, want %d", first.maxTokens, maxTurnTokens)
		}
		var tool *Message
		for i := range chat.requests[1].msgs {
			if chat.requests[1].msgs[i].Role == "tool" {
				tool = &chat.requests[1].msgs[i]
				break
			}
		}
		if tool == nil {
			t.Fatal("second request has no tool result")
		}
		for _, want := range []string{"main.go, lines 1-3 of 3", "1\tpackage main", "3\tfunc main() {}"} {
			if !strings.Contains(tool.Content, want) {
				t.Errorf("tool result %q does not contain %q", tool.Content, want)
			}
		}
	})

	t.Run("path escape becomes a tool error", func(t *testing.T) {
		root := t.TempDir()
		chat := &scriptedReviewChat{replies: []Reply{
			reviewTestReply("", 10, reviewTestCall("escape", "read_file", `{"path":"../escape.txt"}`)),
			reviewTestReply(reviewTestVerdict, 20),
		}}
		agent := reviewTestAgent(root, chat)
		got, err := agent.Review(context.Background(), 8, "feat/review")
		if err != nil || got != reviewTestVerdict {
			t.Fatalf("Review = %q, %v; want the verdict", got, err)
		}
		if len(chat.requests) != 2 {
			t.Fatalf("requests = %d, want 2", len(chat.requests))
		}
		var content string
		for _, msg := range chat.requests[1].msgs {
			if msg.Role == "tool" {
				content = msg.Content
			}
		}
		if !strings.HasPrefix(content, "error:") || !strings.Contains(content, "outside the worktree") {
			t.Errorf("tool result = %q, want a worktree error", content)
		}
	})

	t.Run("unknown tool is refused by name", func(t *testing.T) {
		root := t.TempDir()
		chat := &scriptedReviewChat{replies: []Reply{
			reviewTestReply("", 10, reviewTestCall("web", "web_fetch", `{}`)),
			reviewTestReply(reviewTestVerdict, 20),
		}}
		agent := reviewTestAgent(root, chat)
		got, err := agent.Review(context.Background(), 9, "feat/review")
		if err != nil || got != reviewTestVerdict {
			t.Fatalf("Review = %q, %v; want the verdict", got, err)
		}
		var content string
		for _, msg := range chat.requests[1].msgs {
			if msg.Role == "tool" {
				content = msg.Content
			}
		}
		if !strings.Contains(content, `error: there is no tool named "web_fetch"`) {
			t.Errorf("tool result = %q, want the unknown-tool refusal", content)
		}
	})

	t.Run("tool loop is bounded", func(t *testing.T) {
		root := t.TempDir()
		chat := &scriptedReviewChat{
			replies:    []Reply{reviewTestReply("", 1, reviewTestCall("loop", "list_dir", `{"path":"."}`))},
			repeatLast: true,
		}
		agent := reviewTestAgent(root, chat)
		_, err := agent.Review(context.Background(), 10, "feat/review")
		if err == nil || !strings.Contains(err.Error(), "did not finish after 40 turns") {
			t.Fatalf("error = %v, want the 40-turn bound", err)
		}
		if chat.calls != maxTurns {
			t.Errorf("chat calls = %d, want %d", chat.calls, maxTurns)
		}
	})

	t.Run("context room refusal", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		chat := &scriptedReviewChat{replies: []Reply{
			reviewTestReply("", 800, reviewTestCall("read", "read_file", `{"path":"main.go"}`)),
			reviewTestReply(reviewTestVerdict, 20),
		}}
		var logs []string
		agent := reviewTestAgent(root, chat)
		agent.ContextTokens = 1000
		agent.Log = func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		}
		_, err := agent.Review(context.Background(), 11, "feat/review")
		if err == nil || !strings.Contains(err.Error(), "outgrew") {
			t.Fatalf("error = %v, want the context guard to stop the next turn", err)
		}
		if !strings.Contains(strings.Join(logs, "\n"), "error: no room left for reading. Write the verdict now.") {
			t.Errorf("log = %q, want the no-room tool refusal", strings.Join(logs, "\n"))
		}
	})

	t.Run("cut off JSON is repaired", func(t *testing.T) {
		root := t.TempDir()
		broken := reviewTestCall("broken", "read_file", `{"path":"main.go"`)
		chat := &scriptedReviewChat{replies: []Reply{
			reviewTestReply("", 10, broken),
			reviewTestReply(reviewTestVerdict, 20),
		}}
		agent := reviewTestAgent(root, chat)
		got, err := agent.Review(context.Background(), 12, "feat/review")
		if err != nil || got != reviewTestVerdict {
			t.Fatalf("Review = %q, %v; want the verdict", got, err)
		}
		var content string
		for _, msg := range chat.requests[1].msgs {
			if msg.Role == "tool" {
				content = msg.Content
			}
		}
		if !strings.Contains(content, "was cut off or was not valid JSON") {
			t.Errorf("tool result = %q, want the cut-off error", content)
		}
		for _, msg := range chat.requests[1].msgs {
			for _, call := range msg.ToolCalls {
				if call.Function.Arguments != "{}" {
					t.Errorf("sent back unrepaired arguments %q", call.Function.Arguments)
				}
			}
		}
	})
}
