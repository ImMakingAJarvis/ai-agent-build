package reviewlocal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientChat(t *testing.T) {
	t.Run("tool call", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("method = %s, want POST", r.Method)
			}
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("path = %s, want /v1/chat/completions", r.URL.Path)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			if body["model"] != "test-planner" {
				t.Errorf("model = %v", body["model"])
			}
			if body["max_tokens"] != float64(14000) {
				t.Errorf("max_tokens = %v", body["max_tokens"])
			}
			tools, ok := body["tools"].([]any)
			if !ok || len(tools) != 1 {
				t.Errorf("tools = %v, want an array of length 1", body["tools"])
			}
			if _, ok := body["reasoning_effort"]; ok {
				t.Error("request contains reasoning_effort")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"go.mod\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"total_tokens":123}}`)
		}))
		defer server.Close()

		client := Client{URL: server.URL, Model: "test-planner"}
		reply, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "review"}}, []any{map[string]any{"type": "function"}}, 14000)
		if err != nil {
			t.Fatalf("Chat: %v", err)
		}
		if len(reply.ToolCalls) != 1 {
			t.Fatalf("got %d tool calls, want 1", len(reply.ToolCalls))
		}
		call := reply.ToolCalls[0]
		if call.Function.Name != "read_file" {
			t.Errorf("tool name = %q, want read_file", call.Function.Name)
		}
		if call.Function.Arguments != `{"path":"go.mod"}` {
			t.Errorf("tool arguments = %q", call.Function.Arguments)
		}
		if reply.FinishReason != "tool_calls" {
			t.Errorf("finish reason = %q, want tool_calls", reply.FinishReason)
		}
		if reply.Tokens != 123 {
			t.Errorf("tokens = %d, want 123", reply.Tokens)
		}
	})

	t.Run("server error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "boom")
		}))
		defer server.Close()

		client := Client{URL: server.URL, Model: "test-planner"}
		_, err := client.Chat(context.Background(), nil, nil, 14000)
		if err == nil {
			t.Fatal("Chat returned no error")
		}
		if !strings.Contains(err.Error(), "answered 500") {
			t.Errorf("error = %q, want it to contain answered 500", err)
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Errorf("error = %q, want it to contain boom", err)
		}
	})

	t.Run("URL with v1 suffix", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("path = %s, want /v1/chat/completions", r.URL.Path)
				http.Error(w, "wrong path", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"total_tokens":1}}`)
		}))
		defer server.Close()

		client := Client{URL: server.URL + "/v1/", Model: "test-planner"}
		reply, err := client.Chat(context.Background(), nil, nil, 14000)
		if err != nil {
			t.Fatalf("Chat: %v", err)
		}
		if reply.Content != "ok" {
			t.Errorf("content = %q, want ok", reply.Content)
		}
	})

	t.Run("stalled request", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		}))
		defer server.Close()

		client := Client{URL: server.URL, Model: "test-planner"}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := client.Chat(ctx, nil, nil, 14000)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Chat error = %v, want context deadline exceeded", err)
		}
	})

	t.Run("oversized success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"`)
			fmt.Fprint(w, strings.Repeat("x", maxChatResponseBytes))
			fmt.Fprint(w, `"}}]}`)
		}))
		defer server.Close()

		client := Client{URL: server.URL, Model: "test-planner"}
		_, err := client.Chat(context.Background(), nil, nil, 14000)
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("Chat error = %v, want an oversized-reply error", err)
		}
	})
}
