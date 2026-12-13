package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// slotChatRequest is the /v1/chat/completions body for a request pinned to
// a llama.cpp parallel slot. id_slot is a llama.cpp server extension: the
// request is served only by that slot, never by the work slot.
type slotChatRequest struct {
	Model              string         `json:"model"`
	Messages           []ChatMessage  `json:"messages"`
	Stream             bool           `json:"stream"`
	MaxTokens          int            `json:"max_tokens,omitempty"`
	IDSlot             int            `json:"id_slot"`
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
}

// chatSlotMaxTokens caps chat-slot replies. Chat answers are short; the cap
// also covers the model's thinking tokens.
const chatSlotMaxTokens = 1024

// runtimeChatTimeout is the default timeout for one chat to the runtime
// (loopd), card m5-5j. A runtime call is a fast local hop; it must not hang
// a reply, and any failure falls back to the engine. A test shortens it via
// Client.RuntimeTimeout.
const runtimeChatTimeout = 15 * time.Second

// runtimeChatRequest is the body for POST /v1/chat on the runtime (loopd),
// card m5-5j. The runtime chooses its own slot and ignores the model, so
// neither is sent — only what the runtime's /v1/chat reads.
type runtimeChatRequest struct {
	Messages           []ChatMessage  `json:"messages"`
	MaxTokens          int            `json:"max_tokens"`
	Stream             bool           `json:"stream"`
	Class              string         `json:"class"`
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs"`
}

// ChatSlot is Chat pinned to a llama.cpp parallel slot (id_slot). Chat
// traffic — replies to Nathan — uses this so it runs on the reserved chat
// slot and never queues behind the work slot's long requests, and the
// work slot's round is never delayed by a chat reply.
//
// When a runtime is configured (Client.RuntimeURL set, card m5-5j) the chat
// is first sent to the runtime's /v1/chat; on any failure — connection
// refused, a timeout, a non-200 status, or an empty reply — it logs one
// line and falls through to the direct engine path below. That path is
// unchanged, so a caller that already falls back to the iGPU keeps doing
// exactly that when the engine path fails too.
//
// A zero or negative idSlot disables pinning (any idle slot).
func (c *Client) ChatSlot(model string, messages []ChatMessage, idSlot int) (string, error) {
	if c.RuntimeURL != "" {
		reply, err := c.chatRuntime(model, messages)
		if err == nil && reply != "" {
			return reply, nil
		}
		if err == nil {
			err = errors.New("empty reply")
		}
		fmt.Fprintf(os.Stderr, "models: runtime chat failed (%v), using the engine\n", err)
	}

	req := slotChatRequest{
		Model:     model,
		Messages:  messages,
		Stream:    false,
		MaxTokens: chatSlotMaxTokens,
		IDSlot:    idSlot,
		// Voice/Discord chat: thinking off so replies stay short.
		ChatTemplateKwargs: map[string]any{"enable_thinking": false},
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshal slot chat request: %w", err)
	}

	// Strata (the brain since 2026-12-08) guards every /v1/* path with its
	// Bearer check, so the engine path carries the key like Client.Chat
	// does — without it the call comes back 401 "missing or wrong API key".
	httpReq, err := http.NewRequest(http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build slot chat request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	c.authorize(httpReq)
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("POST /v1/chat/completions: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("/v1/chat/completions returned %d: %s", resp.StatusCode, b)
	}

	var cr ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return "", fmt.Errorf("decode chat response: %w", err)
	}
	if len(cr.Choices) == 0 {
		return "", errors.New("chat response had no choices")
	}
	return cr.Choices[0].Message.Content, nil
}

// chatRuntime sends one chat to the runtime (loopd) POST /v1/chat and
// returns the reply's content, card m5-5j. It uses the Client's runtime
// fields: RuntimeURL for the address, RuntimeToken for the bearer header
// (never logged), RuntimeClass for the request's class, and RuntimeTimeout
// (15 s default) for the request. It parses choices[0].message.content
// like ChatSlot. Any transport, status, or decode error is returned so the
// caller (ChatSlot) can fall back to the engine.
func (c *Client) chatRuntime(model string, messages []ChatMessage) (string, error) {
	req := runtimeChatRequest{
		Messages:  messages,
		MaxTokens: chatSlotMaxTokens,
		Stream:    false,
		Class:     c.RuntimeClass,
		// Voice/Discord chat: thinking off so replies stay short.
		ChatTemplateKwargs: map[string]any{"enable_thinking": false},
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshal runtime chat request: %w", err)
	}

	timeout := c.RuntimeTimeout
	if timeout <= 0 {
		timeout = runtimeChatTimeout
	}
	httpReq, err := http.NewRequest(http.MethodPost, c.RuntimeURL+"/v1/chat", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build runtime chat request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.RuntimeToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.RuntimeToken)
	}

	resp, err := (&http.Client{Timeout: timeout}).Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("POST /v1/chat: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("/v1/chat returned %d: %s", resp.StatusCode, b)
	}

	var cr ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return "", fmt.Errorf("decode runtime chat response: %w", err)
	}
	if len(cr.Choices) == 0 {
		return "", errors.New("runtime chat response had no choices")
	}
	return cr.Choices[0].Message.Content, nil
}

// RuntimeFromEnv reports the runtime (loopd) routing for a Client, card
// m5-5j: the URL from LOOPD_URL (empty when unset) and the bearer token
// from the file named by LOOPD_TOKEN_FILE (trimmed; empty when unset or
// unreadable). The token is never logged. A caller that wants the runtime
// sets Client.RuntimeURL and Client.RuntimeToken from this.
func RuntimeFromEnv() (url, token string) {
	url = os.Getenv("LOOPD_URL")
	if f := os.Getenv("LOOPD_TOKEN_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			token = strings.TrimSpace(string(b))
		}
	}
	return url, token
}

// defaultChatSlot is the reserved chat slot when CHAT_SLOT_ID is unset.
// Slot 0 is the work slot; slot 1 is the reserved chat slot.
const defaultChatSlot = 1

// ChatSlotFromEnv returns the reserved chat slot: CHAT_SLOT_ID when it
// names a positive slot, otherwise the default (1). Every pinned caller
// (jarvis-reply, worker/planworker planning, the Discord bot) reads the
// slot through this, so the reserved slot has one home (ELR-120).
func ChatSlotFromEnv() int {
	if v := os.Getenv("CHAT_SLOT_ID"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultChatSlot
}
