// Tests for card m5-5h (POST /v1/chat with stream:true). The fakes are
// the non-streamed tests' fakeChat and a counting variant; the stream
// body is split back into its data events.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// parseSSE splits a stream body into its data payloads ("data: "
// stripped; "[DONE]" kept as-is).
func parseSSE(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, ev := range strings.Split(body, "\n\n") {
		ev = strings.TrimSpace(ev)
		if ev == "" {
			continue
		}
		if !strings.HasPrefix(ev, "data: ") {
			t.Fatalf("event without a data line: %q (body %s)", ev, body)
		}
		out = append(out, strings.TrimPrefix(ev, "data: "))
	}
	return out
}

// chunkEvent is one parsed data event in the chat.completion.chunk
// shape.
type chunkEvent struct {
	ID     string `json:"id"`
	Object string `json:"object"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func TestChatStreamShape(t *testing.T) {
	fc := &fakeChat{chunks: plainChunks("Hello, world.", 42, 7)}
	s := newChatServer(t, fc.serve)
	rec := postChat(t, s, testToken,
		`{"stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if ab := rec.Header().Get("X-Accel-Buffering"); ab != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", ab)
	}
	// role, two content deltas, final with usage, [DONE].
	evs := parseSSE(t, rec.Body.String())
	if len(evs) != 5 {
		t.Fatalf("events = %d, want 5 (body %s)", len(evs), rec.Body.String())
	}
	var first chunkEvent
	if err := json.Unmarshal([]byte(evs[0]), &first); err != nil {
		t.Fatalf("event 1: %v (%s)", err, evs[0])
	}
	if !strings.HasPrefix(first.ID, "chat-") {
		t.Errorf("id = %q, want chat-<hex>", first.ID)
	}
	if first.Object != "chat.completion.chunk" {
		t.Errorf("object = %q, want chat.completion.chunk", first.Object)
	}
	if len(first.Choices) != 1 || first.Choices[0].Index != 0 {
		t.Fatalf("choices = %+v, want one at index 0", first.Choices)
	}
	if first.Choices[0].Delta.Role != "assistant" {
		t.Errorf("first delta = %+v, want the role assistant", first.Choices[0].Delta)
	}
	if first.Choices[0].FinishReason != "" {
		t.Errorf("first finish_reason = %q, want absent", first.Choices[0].FinishReason)
	}
	var got strings.Builder
	for i := 1; i < 3; i++ {
		var c chunkEvent
		if err := json.Unmarshal([]byte(evs[i]), &c); err != nil {
			t.Fatalf("event %d: %v (%s)", i+1, err, evs[i])
		}
		if c.ID != first.ID {
			t.Errorf("event %d id = %q, want the stream's id %q", i+1, c.ID, first.ID)
		}
		if c.Object != "chat.completion.chunk" {
			t.Errorf("event %d object = %q", i+1, c.Object)
		}
		if c.Choices[0].Delta.Role != "" {
			t.Errorf("event %d delta.role = %q, want absent", i+1, c.Choices[0].Delta.Role)
		}
		got.WriteString(c.Choices[0].Delta.Content)
	}
	if got.String() != "Hello, world." {
		t.Errorf("content deltas = %q, want the collected reply", got.String())
	}
	var fin chunkEvent
	if err := json.Unmarshal([]byte(evs[3]), &fin); err != nil {
		t.Fatalf("final event: %v (%s)", err, evs[3])
	}
	d := fin.Choices[0].Delta
	if d.Role != "" || d.Content != "" || d.ToolCalls != nil {
		t.Errorf("final delta = %+v, want empty", d)
	}
	if fin.Choices[0].FinishReason != "stop" {
		t.Errorf("finish_reason = %q, want stop", fin.Choices[0].FinishReason)
	}
	if fin.Usage == nil {
		t.Fatal("the final event carries no usage")
	}
	if fin.Usage.PromptTokens != 42 || fin.Usage.CompletionTokens != 7 ||
		fin.Usage.TotalTokens != 49 {
		t.Errorf("usage = %+v, want 42/7/49", fin.Usage)
	}
	if evs[4] != "[DONE]" {
		t.Errorf("last event = %q, want [DONE]", evs[4])
	}
}

