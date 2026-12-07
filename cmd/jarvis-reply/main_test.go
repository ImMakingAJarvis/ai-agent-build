package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
)

// TestReplyToEngineSendsIDSlot is the acceptance test for s5.1: the reply
// request must carry the id_slot field pinning it to the chat slot.
func TestReplyToEngineSendsIDSlot(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"hi there"}}]}`)
	}))
	defer srv.Close()

	msgs := buildMessages("s5.1", "Chat goes to the chat slot", "building", "hello")
	out, err := replyToEngine(srv.URL, "jarvis-brain", 1, msgs, 5*time.Second)
	if err != nil {
		t.Fatalf("replyToEngine: %v", err)
	}
	if out != "hi there" {
		t.Errorf("reply = %q, want %q", out, "hi there")
	}
	if got["model"] != "jarvis-brain" {
		t.Errorf("model = %v, want jarvis-brain", got["model"])
	}
	if got["id_slot"] != float64(1) {
		t.Errorf("id_slot = %v, want 1", got["id_slot"])
	}
	if got["max_tokens"] != float64(replyMaxTokens) {
		t.Errorf("max_tokens = %v, want %d", got["max_tokens"], replyMaxTokens)
	}
	if got["stream"] != false {
		t.Errorf("stream = %v, want false", got["stream"])
	}
	raw, _ := json.Marshal(got)
	if !contains(string(raw), "Nathan: hello") {
		t.Errorf("request messages missing Nathan's message: %s", raw)
	}
}

// TestReplyToEngineTimesOut checks the 2-minute-limit path: a slow engine
// yields context.DeadlineExceeded, which main turns into the busy message.
func TestReplyToEngineTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"too late"}}]}`)
	}))
	defer srv.Close()

	_, err := replyToEngine(srv.URL, "jarvis-brain", 1,
		[]chatMessage{{Role: "user", Content: "hello"}}, 100*time.Millisecond)
	if err == nil {
		t.Fatal("expected error on timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestReplyToEngineEngineError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := replyToEngine(srv.URL, "jarvis-brain", 1,
		[]chatMessage{{Role: "user", Content: "hello"}}, 5*time.Second)
	if err == nil {
		t.Fatal("expected error on 500")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, must not look like a timeout", err)
	}
}

func TestBuildMessages(t *testing.T) {
	msgs := buildMessages("s5.1", "Chat slot", "line-a\nline-b", "what's up?")
	if len(msgs) != 2 {
		t.Fatalf("got %d messages, want 2", len(msgs))
	}
	if msgs[0].Role != "system" {
		t.Errorf("first message role = %q, want system", msgs[0].Role)
	}
	u := msgs[1]
	if u.Role != "user" {
		t.Errorf("second message role = %q, want user", u.Role)
	}
	for _, want := range []string{"s5.1", "Chat slot", "line-b", "what's up?"} {
		if !contains(u.Content, want) {
			t.Errorf("user message missing %q:\n%s", want, u.Content)
		}
	}
}

func TestBusyMessage(t *testing.T) {
	if got := busyMessage("s5.1"); got != "I'm busy on s5.1, I'll answer after it" {
		t.Errorf("busyMessage = %q", got)
	}
	if got := busyMessage(""); got == "" {
		t.Error("busyMessage(\"\") must not be empty")
	}
}

func TestSlotFlag(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("CHAT_SLOT_ID", "")
		if got := slotFlag(""); got != defaultSlot {
			t.Errorf("slotFlag = %d, want %d", got, defaultSlot)
		}
	})
	t.Run("env", func(t *testing.T) {
		t.Setenv("CHAT_SLOT_ID", "3")
		if got := slotFlag(""); got != 3 {
			t.Errorf("slotFlag = %d, want 3", got)
		}
	})
	t.Run("flag wins", func(t *testing.T) {
		t.Setenv("CHAT_SLOT_ID", "3")
		if got := slotFlag("2"); got != 2 {
			t.Errorf("slotFlag = %d, want 2", got)
		}
	})
}

