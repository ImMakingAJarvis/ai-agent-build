package main

// Card ELR-114: stop, pause and restart on a job the runtime loop
// claims go to loopd's cancel endpoint ({"then": ...}) instead of the
// store; a loopd that cannot be reached is an error, not a silent
// store write.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// loopTestServer answers 2xx and records what it saw.
type loopTestServer struct {
	*httptest.Server
	path    atomic.Value // string
	body    atomic.Value // string
	auth    atomic.Value // string
	hits    atomic.Int32
}

func newLoopTestServer(t *testing.T) *loopTestServer {
	t.Helper()
	s := &loopTestServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.path.Store(r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		s.body.Store(string(b))
		s.auth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"x","status":"parked"}`))
	}))
	t.Cleanup(s.Close)
	return s
}

// loopJobIngested puts a claimed loop job into a fresh store.
func loopJobIngested(t *testing.T, id string) *agentjob.Store {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(store.Close)
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "j", Instructions: "i", Driver: "loop"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := store.SetStatus(id, agentjob.State{Status: agentjob.Claimed}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	return store
}

func TestStopLoopJobPostsToCancel(t *testing.T) {
	srv := newLoopTestServer(t)
	t.Setenv("LOOPD_URL", srv.URL)
	store := loopJobIngested(t, "lj")

	if err := stopJob(store, "lj"); err != nil {
		t.Fatalf("stopJob: %v", err)
	}
	if got := srv.path.Load().(string); got != "/v1/tasks/lj/cancel" {
		t.Fatalf("path = %q, want /v1/tasks/lj/cancel", got)
	}
	if got := srv.body.Load().(string); got != `{"then":"stop"}` {
		t.Fatalf("body = %q, want {\"then\":\"stop\"}", got)
	}
	job, err := store.Get("lj")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Claimed {
		t.Fatalf("job status = %q, want %q — the CLI must not edit the store of a loop job", job.Status, agentjob.Claimed)
	}
}

func TestPauseSendsThenPause(t *testing.T) {
	srv := newLoopTestServer(t)
	t.Setenv("LOOPD_URL", srv.URL)
	store := loopJobIngested(t, "lj")

	if err := pauseJob(store, "lj"); err != nil {
		t.Fatalf("pauseJob: %v", err)
	}
	if got := srv.path.Load().(string); got != "/v1/tasks/lj/cancel" {
		t.Fatalf("path = %q, want /v1/tasks/lj/cancel", got)
	}
	if got := srv.body.Load().(string); got != `{"then":"pause"}` {
		t.Fatalf("body = %q, want {\"then\":\"pause\"}", got)
	}
	if srv.hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", srv.hits.Load())
	}
}

// TestStopLocalJobUsesStore: a local job takes the old signal-file path
// — no request reaches loopd at all.
func TestStopLocalJobUsesStore(t *testing.T) {
	srv := newLoopTestServer(t)
	t.Setenv("LOOPD_URL", srv.URL)
	t.Setenv("JARVIS_CONF", t.TempDir())
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(store.Close)
	if _, err := store.Ingest(agentjob.Spec{ID: "lj2", Title: "j", Instructions: "i"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := store.SetStatus("lj2", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatalf("running: %v", err)
	}
	// The watcher's job, played by a goroutine: park the job shortly
	// after the signal is written, so stopJob's poll ends quickly.
	go func() {
		time.Sleep(time.Second)
		_ = store.Stop("lj2")
	}()

	if err := stopJob(store, "lj2"); err != nil {
		t.Fatalf("stopJob: %v", err)
	}
	if n := srv.hits.Load(); n != 0 {
		t.Fatalf("loopd hits = %d, want 0 — a local job never reaches loopd", n)
	}
	job, err := store.Get("lj2")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Parked {
		t.Fatalf("job status = %q, want %q", job.Status, agentjob.Parked)
	}
}

// TestStopLoopJobLoopdDownExits1: a loopd that cannot be reached is an
// error — the CLI must not fall back to a store write the loop would
// overwrite.
func TestStopLoopJobLoopdDownExits1(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	t.Setenv("LOOPD_URL", deadURL)
	store := loopJobIngested(t, "lj3")

	if err := stopJob(store, "lj3"); err == nil {
		t.Fatal("stopJob = nil, want an error for an unreachable loopd")
	}
	job, err := store.Get("lj3")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Claimed {
		t.Fatalf("job status = %q, want %q — no silent store write", job.Status, agentjob.Claimed)
	}
}

func TestSignalSendsBearerToken(t *testing.T) {
	srv := newLoopTestServer(t)
	t.Setenv("LOOPD_URL", srv.URL)
	tokFile := t.TempDir() + "/token"
	if err := os.WriteFile(tokFile, []byte("tok-abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOOPD_TOKEN_FILE", tokFile)
	store := loopJobIngested(t, "lj")

	if err := stopJob(store, "lj"); err != nil {
		t.Fatalf("stopJob: %v", err)
	}
	if got := srv.auth.Load().(string); got != "Bearer tok-abc" {
		t.Fatalf("Authorization = %q, want %q", got, "Bearer tok-abc")
	}
}
