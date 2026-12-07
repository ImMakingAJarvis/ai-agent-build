// Package api is loopd's HTTP layer (M4.1). This file (card m5-5g,
// M5.5g) adds POST /v1/chat: the HTTP endpoint callers use, in the
// OpenAI chat-completions shape, so a caller that talks to llama.cpp's
// /v1/chat/completions today changes one URL, not its parsing. The body
// is mapped to engine.ChatRequest and the reply is streamed through
// Deps.Chat (cmd/loopd wires it to Loop.Chat, card m5-5i). This card
// serves the non-streamed reply (stream false or absent). Every string
// in the reply passes the Server's redactor like the other routes; the
// request's context is the client's, so a client that disconnects
// cancels the chat.
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// ErrChatBusy is the api-package sentinel for "no slot for chat right
// now": the reply is 503 with Retry-After: 2. cmd/loopd maps
// loop.ErrChatBusy onto it (card m5-5i); this package does not import
// runtime/loop, so the handler matches with errors.Is against this
// sentinel.
var ErrChatBusy = errors.New("api: chat is busy")

// chatBodyMaxBytes is the default cap on the POST /v1/chat body (256
// KiB); Deps.ChatMaxBytes of 0 means this.
const chatBodyMaxBytes int64 = 262144

// chatRoles are the message roles POST /v1/chat accepts.
var chatRoles = map[string]bool{"system": true, "user": true, "assistant": true, "tool": true}

// chatRequest is the body of POST /v1/chat, in the OpenAI
// chat-completions shape. Unknown fields (model, id_slot, cache_prompt —
// what a llama.cpp client sends today) are ignored.
type chatRequest struct {
	Messages           []chatRequestMessage `json:"messages"`
	Tools              []chatRequestTool    `json:"tools"`
	MaxTokens          int                  `json:"max_tokens"`
	Stream             bool                 `json:"stream"`
	Class              string               `json:"class"`
	ChatTemplateKwargs struct {
		EnableThinking bool `json:"enable_thinking"`
	} `json:"chat_template_kwargs"`
}

// chatRequestMessage is one message in the request.
type chatRequestMessage struct {
	Role       string                `json:"role"`
	Content    string                `json:"content"`
	ToolCalls  []chatRequestToolCall `json:"tool_calls"`
	ToolCallID string                `json:"tool_call_id"`
}

// chatRequestToolCall is a tool invocation on an assistant message.
// Arguments is raw JSON: the OpenAI shape carries it as a JSON string,
// and an object is accepted too (decodeToolCallArguments).
type chatRequestToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

// chatRequestTool is one declared tool (type "function").
type chatRequestTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

// toEngineRequest maps the request to engine.ChatRequest: messages 1:1
// (a tool call's arguments in its string form is decoded to its
// contents), tools to ToolSpec, MaxTokens, and Thinking from
// chat_template_kwargs.enable_thinking. Slot stays 0: the loop lets its
// slot manager choose the slot.
func (in chatRequest) toEngineRequest() engine.ChatRequest {
	msgs := make([]engine.Message, 0, len(in.Messages))
	for _, m := range in.Messages {
		var calls []engine.ToolCall
		for _, tc := range m.ToolCalls {
			calls = append(calls, engine.ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: decodeToolCallArguments(tc.Function.Arguments),
			})
		}
		msgs = append(msgs, engine.Message{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  calls,
			ToolCallID: m.ToolCallID,
		})
	}
	tools := make([]engine.ToolSpec, 0, len(in.Tools))
	for _, t := range in.Tools {
		tools = append(tools, engine.ToolSpec{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Schema:      t.Function.Parameters,
		})
	}
	return engine.ChatRequest{
		Messages:  msgs,
		Tools:     tools,
		MaxTokens: in.MaxTokens,
		Thinking:  in.ChatTemplateKwargs.EnableThinking,
	}
}

// decodeToolCallArguments turns the wire form of a request tool call's
// arguments into the raw JSON the engine carries: a value that is a JSON
// string (the OpenAI shape) is decoded to its contents, a value that is
// already a JSON object is kept, and a missing or null value becomes the
// empty object.
func decodeToolCallArguments(a json.RawMessage) json.RawMessage {
	if len(a) == 0 || string(a) == "null" {
		return json.RawMessage("{}")
	}
	var s string
	if err := json.Unmarshal(a, &s); err == nil {
		if s == "" {
			return json.RawMessage("{}")
		}
		return json.RawMessage(s)
	}
	return a
}

// chatReply is the non-streamed reply, in the OpenAI chat.completion
// shape.
type chatReply struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"`
	Choices []chatChoice `json:"choices"`
	Usage   chatUsage    `json:"usage"`
}

