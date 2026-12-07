// Tests for card m5-5g (POST /v1/chat, the non-streamed reply). The
// fake Deps.Chat records what it received and plays back fixed chunks.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// fakeChat records the class and request Deps.Chat received, plays back
// its fixed chunks, then returns its fixed error (nil for a clean
// reply).
type fakeChat struct {
	class  string
	req    engine.ChatRequest
	chunks []engine.Chunk
	err    error
}

func (f *fakeChat) serve(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error {
	f.class = class
	f.req = req
	for _, ch := range f.chunks {
		if err := emit(ch); err != nil {
			return err
		}
	}
	return f.err
}

// newChatServer builds a Server whose Deps.Chat is chat (nil for a
// server without one), redacting the given known values.
func newChatServer(t *testing.T, chat func(context.Context, string, engine.ChatRequest, func(engine.Chunk) error) error, values ...string) *Server {
	t.Helper()
	return New(Deps{
		Redactor: redact.New(values),
		Token:    testToken,
		Version:  "test",
		Chat:     chat,
	})
}

// postChat POSTs body to /v1/chat with the bearer token ("" for none).
func postChat(t *testing.T, s *Server, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// plainChunks is a reply in two text deltas, ending in the Done chunk
// with the complete Message and token counts.
func plainChunks(content string, prompt, output int) []engine.Chunk {
	half := len(content) / 2
	return []engine.Chunk{
		{Text: content[:half]},
		{Text: content[half:]},
		{Done: true, Message: &engine.Message{Role: "assistant", Content: content}, PromptTokens: prompt, OutputTokens: output},
	}
}

func TestChatRequiresToken(t *testing.T) {
	s := newChatServer(t, (&fakeChat{chunks: plainChunks("hi", 1, 1)}).serve)
	rec := postChat(t, s, "", `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"unauthorized"}` {
		t.Fatalf("body = %q, want the guard's 401 body", body)
	}
}

func TestChatNotServed(t *testing.T) {
	s := newChatServer(t, nil)
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"chat is not served"}` {
		t.Fatalf("body = %q, want the not-served body", body)
	}
}

func TestChatPlainReply(t *testing.T) {
	fc := &fakeChat{chunks: plainChunks("Hello, world.", 42, 7)}
	s := newChatServer(t, fc.serve)
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if fc.class != "chat" {
		t.Errorf("class = %q, want the default chat", fc.class)
	}
	var body struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Choices []struct {
			Index   int `json:"index"`
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				ToolCalls []any  `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if !regexp.MustCompile(`^chat-[0-9a-f]{8}$`).MatchString(body.ID) {
		t.Errorf("id = %q, want chat-<8 hex>", body.ID)
	}
	if body.Object != "chat.completion" {
		t.Errorf("object = %q, want chat.completion", body.Object)
	}
	if len(body.Choices) != 1 {
		t.Fatalf("choices = %d, want 1 (body %s)", len(body.Choices), rec.Body.String())
	}
	c := body.Choices[0]
	if c.Index != 0 {
		t.Errorf("index = %d, want 0", c.Index)
	}
	if c.Message.Role != "assistant" {
		t.Errorf("role = %q, want assistant", c.Message.Role)
	}
	if c.Message.Content != "Hello, world." {
		t.Errorf("content = %q, want the collected reply", c.Message.Content)
	}
	if c.FinishReason != "stop" {
		t.Errorf("finish_reason = %q, want stop", c.FinishReason)
	}
	if c.Message.ToolCalls != nil {
		t.Errorf("tool_calls = %v, want the key absent", c.Message.ToolCalls)
	}
	if body.Usage.PromptTokens != 42 || body.Usage.CompletionTokens != 7 ||
		body.Usage.TotalTokens != 49 {
		t.Errorf("usage = %+v, want 42/7/49", body.Usage)
	}
}

func TestChatToolCallPassthrough(t *testing.T) {
	const tool = `{"type":"function","function":{"name":"get_weather","description":"current weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}`
	body := `{"messages":[{"role":"user","content":"weather in tokyo?"}],"tools":[` + tool + `]}`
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
	rec := postChat(t, s, testToken, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	// The tool arrived as a ToolSpec.
	if len(fc.req.Tools) != 1 {
		t.Fatalf("req.Tools = %+v, want one tool", fc.req.Tools)
	}
	got := fc.req.Tools[0]
	if got.Name != "get_weather" || got.Description != "current weather" {
		t.Errorf("tool = %+v, want name get_weather and its description", got)
	}
	if string(got.Schema) != `{"type":"object","properties":{"city":{"type":"string"}}}` {
		t.Errorf("tool schema = %s, want the parameters object", got.Schema)
	}
	// The tool call came back and set finish_reason.
	var reply struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(reply.Choices) != 1 {
		t.Fatalf("choices = %d, want 1 (body %s)", len(reply.Choices), rec.Body.String())
	}
	c := reply.Choices[0]
	if c.FinishReason != "tool_calls" {
		t.Errorf("finish_reason = %q, want tool_calls", c.FinishReason)
	}
	if len(c.Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls = %v, want one", c.Message.ToolCalls)
	}
	tc := c.Message.ToolCalls[0]
	if tc.ID != "call_1" || tc.Type != "function" || tc.Function.Name != "get_weather" {
		t.Errorf("tool call = %+v, want id call_1, type function, name get_weather", tc)
	}
	if tc.Function.Arguments != `{"city":"Tokyo"}` {
		t.Errorf("arguments = %q, want the JSON string", tc.Function.Arguments)
	}
}

func TestChatArgumentsObjectOrString(t *testing.T) {
	cases := []struct {
		name string
		// wire is the arguments value as it appears in the request JSON.
		wire string
		want string
	}{
		{"string form", `"{\"city\":\"Tokyo\"}"`, `{"city":"Tokyo"}`},
		{"object form", `{"city":"Paris"}`, `{"city":"Paris"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeChat{chunks: plainChunks("ok", 1, 1)}
			s := newChatServer(t, fc.serve)
			body := `{"messages":[` +
				`{"role":"user","content":"go"},` +
				`{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":` + tc.wire + `}}]},` +
				`{"role":"tool","tool_call_id":"c1","content":"42"}]}`
			rec := postChat(t, s, testToken, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
			}
			if len(fc.req.Messages) != 3 {
				t.Fatalf("req.Messages = %d, want 3", len(fc.req.Messages))
			}
			calls := fc.req.Messages[1].ToolCalls
			if len(calls) != 1 {
				t.Fatalf("tool calls = %d, want 1", len(calls))
			}
			if calls[0].ID != "c1" || calls[0].Name != "f" {
				t.Errorf("tool call = %+v, want id c1, name f", calls[0])
			}
			if string(calls[0].Arguments) != tc.want {
				t.Fatalf("arguments = %s, want %s", calls[0].Arguments, tc.want)
			}
			if fc.req.Messages[2].Role != "tool" || fc.req.Messages[2].ToolCallID != "c1" {
				t.Errorf("tool message = %+v, want role tool and tool_call_id c1", fc.req.Messages[2])
			}
		})
	}
}

func TestChatBadRequests(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"invalid json", `{"messages":[`},
		{"empty messages", `{"messages":[]}`},
		{"missing messages", `{}`},
		{"bad role", `{"messages":[{"role":"robot","content":"hi"}]}`},
		{"bad class", `{"messages":[{"role":"user","content":"hi"}],"class":"build"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeChat{}
			s := newChatServer(t, fc.serve)
			rec := postChat(t, s, testToken, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			var errBody struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody.Error == "" {
				t.Fatalf("body %q is not a non-empty error body", rec.Body.String())
			}
			if fc.class != "" {
				t.Fatalf("the request reached Deps.Chat")
			}
		})
	}
}

func TestChatTooBig(t *testing.T) {
	fc := &fakeChat{}
	s := New(Deps{
		Redactor:     redact.New(nil),
		Token:        testToken,
		Version:      "test",
		Chat:         fc.serve,
		ChatMaxBytes: 64,
	})
	body := `{"messages":[{"role":"user","content":"` + strings.Repeat("x", 200) + `"}]}`
	rec := postChat(t, s, testToken, body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code = %d, want 413 (body %s)", rec.Code, rec.Body.String())
	}
	if fc.class != "" {
		t.Fatal("the request reached Deps.Chat")
	}
}

func TestChatBusy503RetryAfter(t *testing.T) {
	s := newChatServer(t, func(context.Context, string, engine.ChatRequest, func(engine.Chunk) error) error {
		// Wrapped: the handler must match with errors.Is.
		return fmt.Errorf("slot wait: %w", ErrChatBusy)
	})
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
	if ra := rec.Header().Get("Retry-After"); ra != "2" {
		t.Fatalf("Retry-After = %q, want 2", ra)
	}
	var errBody struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody.Error == "" {
		t.Fatalf("body %q is not a non-empty error body", rec.Body.String())
	}
}

func TestChatEngineError502(t *testing.T) {
	s := newChatServer(t, func(context.Context, string, engine.ChatRequest, func(engine.Chunk) error) error {
		return errors.New("engine exploded")
	})
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"engine: engine exploded"}` {
		t.Fatalf("body = %q, want the engine error", body)
	}
}

func TestChatRedacts(t *testing.T) {
	const secret = "super-secret-value-123"
	fc := &fakeChat{chunks: plainChunks("the key is "+secret, 1, 2)}
	s := newChatServer(t, fc.serve, secret)
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"what is the key?"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("response contains the secret: %s", body)
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatalf("response does not carry the redaction placeholder: %s", body)
	}
}

func TestChatClientCancel(t *testing.T) {
	started := make(chan struct{})
	sawCancel := make(chan struct{})
	s := newChatServer(t, func(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error {
		close(started)
		<-ctx.Done()
		close(sawCancel)
		return ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.Handler().ServeHTTP(rec, req)
		close(done)
	}()
	<-started
	cancel() // the client goes away
	<-done
	select {
	case <-sawCancel:
	default:
		t.Fatal("the fake Chat did not see the context canceled")
	}
}

func TestChatClassVoicePassed(t *testing.T) {
	fc := &fakeChat{chunks: plainChunks("hi", 1, 1)}
	s := newChatServer(t, fc.serve)
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"hi"}],"class":"voice"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if fc.class != "voice" {
		t.Fatalf("class = %q, want voice", fc.class)
	}
}

func TestChatDefaultsThinkingOff(t *testing.T) {
	// No chat_template_kwargs at all: Thinking stays false.
	fc := &fakeChat{chunks: plainChunks("hi", 1, 1)}
	s := newChatServer(t, fc.serve)
	rec := postChat(t, s, testToken, `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if fc.req.Thinking {
		t.Fatal("Thinking = true, want the default false")
	}
	// An explicit enable_thinking: true reaches Deps.Chat.
	fc2 := &fakeChat{chunks: plainChunks("hi", 1, 1)}
	s2 := newChatServer(t, fc2.serve)
	rec2 := postChat(t, s2, testToken,
		`{"messages":[{"role":"user","content":"hi"}],"chat_template_kwargs":{"enable_thinking":true}}`)
	if rec2.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec2.Code, rec2.Body.String())
	}
	if !fc2.req.Thinking {
		t.Fatal("Thinking = false, want true from enable_thinking")
	}
}