// TestJarvisReplyStillPinned (ELR-120): after the CHAT_SLOT_ID reader
// moved to models.ChatSlotFromEnv, the reply must still be pinned to the
// slot CHAT_SLOT_ID names.
func TestJarvisReplyStillPinned(t *testing.T) {
	var gotIDSlot any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotIDSlot = body["id_slot"]
		fmt.Fprint(w, `{"choices":[{"message":{"content":"still pinned"}}]}`)
	}))
	defer srv.Close()

	t.Setenv("CHAT_SLOT_ID", "4")
	slotID := slotFlag("") // --slot unset: the env reader
	if slotID != 4 {
		t.Fatalf("slotFlag = %d, want 4 (CHAT_SLOT_ID)", slotID)
	}
	out, err := replyToEngine(srv.URL, "jarvis-brain", slotID,
		[]chatMessage{{Role: "user", Content: "hello"}}, 5*time.Second)
	if err != nil {
		t.Fatalf("replyToEngine: %v", err)
	}
	if out != "still pinned" {
		t.Errorf("reply = %q, want %q", out, "still pinned")
	}
	if gotIDSlot != float64(4) {
		t.Errorf("id_slot = %v, want 4 (CHAT_SLOT_ID)", gotIDSlot)
	}
}

func TestReadLocalEnv(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.env"),
		[]byte("# comment\nENGINE_URL=http://localhost:9999\nLOCAL_MODEL=brain\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := readLocalEnv(dir)
	if env["ENGINE_URL"] != "http://localhost:9999" {
		t.Errorf("ENGINE_URL = %q", env["ENGINE_URL"])
	}
	if env["LOCAL_MODEL"] != "brain" {
		t.Errorf("LOCAL_MODEL = %q", env["LOCAL_MODEL"])
	}

	if got := envOr("ENGINE_URL", "def", env); got != "http://localhost:9999" {
		t.Errorf("envOr = %q", got)
	}
	if got := envOr("MISSING_KEY", "def", env); got != "def" {
		t.Errorf("envOr = %q", got)
	}
}

func TestReadLocalEnvMissingFile(t *testing.T) {
	env := readLocalEnv(t.TempDir())
	if len(env) != 0 {
		t.Errorf("env = %v, want empty", env)
	}
	if got := envOr("ENGINE_URL", "def", env); got != "def" {
		t.Errorf("envOr = %q", got)
	}
}

// captureStderr runs fn with os.Stderr pointed at a pipe and returns what
// fn wrote to it.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	fn()
	w.Close()
	os.Stderr = old
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	return string(b)
}

// TestReplyUsesRuntime (m5-5k): with a runtime configured, the reply goes
// to the runtime's /v1/chat and the engine sees no request.
func TestReplyUsesRuntime(t *testing.T) {
	var engineCalls int
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engineCalls++
		fmt.Fprint(w, `{"choices":[{"message":{"content":"engine reply"}}]}`)
	}))
	defer eng.Close()
	var body map[string]any
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat" {
			t.Errorf("path = %q, want /v1/chat", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		fmt.Fprint(w, `{"id":"1","object":"chat.completion",
			"choices":[{"index":0,"message":{"role":"assistant","content":"runtime reply"},
			"finish_reason":"stop"}]}`)
	}))
	defer rt.Close()

	stderr := captureStderr(t, func() {
		out, err := reply([]chatMessage{{Role: "user", Content: "hello"}},
			rt.URL, "tok", eng.URL, "jarvis-brain", 1, 5*time.Second)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		if out != "runtime reply" {
			t.Errorf("reply = %q, want the runtime's reply", out)
		}
	})
	if engineCalls != 0 {
		t.Errorf("engine called %d times, want 0", engineCalls)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty (no fallback)", stderr)
	}
	if body["class"] != "chat" {
		t.Errorf("class = %v, want chat", body["class"])
	}
	if body["stream"] != false {
		t.Errorf("stream = %v, want false", body["stream"])
	}
	if body["max_tokens"] != float64(replyMaxTokens) {
		t.Errorf("max_tokens = %v, want %d", body["max_tokens"], replyMaxTokens)
	}
}