// chatChoice is one choice in the reply; the non-streamed reply carries
// exactly one, at index 0.
type chatChoice struct {
	Index        int              `json:"index"`
	Message      chatReplyMessage `json:"message"`
	FinishReason string           `json:"finish_reason"`
}

// chatReplyMessage is the assistant message in the reply. ToolCalls is
// absent from the JSON when the reply made no tool calls.
type chatReplyMessage struct {
	Role      string              `json:"role"`
	Content   string              `json:"content"`
	ToolCalls []chatReplyToolCall `json:"tool_calls,omitempty"`
}

// chatReplyToolCall is a tool call in the reply; arguments is a JSON
// string, the OpenAI shape.
type chatReplyToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// chatUsage is the token counts of one reply.
type chatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// newChatID builds the reply id: "chat-" + 8 hex chars of crypto/rand.
func newChatID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("api: chat id: %w", err)
	}
	return "chat-" + hex.EncodeToString(b[:]), nil
}

// handleChat serves POST /v1/chat (card m5-5g): one chat turn in the
// OpenAI chat-completions shape. It maps the body to
// engine.ChatRequest, streams the reply through Deps.Chat and answers
// the non-streamed reply (stream false or absent).
//
// Errors (JSON {"error": "..."}): 400 invalid JSON, empty messages, a
// message with an unknown role, a class that is not "chat" or "voice";
// 413 a body over ChatMaxBytes; 503 with Retry-After: 2 when Chat
// returns ErrChatBusy; 502 {"error":"engine: <msg>"} for any other
// error before the first byte. A server without Deps.Chat answers 503
// {"error":"chat is not served"}.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	if s.deps.Chat == nil {
		httpError(w, http.StatusServiceUnavailable, "chat is not served")
		return
	}
	limit := chatBodyMaxBytes
	if s.deps.ChatMaxBytes > 0 {
		limit = s.deps.ChatMaxBytes
	}
	// Read up to one byte past the cap: more than limit bytes is 413
	// (net/http exposes no sentinel for the body-too-large error, so the
	// limit is enforced here rather than by a limiting reader).
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		httpError(w, http.StatusBadRequest, "read body: %v", err)
		return
	}
	if int64(len(body)) > limit {
		httpError(w, http.StatusRequestEntityTooLarge, "body too large")
		return
	}
	var in chatRequest
	if err := json.Unmarshal(body, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	if len(in.Messages) == 0 {
		httpError(w, http.StatusBadRequest, "messages must not be empty")
		return
	}
	for _, m := range in.Messages {
		if !chatRoles[m.Role] {
			httpError(w, http.StatusBadRequest, "unknown role %q", m.Role)
			return
		}
	}
	class := in.Class
	if class == "" {
		class = "chat"
	}
	if class != "chat" && class != "voice" {
		httpError(w, http.StatusBadRequest, "class must be \"chat\" or \"voice\"")
		return
	}
	// Collect the reply: the streamed text, and the Done chunk's
	// Message and token counts.
	var (
		text   strings.Builder
		final  *engine.Message
		prompt int
		output int
	)
	err = s.deps.Chat(r.Context(), class, in.toEngineRequest(), func(chunk engine.Chunk) error {
		text.WriteString(chunk.Text)
		if chunk.Done {
			final = chunk.Message
			prompt = chunk.PromptTokens
			output = chunk.OutputTokens
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrChatBusy) {
			w.Header().Set("Retry-After", "2")
			httpError(w, http.StatusServiceUnavailable, "chat is busy")
			return
		}
		httpError(w, http.StatusBadGateway, "engine: %v", err)
		return
	}
	msg := &engine.Message{Content: text.String()}
	if final != nil {
		msg = final
	}
	finish := "stop"
	var calls []chatReplyToolCall
	if len(msg.ToolCalls) > 0 {
		finish = "tool_calls"
		for _, tc := range msg.ToolCalls {
			c := chatReplyToolCall{ID: tc.ID, Type: "function"}
			c.Function.Name = tc.Name
			c.Function.Arguments = string(tc.Arguments)
			calls = append(calls, c)
		}
	}
	id, err := newChatID()
	if err != nil {
		httpError(w, http.StatusInternalServerError, "chat id: %v", err)
		return
	}
	s.writeJSON(w, chatReply{
		ID:     id,
		Object: "chat.completion",
		Choices: []chatChoice{{
			Index: 0,
			Message: chatReplyMessage{
				Role:      "assistant",
				Content:   msg.Content,
				ToolCalls: calls,
			},
			FinishReason: finish,
		}},
		Usage: chatUsage{
			PromptTokens:     prompt,
			CompletionTokens: output,
			TotalTokens:      prompt + output,
		},
	})
}