func TestChatStreamToolCalls(t *testing.T) {
	fc := &fakeChat{chunks: []engine.Chunk{{
		Done: true,
		Message: &engine.Message{
			Role: "assistant",
			ToolCalls: []engine.ToolCall{
				{ID: "call_1", Name: "get_weather", Arguments: json.RawMessage(`{"city":"Tokyo"}`)},
			},
		},
		PromptTokens: 10,
		OutputTokens: 5,
	}}}
	s := newChatServer(t, fc.serve)
	rec := postChat(t, s, testToken,
		`{"stream":true,"messages":[{"role":"user","content":"weather in tokyo?"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	// role, the tool call event, the final, [DONE].
	evs := parseSSE(t, rec.Body.String())
	if len(evs) != 4 {
		t.Fatalf("events = %d, want 4 (body %s)", len(evs), rec.Body.String())
	}
	var tcEv chunkEvent
	if err := json.Unmarshal([]byte(evs[1]), &tcEv); err != nil {
		t.Fatalf("tool call event: %v (%s)", err, evs[1])
	}
	if tcEv.Choices[0].FinishReason != "" {
		t.Errorf("tool call finish_reason = %q, want absent", tcEv.Choices[0].FinishReason)
	}
	if len(tcEv.Choices[0].Delta.ToolCalls) != 1 {
		t.Fatalf("tool_calls = %+v, want one", tcEv.Choices[0].Delta.ToolCalls)
	}
	tc := tcEv.Choices[0].Delta.ToolCalls[0]
	if tc.Index != 0 || tc.ID != "call_1" || tc.Type != "function" ||
		tc.Function.Name != "get_weather" {
		t.Errorf("tool call = %+v, want index 0, id call_1, type function, name get_weather", tc)
	}
	if tc.Function.Arguments != `{"city":"Tokyo"}` {
		t.Errorf("arguments = %q, want the JSON string", tc.Function.Arguments)
	}
	var fin chunkEvent
	if err := json.Unmarshal([]byte(evs[2]), &fin); err != nil {
		t.Fatalf("final event: %v (%s)", err, evs[2])
	}
	if fin.Choices[0].FinishReason != "tool_calls" {
		t.Errorf("finish_reason = %q, want tool_calls", fin.Choices[0].FinishReason)
	}
	if evs[3] != "[DONE]" {
		t.Errorf("last event = %q, want [DONE]", evs[3])
	}
}

func TestChatStreamBusyIs503(t *testing.T) {
	s := newChatServer(t, func(context.Context, string, engine.ChatRequest, func(engine.Chunk) error) error {
		// Wrapped: the handler must match with errors.Is.
		return fmt.Errorf("slot wait: %w", ErrChatBusy)
	})
	rec := postChat(t, s, testToken,
		`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
	if ra := rec.Header().Get("Retry-After"); ra != "2" {
		t.Fatalf("Retry-After = %q, want 2", ra)
	}
	body := rec.Body.String()
	if strings.Contains(body, "data: ") {
		t.Fatalf("a busy reply must be a plain 503, not a stream: %s", body)
	}
	var errBody struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &errBody); err != nil || errBody.Error == "" {
		t.Fatalf("body %q is not a non-empty error body", body)
	}
}

func TestChatStreamErrorMidway(t *testing.T) {
	fc := &fakeChat{
		chunks: []engine.Chunk{{Text: "a"}, {Text: "b"}},
		err:    errors.New("engine exploded mid-stream"),
	}
	s := newChatServer(t, fc.serve)
	rec := postChat(t, s, testToken,
		`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	// role, "a", "b", the error event, [DONE].
	evs := parseSSE(t, rec.Body.String())
	if len(evs) != 5 {
		t.Fatalf("events = %d, want 5 (body %s)", len(evs), rec.Body.String())
	}
	var errEv struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(evs[3]), &errEv); err != nil {
		t.Fatalf("error event: %v (%s)", err, evs[3])
	}
	if !strings.Contains(errEv.Error.Message, "engine exploded mid-stream") {
		t.Errorf("error message = %q, want the error in it", errEv.Error.Message)
	}
	if evs[4] != "[DONE]" {
		t.Errorf("last event = %q, want [DONE]", evs[4])
	}
}

func TestChatStreamRedactsAcrossChunks(t *testing.T) {
	const secret = "super-secret-value-123"
	full := "the key is " + secret + " now"
	cut := strings.Index(full, secret) + len(secret)/2
	fc := &fakeChat{chunks: []engine.Chunk{
		{Text: full[:cut]},
		{Text: full[cut:]},
		{Done: true, Message: &engine.Message{Role: "assistant", Content: full}, PromptTokens: 1, OutputTokens: 2},
	}}
	s := newChatServer(t, fc.serve, secret)
	rec := postChat(t, s, testToken,
		`{"stream":true,"messages":[{"role":"user","content":"what is the key?"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("the stream carries the secret whole: %s", body)
	}
}

func TestChatStreamClientDisconnect(t *testing.T) {
	first := make(chan struct{})
	sawCancel := make(chan struct{})
	chat := func(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error {
		if err := emit(engine.Chunk{Text: "hello"}); err != nil {
			return err
		}
		close(first)
		<-ctx.Done() // the client is gone
		close(sawCancel)
		return ctx.Err()
	}
	s := newChatServer(t, chat)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat",
		strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.Handler().ServeHTTP(rec, req)
		close(done)
	}()
	<-first // the first event is out
	cancel()
	<-done // the handler is back
	select {
	case <-sawCancel:
	default:
		t.Fatal("the fake Chat did not see the context canceled")
	}
	if !strings.Contains(rec.Body.String(), "data: ") {
		t.Fatalf("the first event was not written: %s", rec.Body.String())
	}
}

// countingChat plays back its chunks and records how many emits got
// through.
type countingChat struct {
	chunks  []engine.Chunk
	emitted int
}

func (f *countingChat) serve(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error {
	for _, ch := range f.chunks {
		if err := emit(ch); err != nil {
			return err
		}
		f.emitted++
	}
	return nil
}

// failingRecorder wraps a ResponseRecorder and fails Write once more
// than failAfter writes have succeeded.
type failingRecorder struct {
	*httptest.ResponseRecorder
	failAfter int
	writes    int
}

func (f *failingRecorder) Write(p []byte) (int, error) {
	f.writes++
	if f.writes > f.failAfter {
		return 0, errors.New("broken pipe")
	}
	return f.ResponseRecorder.Write(p)
}

func TestChatStreamEmitErrorStops(t *testing.T) {
	fc := &countingChat{chunks: plainChunks("one two three four", 1, 2)}
	rec := &failingRecorder{ResponseRecorder: httptest.NewRecorder(), failAfter: 2}
	s := newChatServer(t, fc.serve)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat",
		strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+testToken)
	s.Handler().ServeHTTP(rec, req)
	if fc.emitted == len(fc.chunks) {
		t.Fatalf("all %d chunks were emitted, want the failed write to stop the chat (emitted %d)",
			len(fc.chunks), fc.emitted)
	}
}
