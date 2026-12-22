package taskrunner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLoopd fakes the two loopd routes the harness uses: POST /v1/tasks
// (create) and GET /v1/tasks/{id} (status). statusFn answers the poll;
// the create answer is always 201 {"id": "task-1"}. It records every
// request so tests can assert what the harness sent — and that a failed
// token read sent nothing at all.
type fakeLoopd struct {
	mu       sync.Mutex
	creates  int
	polls    int
	statusFn func(poll int) string // status for poll number poll (0-based)
	lastBody map[string]any
	errText  string
	tokens   int    // job.tokens in the poll answer (0 = none)
	opsN     int    // len(ops) in the poll answer
	round    string // job.round in the poll answer
}

func (f *fakeLoopd) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.creates++
		var doc map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &doc)
		f.lastBody = doc
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": "task-1"}`))
	})
	mux.HandleFunc("GET /v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		poll := f.polls
		f.polls++
		f.mu.Unlock()
		status := "running"
		if f.statusFn != nil {
			status = f.statusFn(poll)
		}
		ops := make([]any, f.opsN)
		for i := range ops {
			ops[i] = map[string]any{"id": "op-1"}
		}
		doc := map[string]any{
			"job": map[string]any{"status": status, "error": f.errText,
				"tokens": f.tokens, "round": f.round},
			"ops": ops,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	return mux
}

// tokenFile writes a token file (0600) and returns its path.
func tokenFile(t *testing.T, tok string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(tok), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	return p
}

// TestLoopdHarnessDone: create-then-status-done settles nil, and the
// create request carries the contract — workspace is the worktree, the
// instructions are the prompt plus the Files line, no branch, no
// acceptance, no depends_on.
func TestLoopdHarnessDone(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "done" }}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()

	dir := t.TempDir()
	h := LoopdHarness{BaseURL: srv.URL, TokenFile: tokenFile(t, "tok\n"), Poll: 10 * time.Millisecond}
	err := h.Run(context.Background(), dir, "m9-3c: do the thing\nsecond line", []string{"a.go", "b.md"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if f.creates != 1 || f.polls < 1 {
		t.Fatalf("creates = %d, polls = %d; want 1 create and at least one poll", f.creates, f.polls)
	}
	if got := f.lastBody["workspace"]; got != dir {
		t.Errorf("workspace = %v, want %q", got, dir)
	}
	if got := f.lastBody["title"]; got != "m9-3c: do the thing" {
		t.Errorf("title = %v", got)
	}
	instr, _ := f.lastBody["instructions"].(string)
	if !strings.Contains(instr, "Files: a.go, b.md") {
		t.Errorf("instructions missing Files line: %q", instr)
	}
	for _, key := range []string{"branch", "acceptance", "depends_on"} {
		if _, ok := f.lastBody[key]; ok {
			t.Errorf("create body carries %q; want it absent", key)
		}
	}
}

// TestLoopdHarnessFailed: a failed job settles with an error carrying the
// job's error text.
func TestLoopdHarnessFailed(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "failed" }, errText: "model round blew up"}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()

	h := LoopdHarness{BaseURL: srv.URL, TokenFile: tokenFile(t, "tok"), Poll: 10 * time.Millisecond}
	err := h.Run(context.Background(), t.TempDir(), "the prompt", nil)
	if err == nil {
		t.Fatal("Run: want an error for a failed job")
	}
	if !strings.Contains(err.Error(), "model round blew up") {
		t.Errorf("error %q does not carry the job's error text", err)
	}
}

// TestLoopdHarnessTimeout: a task that never settles hits the whole-round
// bound; the error says so and carries the last seen status.
func TestLoopdHarnessTimeout(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "running" }}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()

	h := LoopdHarness{
		BaseURL:   srv.URL,
		TokenFile: tokenFile(t, "tok"),
		Poll:      10 * time.Millisecond,
		Timeout:   100 * time.Millisecond,
	}
	start := time.Now()
	err := h.Run(context.Background(), t.TempDir(), "the prompt", nil)
	if err == nil {
		t.Fatal("Run: want a timeout error for a task that never settles")
	}
	if !strings.Contains(err.Error(), "did not settle") {
		t.Errorf("error %q is not a timeout error", err)
	}
	if !strings.Contains(err.Error(), "running") {
		t.Errorf("timeout error %q does not carry the last seen status", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Run took %s; the timeout bound did not fire", elapsed)
	}
}

