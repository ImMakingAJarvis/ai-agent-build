package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghpoll"
)

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestParseSinceRequiresRFC3339(t *testing.T) {
	if _, err := parseSince(""); err == nil {
		t.Fatal("an empty -since must be refused")
	}
	if _, err := parseSince("yesterday"); err == nil {
		t.Fatal("a non-RFC3339 -since must be refused")
	}
	got, err := parseSince("2026-12-12T00:00:00Z")
	if err != nil || got.UTC().Hour() != 0 {
		t.Fatalf("parse: %v %v", got, err)
	}
}

func TestLoadOrFreshRejectsAnotherReposState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := ghpoll.NewState("other/repo")
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrFresh(path, "o/r"); err == nil {
		t.Fatal("a state file for another repo must not be adopted")
	}
	got, err := loadOrFresh(filepath.Join(t.TempDir(), "new.json"), "o/r")
	if err != nil || got == nil || got.Repo != "o/r" || got.Seeded {
		t.Fatalf("a fresh state must start unseeded for the polled repo: %+v %v", got, err)
	}
}

func TestResolvePrefersFlagsThenEnv(t *testing.T) {
	t.Setenv("GITHUB_POLLER_REPO", "env/repo")
	t.Setenv("GITHUB_POLLER_INTERVAL", "30")
	o, err := parseFlags(nil)
	if err != nil {
		t.Fatal(err)
	}
	o = o.resolve()
	if o.repo != "env/repo" || o.interval != 30*time.Second {
		t.Fatalf("env not applied: %+v", o)
	}
	o2, _ := parseFlags([]string{"-repo", "flag/repo", "-interval", "5"})
	o2 = o2.resolve()
	if o2.repo != "flag/repo" || o2.interval != 5*time.Second {
		t.Fatalf("flag did not win over env: %+v", o2)
	}
}

func TestHealthEndpoints(t *testing.T) {
	s := ghpoll.NewState("o/r")
	s.Seeded = true
	s.LastPoll = time.Now().UTC().Truncate(time.Second)
	l := &ghpoll.Loop{State: s, Log: testLog()}
	mux := healthMux(l)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Fatalf("healthz: %d %q", rec.Code, rec.Body.String())
	}

	s.ConsecutiveErrors = 3
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a run of failed polls must degrade healthz, got %d", rec.Code)
	}
	s.ConsecutiveErrors = 0

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("state is not JSON: %v", err)
	}
	if st["repo"] != "o/r" || st["seeded"] != true {
		t.Fatalf("state payload is wrong: %v", st)
	}
}

const page = `[{"number":30,"state":"closed","title":"merged one","html_url":"https://github.com/o/r/pull/30",
  "draft":false,"merged_at":"2026-12-21T11:00:00Z","updated_at":"2026-12-21T11:00:00Z",
  "created_at":"2026-12-21T09:00:00Z","user":{"login":"jarvis"},
  "head":{"ref":"jarvis/x","sha":"abc123","repo":{"full_name":"o/r"}},
  "base":{"ref":"main","repo":{"full_name":"o/r"}}}]`

// TestRunOnceEndToEnd runs the whole command against a fake GitHub with a
// seeded state and a dry-run publisher: the one poll must emit the merge and
// leave a state file behind. This is the path the installer's live check runs.
func TestRunOnceEndToEnd(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/pulls") {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		io.WriteString(w, page)
	}))
	defer gh.Close()

	statePath := filepath.Join(t.TempDir(), "state.json")
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A state that already knows the repo but has never seen PR 30: the poll
	// must emit exactly one merge event.
	seed := ghpoll.NewState("o/r")
	seed.Seeded = true
	if err := seed.Save(statePath); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GITHUB_POLLER_API", gh.URL)
	t.Setenv("GITHUB_POLLER_TOKEN_FILE", tokenPath)
	t.Setenv("GITHUB_POLLER_STATE", statePath)
	t.Setenv("RABBITMQ_URL", "amqp://127.0.0.1:1") // never dialled: -dry-run

	var logs strings.Builder
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	err := run(log, []string{"-once", "-dry-run", "-repo", "o/r", "-state", statePath})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, logs.String())
	}
	out := logs.String()
	if !strings.Contains(out, `"action":"closed"`) || !strings.Contains(out, `"pr":30`) {
		t.Fatalf("the merge was not published:\n%s", out)
	}
	if !strings.Contains(out, "github.pull_request") {
		t.Fatalf("the routing key is not the wire contract:\n%s", out)
	}
	got, err := ghpoll.LoadState(statePath)
	if err != nil {
		t.Fatalf("state not persisted: %v", err)
	}
	if _, ok := got.PRs["30"]; !ok {
		t.Fatal("the polled PR was not recorded")
	}
	if !got.AlreadyPublished("ghpoll-o/r-30-closed-abc123") {
		t.Fatalf("the published id was not recorded: %+v", got.Published)
	}
}

func TestRunOnceSecondPollIsQuiet(t *testing.T) {
	var calls int
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, calls))
		io.WriteString(w, page)
	}))
	defer gh.Close()

	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	tokenPath := filepath.Join(dir, "token")
	os.WriteFile(tokenPath, []byte("tok"), 0o600)
	t.Setenv("GITHUB_POLLER_API", gh.URL)
	t.Setenv("GITHUB_POLLER_TOKEN_FILE", tokenPath)

	var logs strings.Builder
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	args := []string{"-once", "-dry-run", "-repo", "o/r", "-state", statePath}
	if err := run(log, args); err != nil {
		t.Fatalf("first run: %v\n%s", err, logs.String())
	}
	if !strings.Contains(logs.String(), `"seeded":true`) {
		t.Fatalf("the first poll should report that it seeded:\n%s", logs.String())
	}

	logs.Reset()
	if err := run(log, args); err != nil {
		t.Fatalf("second run: %v\n%s", err, logs.String())
	}
	// The second poll sees PR 30 already recorded, unchanged: no event.
	if strings.Contains(logs.String(), "dry-run event") {
		t.Fatalf("an unchanged PR re-emitted an event:\n%s", logs.String())
	}
}
