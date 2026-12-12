package vllm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// serveFixture answers POST /v1/chat/completions with the recorded SSE
// fixture from testdata, and records the request body it received.
func serveFixture(t *testing.T, fixture string) (*httptest.Server, *sync.Mutex, *[]byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixture, err)
	}
	var (
		mu   sync.Mutex
		body []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s, want /v1/chat/completions", r.URL.Path)
		}
		got, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = got
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv, &mu, &body
}

func TestChatTextOnly(t *testing.T) {
	srv, mu, body := serveFixture(t, "text.sse")
	c := New(srv.URL)
	c.Model = "test-model"
	s, err := c.Chat(context.Background(), engine.ChatRequest{
		Messages: []engine.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	defer s.Close()

	// The request body is the OpenAI wire shape.
	mu.Lock()
	var req chatRequest
	unmarshalErr := json.Unmarshal(*body, &req)
	mu.Unlock()
	if unmarshalErr != nil {
		t.Fatalf("request body is not JSON: %v", unmarshalErr)
	}
	if req.Model != "test-model" {
		t.Errorf("model = %q, want test-model", req.Model)
	}
	if !req.Stream {
		t.Error("stream = false, want true")
	}
	if req.StreamOptions["include_usage"] != true {
		t.Errorf("stream_options = %v, want include_usage true", req.StreamOptions)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != "user" || req.Messages[0].Content != "hi" {
		t.Errorf("messages = %+v", req.Messages)
	}
	if req.MaxTokens != 0 || req.Tools != nil {
		t.Errorf("unset max_tokens/tools sent: %+v", req)
	}

	// Three content deltas.
	for i, want := range []string{"Hello", " there", "!"} {
		ch, err := s.Recv()
		if err != nil {
			t.Fatalf("Recv %d: %v", i, err)
		}
		if ch.Done {
			t.Fatalf("Recv %d: Done before the deltas: %+v", i, ch)
		}
		if ch.Text != want {
			t.Errorf("Recv %d text = %q, want %q", i, ch.Text, want)
		}
	}
	// The Done chunk: complete message plus the usage counts.
	ch, err := s.Recv()
	if err != nil {
		t.Fatalf("Recv done: %v", err)
	}
	if !ch.Done {
		t.Fatalf("want Done chunk, got %+v", ch)
	}
	if ch.Message == nil {
		t.Fatal("Done chunk without a Message")
	}
	if ch.Message.Role != "assistant" {
		t.Errorf("role = %q, want assistant", ch.Message.Role)
	}
	if ch.Message.Content != "Hello there!" {
		t.Errorf("content = %q, want %q", ch.Message.Content, "Hello there!")
	}
	if len(ch.Message.ToolCalls) != 0 {
		t.Errorf("tool calls = %+v, want none", ch.Message.ToolCalls)
	}
	if ch.PromptTokens != 10 || ch.OutputTokens != 3 {
		t.Errorf("tokens = %d/%d, want 10/3", ch.PromptTokens, ch.OutputTokens)
	}
	// io.EOF follows the Done chunk.
	if _, err := s.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("Recv after Done: %v, want io.EOF", err)
	}
}

func TestChatToolCall(t *testing.T) {
	srv, _, _ := serveFixture(t, "toolcall.sse")
	c := New(srv.URL)
	c.Model = "test-model"
	s, err := c.Chat(context.Background(), engine.ChatRequest{
		Messages: []engine.Message{{Role: "user", Content: "weather?"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	defer s.Close()

	// The one text delta arrives first; the tool_call fragments carry no
	// text, so the next Recv is the Done chunk.
	ch, err := s.Recv()
	if err != nil {
		t.Fatalf("Recv text: %v", err)
	}
	if ch.Text != "Let me check." {
		t.Errorf("text = %q, want %q", ch.Text, "Let me check.")
	}
	ch, err = s.Recv()
	if err != nil {
		t.Fatalf("Recv done: %v", err)
	}
	if !ch.Done || ch.Message == nil {
		t.Fatalf("want Done chunk with a Message, got %+v", ch)
	}
	if ch.Message.Content != "Let me check." {
		t.Errorf("content = %q, want %q", ch.Message.Content, "Let me check.")
	}
	if len(ch.Message.ToolCalls) != 1 {
		t.Fatalf("tool calls = %+v, want one", ch.Message.ToolCalls)
	}
	tc := ch.Message.ToolCalls[0]
	if tc.ID != "call_abc" {
		t.Errorf("id = %q, want call_abc", tc.ID)
	}
	if tc.Name != "get_weather" {
		t.Errorf("name = %q, want get_weather", tc.Name)
	}
	// The two argument fragments concatenate into one JSON object.
	var obj map[string]any
	if err := json.Unmarshal(tc.Arguments, &obj); err != nil {
		t.Fatalf("arguments %s are not a JSON object: %v", tc.Arguments, err)
	}
	if obj["city"] != "Tokyo" {
		t.Errorf("arguments = %s, want city Tokyo", tc.Arguments)
	}
	if ch.PromptTokens != 12 || ch.OutputTokens != 8 {
		t.Errorf("tokens = %d/%d, want 12/8", ch.PromptTokens, ch.OutputTokens)
	}
}

func TestChatCloseStops(t *testing.T) {
	// The server sends one delta, then holds the connection until the
	// client goes away; [DONE] never arrives on its own.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	base := runtime.NumGoroutine()
	c := New(srv.URL)
	c.Model = "test-model"
	s, err := c.Chat(context.Background(), engine.ChatRequest{
		Messages: []engine.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	ch, err := s.Recv()
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if ch.Text != "hi" {
		t.Fatalf("text = %q, want hi", ch.Text)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Recv after Close returns without blocking again: either Recv
	// errors (EOF, cancelled ctx) or the reader's error chunk arrives
	// with Err set — the engine.Engine contract allows both.
	type recvResult struct {
		ch  engine.Chunk
		err error
	}
	recvDone := make(chan recvResult, 1)
	go func() {
		ch, err := s.Recv()
		recvDone <- recvResult{ch, err}
	}()
	select {
	case r := <-recvDone:
		if r.err == nil && r.ch.Err == nil {
			t.Fatalf("Recv after Close: want an error (Recv or chunk Err), got %+v", r.ch)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Recv blocked after Close")
	}
	// Close also stops the reader goroutine: the count settles back.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > base {
		t.Fatalf("goroutines leaked: %d after Close, base %d", n, base)
	}
}
// TestChatAuthHeader: with APIKey set the chat request carries
// "Authorization: Bearer <key>" (Strata's /v1/* require it); with an
// empty APIKey the header is absent (vLLM's default).
func TestChatAuthHeader(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	c := New(srv.URL)
	c.Model = "test-model"
	c.APIKey = "test-key"
	s, err := c.Chat(context.Background(), engine.ChatRequest{
		Messages: []engine.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	s.Close()
	if got != "Bearer test-key" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer test-key")
	}

	got = "unset"
	c2 := New(srv.URL)
	c2.Model = "test-model"
	s, err = c2.Chat(context.Background(), engine.ChatRequest{
		Messages: []engine.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat without key: %v", err)
	}
	s.Close()
	if got != "" {
		t.Errorf("Authorization = %q, want empty without APIKey", got)
	}
}

// TestChatIgnoresReasoningContent: Strata streams reasoning_content
// deltas beside the content deltas; the chunk parser decodes only
// content, tool_calls and usage, so the reasoning deltas are ignored —
// the stream yields the content chunks and a clean Done.
func TestChatIgnoresReasoningContent(t *testing.T) {
	srv, _, _ := serveFixture(t, "reasoning.sse")
	c := New(srv.URL)
	c.Model = "test-model"
	s, err := c.Chat(context.Background(), engine.ChatRequest{
		Messages: []engine.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	defer s.Close()

	ch, err := s.Recv()
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if ch.Err != nil {
		t.Fatalf("chunk error (reasoning delta misparsed?): %v", ch.Err)
	}
	if ch.Done {
		t.Fatal("Done before the content delta")
	}
	if ch.Text != "OK" {
		t.Errorf("text = %q, want %q (the reasoning delta must not surface)", ch.Text, "OK")
	}
	ch, err = s.Recv()
	if err != nil {
		t.Fatalf("Recv done: %v", err)
	}
	if !ch.Done || ch.Message == nil || ch.Message.Content != "OK" {
		t.Fatalf("done chunk = %+v, want Done with content OK", ch)
	}
	if ch.PromptTokens != 7 || ch.OutputTokens != 1 {
		t.Errorf("tokens = %d/%d, want 7/1", ch.PromptTokens, ch.OutputTokens)
	}
}