// TestLoopdHarnessMissingToken: a missing token file is an error before
// any request reaches loopd.
func TestLoopdHarnessMissingToken(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "done" }}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()

	h := LoopdHarness{BaseURL: srv.URL, TokenFile: filepath.Join(t.TempDir(), "no-such-token")}
	err := h.Run(context.Background(), t.TempDir(), "the prompt", nil)
	if err == nil {
		t.Fatal("Run: want an error for a missing token file")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.creates != 0 || f.polls != 0 {
		t.Errorf("requests were made without a token: creates = %d, polls = %d", f.creates, f.polls)
	}
}

// TestLoopdHarnessAbandonCancelsTask: a round the harness gives up on is
// cancelled in loopd. Left running it keeps editing the worktree and holds
// the worker the retry needs (CHF-15, 2026-12-15).
func TestLoopdHarnessAbandonCancelsTask(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "claimed" }}
	cancelled := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/tasks/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		cancelled <- r.PathValue("id") + " " + r.Header.Get("Authorization")
	})
	mux.Handle("/", f.Handler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	h := LoopdHarness{BaseURL: srv.URL, TokenFile: tokenFile(t, "tok\n"),
		Poll: 10 * time.Millisecond, Timeout: 50 * time.Millisecond}
	if err := h.Run(context.Background(), t.TempDir(), "x", nil); err == nil {
		t.Fatal("Run: want a timeout error")
	}
	select {
	case got := <-cancelled:
		if got != "task-1 Bearer tok" {
			t.Errorf("cancel = %q, want %q", got, "task-1 Bearer tok")
		}
	default:
		t.Error("the abandoned task was not cancelled")
	}
}

// TestLoopdHarnessStarved: a task that sits ready with no ops, no tokens
// and no round past StarveAfter is a starved lane — the harness reports
// *LoopdStarvedError instead of waiting out the round timeout (the
// 2026-12-17..21 pattern: loopd stopped scheduling for days and every
// card burned three 45-minute attempts before blocking).
func TestLoopdHarnessStarved(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "ready" }}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()

	h := LoopdHarness{BaseURL: srv.URL, TokenFile: tokenFile(t, "tok"),
		Poll: 5 * time.Millisecond, Timeout: 10 * time.Second, StarveAfter: 30 * time.Millisecond}
	err := h.Run(context.Background(), t.TempDir(), "m9-3c: do the thing", nil)
	var starved *LoopdStarvedError
	if !errors.As(err, &starved) {
		t.Fatalf("Run err = %v, want *LoopdStarvedError", err)
	}
	if starved.ID == "" || starved.Waited < 0 {
		t.Errorf("starved error = %+v, want id and a non-negative waited duration", starved)
	}
}

// TestLoopdHarnessStarveDisabledPastTimeout: a StarveAfter at or past the
// round timeout disables the check — the timeout error stays the answer.
func TestLoopdHarnessStarveDisabledPastTimeout(t *testing.T) {
	f := &fakeLoopd{statusFn: func(int) string { return "ready" }}
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()

	h := LoopdHarness{BaseURL: srv.URL, TokenFile: tokenFile(t, "tok"),
		Poll: 5 * time.Millisecond, Timeout: 50 * time.Millisecond, StarveAfter: time.Second}
	err := h.Run(context.Background(), t.TempDir(), "m9-3c: do the thing", nil)
	var starved *LoopdStarvedError
	if errors.As(err, &starved) {
		t.Fatalf("Run err = %v, want the timeout error, not a starve", err)
	}
	if err == nil || !strings.Contains(err.Error(), "did not settle") {
		t.Fatalf("Run err = %v, want did-not-settle timeout", err)
	}
}

// TestLoopdHarnessStarveNeedsQuietTask: any sign of the runtime — tokens
// spent, ops recorded, a round set, a non-ready status — disables the
// starve check: a slow-but-alive lane must not be reported starved.
func TestLoopdHarnessStarveNeedsQuietTask(t *testing.T) {
	for name, f := range map[string]*fakeLoopd{
		"tokens": {statusFn: func(int) string { return "ready" }, tokens: 100},
		"ops":    {statusFn: func(int) string { return "ready" }, opsN: 1},
		"round":  {statusFn: func(int) string { return "ready" }, round: "r-1"},
		"status": {statusFn: func(int) string { return "claimed" }},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(f.Handler())
			defer srv.Close()
			h := LoopdHarness{BaseURL: srv.URL, TokenFile: tokenFile(t, "tok"),
				Poll: 5 * time.Millisecond, Timeout: 50 * time.Millisecond, StarveAfter: 20 * time.Millisecond}
			err := h.Run(context.Background(), t.TempDir(), "m9-3c: do the thing", nil)
			var starved *LoopdStarvedError
			if errors.As(err, &starved) {
				t.Fatalf("Run err = %v, want the timeout error, not a starve", err)
			}
		})
	}
}
