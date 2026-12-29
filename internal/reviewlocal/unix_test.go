package reviewlocal

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestUnixHTTP(t *testing.T) {
	sock := t.TempDir() + "/engine.sock"
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen on unix socket: %v", err)
	}

	mux := http.NewServeMux()
	var mu sync.Mutex
	var recordedPath, recordedBody string
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		recordedPath = r.URL.Path
		recordedBody = string(raw)
		mu.Unlock()
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"total_tokens":3}}`)
	})

	done := make(chan struct{})
	go func() {
		_ = http.Serve(listener, mux)
		close(done)
	}()
	defer func() {
		_ = listener.Close()
		<-done
	}()

	client := Client{URL: "http://engine", Model: "m", HTTP: UnixHTTP(sock)}
	reply, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, 10)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if reply.Content != "ok" {
		t.Errorf("content = %q, want ok", reply.Content)
	}
	if reply.Tokens != 3 {
		t.Errorf("tokens = %d, want 3", reply.Tokens)
	}
	mu.Lock()
	path, body := recordedPath, recordedBody
	mu.Unlock()
	if path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", path)
	}
	if !strings.Contains(body, `"content":"hi"`) {
		t.Errorf("request body = %q, want it to contain the user message", body)
	}

	second := Client{URL: "http://127.0.0.1:1", Model: "m", HTTP: UnixHTTP(sock)}
	reply, err = second.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, 10)
	if err != nil {
		t.Fatalf("Chat with unreachable URL host: %v", err)
	}
	if reply.Content != "ok" || reply.Tokens != 3 {
		t.Errorf("reply = content %q, tokens %d; want ok and 3", reply.Content, reply.Tokens)
	}
	mu.Lock()
	path = recordedPath
	mu.Unlock()
	if path != "/v1/chat/completions" {
		t.Errorf("second request path = %q, want /v1/chat/completions", path)
	}
}
