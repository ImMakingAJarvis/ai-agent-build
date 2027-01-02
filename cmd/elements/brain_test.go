package elements

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testBrainOutput struct {
	OK bool `json:"ok"`
}

func writeTestBrainReply(w http.ResponseWriter, status int, content string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status == http.StatusOK {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]string{"content": content},
			}},
		})
	}
}

func testBrainClient(server *httptest.Server) *Brain {
	return &Brain{
		URL:   server.URL + "/v1",
		Key:   "test-key",
		Model: "test-model",
		HTTP:  server.Client(),
	}
}

func TestBrain(t *testing.T) {
	t.Setenv("ELEMENTS_BRAIN_WAIT_S", "0")

	t.Run("good reply", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("path = %q", r.URL.Path)
			}
			var payload struct {
				Model    string `json:"model"`
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
				Stream      bool    `json:"stream"`
				Temperature float64 `json:"temperature"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode request: %v", err)
			}
			if payload.Model != "test-model" || payload.Stream || payload.Temperature != 0.2 {
				t.Errorf("unexpected request: %+v", payload)
			}
			if len(payload.Messages) != 2 || payload.Messages[0].Role != "system" || payload.Messages[0].Content != "system" || payload.Messages[1].Role != "user" || payload.Messages[1].Content != "user" {
				t.Errorf("unexpected messages: %+v", payload.Messages)
			}
			writeTestBrainReply(w, http.StatusOK, `{"ok":true}`)
		}))
		defer server.Close()

		var out testBrainOutput
		if err := testBrainClient(server).Ask(context.Background(), "system", "user", &out); err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if !out.OK {
			t.Fatal("answer was not decoded")
		}
	})

	t.Run("fenced reply and alias", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeTestBrainReply(w, http.StatusOK, "```json\n{\"ok\":true}\n```")
		}))
		defer server.Close()

		var out testBrainOutput
		if err := testBrainClient(server).AskJSON(context.Background(), "system", "user", &out); err != nil {
			t.Fatalf("AskJSON: %v", err)
		}
		if !out.OK {
			t.Fatal("fenced answer was not decoded")
		}
	})

	t.Run("retry after invalid JSON", func(t *testing.T) {
		var requests int
		var users []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			var payload struct {
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if len(payload.Messages) == 2 {
				users = append(users, payload.Messages[1].Content)
			}
			if requests < 3 {
				writeTestBrainReply(w, http.StatusOK, "not JSON")
				return
			}
			writeTestBrainReply(w, http.StatusOK, `{"ok":true}`)
		}))
		defer server.Close()

		var out testBrainOutput
		if err := testBrainClient(server).Ask(context.Background(), "system", "user", &out); err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if requests != 3 || !out.OK {
			t.Fatalf("requests = %d, out = %+v", requests, out)
		}
		if len(users) != 3 {
			t.Fatalf("recorded %d user messages", len(users))
		}
		for _, attempt := range users[1:] {
			if !strings.Contains(attempt, "Your previous reply was not valid JSON:") {
				t.Errorf("retry did not include parse error: %q", attempt)
			}
		}
	})

	t.Run("three invalid replies", func(t *testing.T) {
		var requests int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			writeTestBrainReply(w, http.StatusOK, "not JSON")
		}))
		defer server.Close()

		var out testBrainOutput
		err := testBrainClient(server).Ask(context.Background(), "system", "user", &out)
		if err == nil || !strings.Contains(err.Error(), "3 attempts") {
			t.Fatalf("error = %v", err)
		}
		if requests != 3 {
			t.Fatalf("requests = %d", requests)
		}
	})

	t.Run("swap window responses do not consume attempts", func(t *testing.T) {
		var requests int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			switch requests {
			case 1, 2:
				writeTestBrainReply(w, http.StatusServiceUnavailable, "")
			case 3:
				writeTestBrainReply(w, http.StatusOK, "not JSON")
			default:
				writeTestBrainReply(w, http.StatusOK, `{"ok":true}`)
			}
		}))
		defer server.Close()

		var out testBrainOutput
		if err := testBrainClient(server).Ask(context.Background(), "system", "user", &out); err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if requests != 4 || !out.OK {
			t.Fatalf("requests = %d, out = %+v", requests, out)
		}
	})

	t.Run("bearer key file", func(t *testing.T) {
		keyFile := filepath.Join(t.TempDir(), "brain.key")
		if err := os.WriteFile(keyFile, []byte("secret-key\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer secret-key" {
				t.Errorf("Authorization = %q", got)
			}
			writeTestBrainReply(w, http.StatusOK, `{"ok":true}`)
		}))
		defer server.Close()
		t.Setenv("ELEMENTS_BRAIN_KEY_FILE", keyFile)
		t.Setenv("ELEMENTS_BRAIN_URL", server.URL+"/v1")
		t.Setenv("ELEMENTS_BRAIN_MODEL", "test-model")

		var out testBrainOutput
		if err := NewBrain().Ask(context.Background(), "system", "user", &out); err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if !out.OK {
			t.Fatal("answer was not decoded")
		}
	})

	t.Run("cancel while waiting", func(t *testing.T) {
		t.Setenv("ELEMENTS_BRAIN_WAIT_S", "1")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeTestBrainReply(w, http.StatusServiceUnavailable, "")
		}))
		defer server.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(25 * time.Millisecond)
			cancel()
		}()

		var out testBrainOutput
		err := testBrainClient(server).Ask(ctx, "system", "user", &out)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})

	t.Run("strip fence variants", func(t *testing.T) {
		for _, input := range []string{
			"```json\n{\"ok\":true}\n```",
			"```JSON\n{\"ok\":true}\n```",
			"json\n{\"ok\":true}",
			"{\"ok\":true}\n```",
		} {
			if got := stripFence(input); got != `{"ok":true}` {
				t.Errorf("stripFence(%q) = %q", input, got)
			}
		}
	})
}
