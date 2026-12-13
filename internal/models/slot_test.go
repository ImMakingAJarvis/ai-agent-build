package models

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestChatSlotSendsIDSlot is the acceptance test for s5.1: the chat-slot
// request must carry id_slot pinning it to the llama.cpp parallel slot.
func TestChatSlotSendsIDSlot(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"slot reply"}}]}`)
	}))
	defer srv.Close()

	t.Setenv("OLLAMA_URL", srv.URL)
	c := NewClient()
	out, err := c.ChatSlot("jarvis-brain",
		[]ChatMessage{{Role: "user", Content: "hello"}}, 1)
	if err != nil {
		t.Fatalf("ChatSlot: %v", err)
	}
	if out != "slot reply" {
		t.Errorf("reply = %q, want %q", out, "slot reply")
	}
	if got["id_slot"] != float64(1) {
		t.Errorf("id_slot = %v, want 1", got["id_slot"])
	}
	if got["model"] != "jarvis-brain" {
		t.Errorf("model = %v, want jarvis-brain", got["model"])
	}
	if got["max_tokens"] != float64(chatSlotMaxTokens) {
		t.Errorf("max_tokens = %v, want %d", got["max_tokens"], chatSlotMaxTokens)
	}
	kw, _ := got["chat_template_kwargs"].(map[string]any)
	if kw["enable_thinking"] != false {
		t.Errorf("chat_template_kwargs.enable_thinking = %v, want false", kw["enable_thinking"])
	}
}

// TestChatSlotPassesThroughSlotID checks a non-default slot value.
func TestChatSlotPassesThroughSlotID(t *testing.T) {
	var gotIDSlot any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotIDSlot = body["id_slot"]
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	t.Setenv("OLLAMA_URL", srv.URL)
	c := NewClient()
	if _, err := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 7); err != nil {
		t.Fatalf("ChatSlot: %v", err)
	}
	if gotIDSlot != float64(7) {
		t.Errorf("id_slot = %v, want 7", gotIDSlot)
	}
}

func TestChatSlotEngineError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "slot busy", http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("OLLAMA_URL", srv.URL)
	c := NewClient()
	if _, err := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 1); err == nil {
		t.Fatal("expected error on 500")
	}
}

func TestChatSlotNoChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[]}`)
	}))
	defer srv.Close()

	t.Setenv("OLLAMA_URL", srv.URL)
	c := NewClient()
	if _, err := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 1); err == nil {
		t.Fatal("expected error on empty choices")
	}
}

// TestChatSlotFromEnvDefault (ELR-120): without CHAT_SLOT_ID the
// reserved chat slot is the default 1.
func TestChatSlotFromEnvDefault(t *testing.T) {
	t.Setenv("CHAT_SLOT_ID", "")
	if got := ChatSlotFromEnv(); got != 1 {
		t.Errorf("ChatSlotFromEnv() = %d, want 1 (default)", got)
	}
}

// TestChatSlotFromEnvValue (ELR-120): CHAT_SLOT_ID names the slot;
// non-positive or non-numeric values fall back to the default.
func TestChatSlotFromEnvValue(t *testing.T) {
	for env, want := range map[string]int{"2": 2, "42": 42} {
		t.Setenv("CHAT_SLOT_ID", env)
		if got := ChatSlotFromEnv(); got != want {
			t.Errorf("CHAT_SLOT_ID=%s: ChatSlotFromEnv() = %d, want %d", env, got, want)
		}
	}
	for _, env := range []string{"0", "-3", "abc"} {
		t.Setenv("CHAT_SLOT_ID", env)
		if got := ChatSlotFromEnv(); got != 1 {
			t.Errorf("CHAT_SLOT_ID=%s: ChatSlotFromEnv() = %d, want 1 (default)", env, got)
		}
	}
}

// --- card m5-5j: chat through the runtime, fall back to the engine ---

// engineServer is a /v1/chat/completions server that answers with reply and
// counts its calls, for asserting the fallback path was (or was not) taken.
func engineServer(t *testing.T, reply string, calls *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("engine path = %q, want /v1/chat/completions", r.URL.Path)
		}
		*calls++
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, reply)
	}))
}

