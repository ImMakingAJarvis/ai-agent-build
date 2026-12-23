package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Message is one chat message in the OpenAI shape, tool calls included.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Reasoning  string     `json:"reasoning_content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is one function call the model asked for.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Reply is a model turn and how much of the context it used.
type Reply struct {
	Message
	FinishReason string
	Tokens       int // prompt and answer together
}

// LLM is one chat model. Chat stops when ctx is cancelled: that is how a
// chat message or a call interrupts a plan.
type LLM interface {
	Chat(ctx context.Context, msgs []Message, tools []any, maxTokens int) (Reply, error)
}

// HTTPLLM is an OpenAI-compatible engine. It has no timeout of its own: at
// ten tokens a second a page takes many minutes, and the window bounds it.
type HTTPLLM struct {
	URL   string // base, with or without /v1
	Model string
	Key   string
	// Effort is sent as reasoning_effort; "none" turns thinking off, "" leaves
	// it to the model.
	Effort string
}

func (h HTTPLLM) Chat(ctx context.Context, msgs []Message, tools []any, maxTokens int) (Reply, error) {
	body := map[string]any{"model": h.Model, "messages": msgs, "max_tokens": maxTokens}
	if h.Effort != "" {
		body["reasoning_effort"] = h.Effort
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Reply{}, err
	}
	base := strings.TrimSuffix(strings.TrimRight(h.URL, "/"), "/v1")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return Reply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.Key != "" {
		req.Header.Set("Authorization", "Bearer "+h.Key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Reply{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 600))
		return Reply{}, fmt.Errorf("%s answered %d: %s", h.Model, resp.StatusCode, b)
	}
	var out struct {
		Choices []struct {
			Message      Message `json:"message"`
			FinishReason string  `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Reply{}, fmt.Errorf("%s: decode reply: %w", h.Model, err)
	}
	if len(out.Choices) == 0 {
		return Reply{}, fmt.Errorf("%s: reply has no choices", h.Model)
	}
	return Reply{Message: out.Choices[0].Message, FinishReason: out.Choices[0].FinishReason, Tokens: out.Usage.TotalTokens}, nil
}