// TestReplyFallsBackToEngine (m5-5k): a runtime that answers 503 falls
// back to the engine, with one fallback line on stderr.
func TestReplyFallsBackToEngine(t *testing.T) {
	var engineCalls int
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engineCalls++
		fmt.Fprint(w, `{"choices":[{"message":{"content":"engine reply"}}]}`)
	}))
	defer eng.Close()
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "chat is busy", http.StatusServiceUnavailable)
	}))
	defer rt.Close()

	var out string
	stderr := captureStderr(t, func() {
		var cerr error
		out, cerr = reply([]chatMessage{{Role: "user", Content: "hello"}},
			rt.URL, "tok", eng.URL, "jarvis-brain", 1, 5*time.Second)
		if cerr != nil {
			t.Fatalf("reply: %v", cerr)
		}
	})
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply (fallback)", out)
	}
	if engineCalls != 1 {
		t.Errorf("engine called %d times, want 1", engineCalls)
	}
	if !strings.Contains(stderr, "jarvis-reply: runtime unavailable") ||
		!strings.Contains(stderr, "using the engine") {
		t.Errorf("stderr missing the fallback line: %q", stderr)
	}
}

// TestReplyNoRuntimeConfigured (m5-5k): LOOPD_URL unset means the runtime
// is not used at all — the engine answers and no new stderr line appears.
func TestReplyNoRuntimeConfigured(t *testing.T) {
	t.Setenv("LOOPD_URL", "")
	var engineCalls int
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engineCalls++
		fmt.Fprint(w, `{"choices":[{"message":{"content":"engine reply"}}]}`)
	}))
	defer eng.Close()

	runtimeURL, runtimeToken := models.RuntimeFromEnv()
	if runtimeURL != "" || runtimeToken != "" {
		t.Fatalf("RuntimeFromEnv = %q, %q; want both empty", runtimeURL, runtimeToken)
	}
	stderr := captureStderr(t, func() {
		out, err := reply([]chatMessage{{Role: "user", Content: "hello"}},
			runtimeURL, runtimeToken, eng.URL, "jarvis-brain", 1, 5*time.Second)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		if out != "engine reply" {
			t.Errorf("reply = %q, want the engine's reply", out)
		}
	})
	if engineCalls != 1 {
		t.Errorf("engine called %d times, want 1", engineCalls)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty (no runtime configured)", stderr)
	}
}

// TestAskRuntimeBearer (m5-5k): a configured token is sent as the
// Authorization bearer header; an empty token sends no header.
func TestAskRuntimeBearer(t *testing.T) {
	var gotAuth string
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer rt.Close()

	out, err := askRuntime(rt.URL, "tok-123",
		[]chatMessage{{Role: "user", Content: "hi"}}, replyMaxTokens)
	if err != nil {
		t.Fatalf("askRuntime: %v", err)
	}
	if out != "ok" {
		t.Errorf("reply = %q, want ok", out)
	}
	if gotAuth != "Bearer tok-123" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer tok-123")
	}

	gotAuth = "unset"
	rt2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer rt2.Close()
	if _, err := askRuntime(rt2.URL, "",
		[]chatMessage{{Role: "user", Content: "hi"}}, replyMaxTokens); err != nil {
		t.Fatalf("askRuntime (no token): %v", err)
	}
	if gotAuth != "" {
		t.Errorf("Authorization = %q, want absent when the token is empty", gotAuth)
	}
}

// TestReplyRuntimeEmptyFallsBack (m5-5k): a runtime reply with empty
// content is treated as a failure — the engine answers and the fallback
// line lands on stderr.
func TestReplyRuntimeEmptyFallsBack(t *testing.T) {
	var engineCalls int
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engineCalls++
		fmt.Fprint(w, `{"choices":[{"message":{"content":"engine reply"}}]}`)
	}))
	defer eng.Close()
	rt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":""}}]}`)
	}))
	defer rt.Close()

	var out string
	stderr := captureStderr(t, func() {
		var cerr error
		out, cerr = reply([]chatMessage{{Role: "user", Content: "hello"}},
			rt.URL, "tok", eng.URL, "jarvis-brain", 1, 5*time.Second)
		if cerr != nil {
			t.Fatalf("reply: %v", cerr)
		}
	})
	if out != "engine reply" {
		t.Errorf("reply = %q, want the engine's reply (fallback)", out)
	}
	if engineCalls != 1 {
		t.Errorf("engine called %d times, want 1", engineCalls)
	}
	if !strings.Contains(stderr, "jarvis-reply: runtime unavailable") ||
		!strings.Contains(stderr, "empty reply") {
		t.Errorf("stderr missing the fallback line: %q", stderr)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		})())
}