// TestChatSlotUsesRuntime (m5-5j): when the runtime answers, the reply comes
// from it, the engine is never called, and the /v1/chat request carries the
// class, thinking off, the max-token cap, and the bearer header.
func TestChatSlotUsesRuntime(t *testing.T) {
	var engineCalls int
	eng := engineServer(t, "engine reply", &engineCalls)
	defer eng.Close()

	var (
		gotBody map[string]any
		gotAuth string
		gotPath string
	)
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode runtime request: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"runtime reply"}}]}`)
	}))
	defer rt.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	c := NewClient()
	c.RuntimeURL = rt.URL
	c.RuntimeToken = "tok-123"
	c.RuntimeClass = "voice"

	out, err := c.ChatSlot("jarvis-brain", []ChatMessage{{Role: "user", Content: "hello"}}, 1)
	if err != nil {
		t.Fatalf("ChatSlot: %v", err)
	}
	if out != "runtime reply" {
		t.Errorf("reply = %q, want the runtime's reply", out)
	}
	if engineCalls != 0 {
		t.Errorf("engine called %d times, want 0 (the runtime answered)", engineCalls)
	}
	if gotPath != "/v1/chat" {
		t.Errorf("runtime path = %q, want /v1/chat", gotPath)
	}
	if gotAuth != "Bearer tok-123" {
		t.Errorf("Authorization = %q, want \"Bearer tok-123\"", gotAuth)
	}
	if gotBody["class"] != "voice" {
		t.Errorf("class = %v, want voice", gotBody["class"])
	}
	if gotBody["max_tokens"] != float64(chatSlotMaxTokens) {
		t.Errorf("max_tokens = %v, want %d", gotBody["max_tokens"], chatSlotMaxTokens)
	}
	if gotBody["stream"] != false {
		t.Errorf("stream = %v, want false", gotBody["stream"])
	}
	kw, _ := gotBody["chat_template_kwargs"].(map[string]any)
	if kw["enable_thinking"] != false {
		t.Errorf("chat_template_kwargs.enable_thinking = %v, want false", kw["enable_thinking"])
	}
	if msgs, _ := gotBody["messages"].([]any); len(msgs) != 1 {
		t.Errorf("messages = %v, want one message", gotBody["messages"])
	}
}

// TestChatSlotFallsBackOn503 (m5-5j): a 503 from the runtime falls through
// to the engine, which answers.
func TestChatSlotFallsBackOn503(t *testing.T) {
	var engineCalls int
	eng := engineServer(t, "engine reply", &engineCalls)
	defer eng.Close()
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "chat is busy", http.StatusServiceUnavailable)
	}))
	defer rt.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	c := NewClient()
	c.RuntimeURL = rt.URL
	c.RuntimeToken = "tok"
	c.RuntimeClass = "chat"

	out, err := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 1)
	if err != nil {
		t.Fatalf("ChatSlot: %v (expected the engine fallback)", err)
	}
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply", out)
	}
	if engineCalls != 1 {
		t.Errorf("engine called %d times, want 1", engineCalls)
	}
}

// TestChatSlotFallsBackWhenRuntimeDown (m5-5j): a runtime that is not
// listening (connection refused) falls through to the engine.
func TestChatSlotFallsBackWhenRuntimeDown(t *testing.T) {
	var engineCalls int
	eng := engineServer(t, "engine reply", &engineCalls)
	defer eng.Close()
	// A URL that refuses connections: start a server, take its address,
	// close it.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	downURL := down.URL
	down.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	c := NewClient()
	c.RuntimeURL = downURL
	c.RuntimeClass = "chat"

	out, err := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 1)
	if err != nil {
		t.Fatalf("ChatSlot: %v (expected the engine fallback)", err)
	}
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply", out)
	}
	if engineCalls != 1 {
		t.Errorf("engine called %d times, want 1", engineCalls)
	}
}

// TestChatSlotFallsBackOnEmptyReply (m5-5j): a 200 from the runtime with an
// empty message content falls through to the engine.
func TestChatSlotFallsBackOnEmptyReply(t *testing.T) {
	var engineCalls int
	eng := engineServer(t, "engine reply", &engineCalls)
	defer eng.Close()
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":""}}]}`)
	}))
	defer rt.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	c := NewClient()
	c.RuntimeURL = rt.URL
	c.RuntimeClass = "chat"

	out, err := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 1)
	if err != nil {
		t.Fatalf("ChatSlot: %v (expected the engine fallback)", err)
	}
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply", out)
	}
	if engineCalls != 1 {
		t.Errorf("engine called %d times, want 1", engineCalls)
	}
}

