// Package reviewlocal is the offline PR reviewer: an OpenAI-compatible chat client for the planner engine and a fixed, worktree-confined tool set. There is no shell or web tool here.
package reviewlocal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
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

const (
	chatRequestTimeout   = 30 * time.Minute
	maxChatResponseBytes = 1 << 20
)

// Client is the OpenAI-compatible engine the local reviewer talks to. Chat
// bounds each request and successful response; the planning window still bounds
// the whole review. Key stays empty in production: the planner engine has no auth.
type Client struct {
	URL   string
	Model string
	Key   string
	// HTTP is nil by default and means a plain client. Without a Timeout of
	// its own it gets chatRequestTimeout.
	HTTP *http.Client
}

// httpClient returns the injected client, or a default one. A client without
// its own timeout gets chatRequestTimeout, so every request stays bounded; the
// injected client is copied, never changed.
func (c Client) httpClient() *http.Client {
	var hc http.Client
	if c.HTTP != nil {
		hc = *c.HTTP
	}
	if hc.Timeout == 0 {
		hc.Timeout = chatRequestTimeout
	}
	return &hc
}

func (c Client) Chat(ctx context.Context, msgs []Message, tools []any, maxTokens int) (Reply, error) {
	body := map[string]any{"model": c.Model, "messages": msgs, "max_tokens": maxTokens}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Reply{}, err
	}
	base := strings.TrimSuffix(strings.TrimRight(c.URL, "/"), "/v1")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return Reply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Reply{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 600))
		return Reply{}, fmt.Errorf("%s answered %d: %s", c.Model, resp.StatusCode, b)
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
	rawResponse, err := io.ReadAll(io.LimitReader(resp.Body, maxChatResponseBytes+1))
	if err != nil {
		return Reply{}, fmt.Errorf("%s: read reply: %w", c.Model, err)
	}
	if len(rawResponse) > maxChatResponseBytes {
		return Reply{}, fmt.Errorf("%s: reply exceeds %d bytes", c.Model, maxChatResponseBytes)
	}
	if err := json.Unmarshal(rawResponse, &out); err != nil {
		return Reply{}, fmt.Errorf("%s: decode reply: %w", c.Model, err)
	}
	if len(out.Choices) == 0 {
		return Reply{}, fmt.Errorf("%s: reply has no choices", c.Model)
	}
	return Reply{Message: out.Choices[0].Message, FinishReason: out.Choices[0].FinishReason, Tokens: out.Usage.TotalTokens}, nil
}
