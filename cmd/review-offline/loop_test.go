package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewlocal"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

func startOfflineEngine(t *testing.T, handler http.Handler) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "engine.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return sock
}

func makeOfflineBundle(t *testing.T) (inbox, outbox string) {
	t.Helper()
	root := t.TempDir()
	inbox = filepath.Join(root, "inbox")
	outbox = filepath.Join(root, "outbox")
	dir := filepath.Join(inbox, "pr-9-r1")
	if err := os.MkdirAll(filepath.Join(dir, "tree"), 0o755); err != nil {
		t.Fatal(err)
	}
	request := []byte(`{"pr":9,"round":1,"max_rounds":3,"files":["a.go"]}`)
	if err := os.WriteFile(filepath.Join(dir, "request.json"), request, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "change.patch"), []byte("diff --git a/a.go b/a.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tree", "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return inbox, outbox
}

func testOfflineRunner(inbox, outbox, sock string) Runner {
	return Runner{
		Inbox:  inbox,
		Outbox: outbox,
		Client: reviewlocal.Client{
			URL:   "http://engine",
			Model: "m",
			HTTP:  reviewlocal.UnixHTTP(sock),
		},
		Prompt: "rules",
	}
}

func engineResponse(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(w, body)
}

func TestRunOnce(t *testing.T) {
	var calls atomic.Int32
	sock := startOfflineEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if calls.Add(1) == 1 {
			engineResponse(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"verdict-1","type":"function","function":{"name":"write_verdict","arguments":"{\"verdict\":\"approve\",\"summary\":\"looks right\",\"comments\":[]}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		engineResponse(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	inbox, outbox := makeOfflineBundle(t)
	runner := testOfflineRunner(inbox, outbox, sock)

	found, err := runner.RunOnce(context.Background())
	if err != nil || !found {
		t.Fatalf("RunOnce = (%v, %v), want (true, nil)", found, err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("engine calls = %d, want 1; the loop must stop at write_verdict", got)
	}
	verdict, err := reviewround.ReadVerdict(filepath.Join(outbox, "pr-9-r1"))
	if err != nil {
		t.Fatal(err)
	}
	if verdict.Verdict != "approve" {
		t.Errorf("verdict = %q, want approve", verdict.Verdict)
	}

	found, err = runner.RunOnce(context.Background())
	if err != nil || found {
		t.Fatalf("second RunOnce = (%v, %v), want (false, nil)", found, err)
	}
}

func TestRunOnceNoVerdict(t *testing.T) {
	tests := []struct {
		name    string
		handler http.Handler
		want    string
	}{
		{
			name: "no choices",
			handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				engineResponse(w, `{}`)
			}),
			want: "no choices",
		},
		{
			name: "server error",
			handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			}),
			want: "answered 500",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sock := startOfflineEngine(t, test.handler)
			inbox, outbox := makeOfflineBundle(t)
			runner := testOfflineRunner(inbox, outbox, sock)
			found, err := runner.RunOnce(context.Background())
			if !found || err == nil {
				t.Fatalf("RunOnce = (%v, %v), want (true, error)", found, err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %q, want it to contain %q", err, test.want)
			}
			if _, statErr := os.Stat(filepath.Join(outbox, "pr-9-r1", "verdict.json")); !os.IsNotExist(statErr) {
				t.Errorf("verdict.json exists after failed review: %v", statErr)
			}
		})
	}
}

func TestRunOnceStopsOnWriteVerdict(t *testing.T) {
	var calls atomic.Int32
	sock := startOfflineEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		engineResponse(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"read-1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	inbox, outbox := makeOfflineBundle(t)
	runner := testOfflineRunner(inbox, outbox, sock)
	runner.MaxTurns = 3

	found, err := runner.RunOnce(context.Background())
	if !found || err == nil {
		t.Fatalf("RunOnce = (%v, %v), want (true, error)", found, err)
	}
	if !strings.Contains(err.Error(), "no verdict after 3 turns") {
		t.Errorf("error = %q, want the turn-limit error", err)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("engine calls = %d, want MaxTurns (3)", got)
	}
	if _, statErr := os.Stat(filepath.Join(outbox, "pr-9-r1", "verdict.json")); !os.IsNotExist(statErr) {
		t.Errorf("verdict.json exists after turn-limit failure: %v", statErr)
	}
}