// TestChatSlotNoRuntimeUnchanged (m5-5j): with RuntimeURL empty the client
// never touches a runtime and sends exactly today's engine body.
func TestChatSlotNoRuntimeUnchanged(t *testing.T) {
	var got map[string]any
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode engine request: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"engine reply"}}]}`)
	}))
	defer eng.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	c := NewClient() // RuntimeURL left zero: today's behaviour
	out, err := c.ChatSlot("jarvis-brain", []ChatMessage{{Role: "user", Content: "hello"}}, 3)
	if err != nil {
		t.Fatalf("ChatSlot: %v", err)
	}
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply", out)
	}
	if got["model"] != "jarvis-brain" {
		t.Errorf("model = %v, want jarvis-brain", got["model"])
	}
	if got["id_slot"] != float64(3) {
		t.Errorf("id_slot = %v, want 3", got["id_slot"])
	}
	if got["max_tokens"] != float64(chatSlotMaxTokens) {
		t.Errorf("max_tokens = %v, want %d", got["max_tokens"], chatSlotMaxTokens)
	}
	if got["stream"] != false {
		t.Errorf("stream = %v, want false", got["stream"])
	}
	kw, _ := got["chat_template_kwargs"].(map[string]any)
	if kw["enable_thinking"] != false {
		t.Errorf("chat_template_kwargs.enable_thinking = %v, want false", kw["enable_thinking"])
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v, want one message", got["messages"])
	}
	m0, _ := msgs[0].(map[string]any)
	if m0["role"] != "user" || m0["content"] != "hello" {
		t.Errorf("messages[0] = %v, want {user hello}", m0)
	}
}

// TestRuntimeFromEnv (m5-5j): the URL comes from LOOPD_URL and the token
// from the (trimmed) file named by LOOPD_TOKEN_FILE; a missing file gives an
// empty token, and an unset URL gives an empty URL.
func TestRuntimeFromEnv(t *testing.T) {
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokFile, []byte("  secret-tok \n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}

	t.Setenv("LOOPD_URL", "http://loopd:9110")
	t.Setenv("LOOPD_TOKEN_FILE", tokFile)
	url, token := RuntimeFromEnv()
	if url != "http://loopd:9110" {
		t.Errorf("url = %q, want http://loopd:9110", url)
	}
	if token != "secret-tok" {
		t.Errorf("token = %q, want the trimmed token", token)
	}

	// A file that does not exist gives an empty token (the URL is kept).
	t.Setenv("LOOPD_TOKEN_FILE", filepath.Join(dir, "missing"))
	url, token = RuntimeFromEnv()
	if url != "http://loopd:9110" {
		t.Errorf("url = %q, want http://loopd:9110", url)
	}
	if token != "" {
		t.Errorf("token = %q, want empty for a missing file", token)
	}

	// An unset URL gives an empty URL.
	t.Setenv("LOOPD_URL", "")
	url, _ = RuntimeFromEnv()
	if url != "" {
		t.Errorf("url = %q, want empty when LOOPD_URL is unset", url)
	}
}

// TestRuntimeTokenNotLogged (m5-5j): the fallback log line names the failure
// but never the bearer token.
func TestRuntimeTokenNotLogged(t *testing.T) {
	const token = "super-secret-runtime-token"
	var engineCalls int
	eng := engineServer(t, "engine reply", &engineCalls)
	defer eng.Close()
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "chat is busy", http.StatusServiceUnavailable)
	}))
	defer rt.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	c := NewClient()
	c.RuntimeURL = rt.URL
	c.RuntimeToken = token
	c.RuntimeClass = "chat"

	// Capture stderr for the duration of the call.
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	out, cerr := c.ChatSlot("m", []ChatMessage{{Role: "user", Content: "hi"}}, 1)
	w.Close()
	os.Stderr = old
	if cerr != nil {
		t.Fatalf("ChatSlot: %v", cerr)
	}
	if out != "engine reply" {
		t.Fatalf("reply = %q, want the engine's reply (fallback)", out)
	}
	if engineCalls != 1 {
		t.Fatalf("engine called %d times, want 1", engineCalls)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	logged := string(b)
	if strings.Contains(logged, token) {
		t.Errorf("the bearer token appeared in the logged line: %q", logged)
	}
	if !strings.Contains(logged, "runtime chat failed") {
		t.Errorf("expected the fallback log line, got: %q", logged)
	}
}

// TestChatSlotEnginePathSendsAuthKey is the regression test for the 401
// that failed every plan job after the 2026-12-08 Strata cutover
// (job plane-plan_epic-cc1e1352…, "plan step: /v1/chat/completions
// returned 401: missing or wrong API key"): the engine fallback posted
// with http.Client.Post and so carried no Bearer key, while Strata guards
// every /v1/* path. The runtime path was already covered; this is the
// path a planner (no LOOPD_URL) actually takes.
func TestChatSlotEnginePathSendsAuthKey(t *testing.T) {
	const key = "strata-test-key"
	var gotAuth, gotCT string
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"engine reply"}}]}`)
	}))
	defer eng.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	t.Setenv("ENGINE_AUTH_TOKEN", key)
	c := NewClient() // RuntimeURL zero: straight to the engine
	out, err := c.ChatSlot("qwen4-35b-a3b", []ChatMessage{{Role: "user", Content: "hi"}}, 1)
	if err != nil {
		t.Fatalf("ChatSlot: %v", err)
	}
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply", out)
	}
	if want := "Bearer " + key; gotAuth != want {
		t.Errorf("Authorization = %q, want %q", gotAuth, want)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotCT)
	}
}

// TestChatSlotEnginePathNoKeyStaysKeyless checks a keyless engine
// (llama.cpp, the iGPU helper) is not handed an empty Authorization
// header — authorize() must stay a no-op when there is no key.
func TestChatSlotEnginePathNoKeyStaysKeyless(t *testing.T) {
	var gotAuth string
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer eng.Close()

	t.Setenv("OLLAMA_URL", eng.URL)
	t.Setenv("ENGINE_AUTH_TOKEN", "")
	t.Setenv("ENGINE_AUTH_FILE", filepath.Join(t.TempDir(), "absent-key"))
	c := NewClient()
	if _, err := c.ChatSlot("qwen2.5-3b", []ChatMessage{{Role: "user", Content: "hi"}}, 1); err != nil {
		t.Fatalf("ChatSlot: %v", err)
	}
	if gotAuth != "" {
		t.Errorf("Authorization = %q, want none on a keyless engine", gotAuth)
	}
}
