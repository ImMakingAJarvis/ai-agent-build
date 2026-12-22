package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// The dashboard half of the benchmark runner exchange (benchrunsubmit.go):
// it reads the runner's DATA/recipes.json and DATA/queue.json and writes
// request files into DATA/requests/. Every test points
// BENCHRUN_RESULTS_DIR at a temp dir, so benchDataDir() is that dir's parent
// and nothing touches the live ~/.local/share/jarvis.

const benchRecipesJSON = `[
  {"name":"nano-compact","description":"Nano 4B compact battery","timeout_minutes":45},
  {"name":"nano-ultra","description":"Nano Ultra long context","timeout_minutes":120}
]`

// benchData returns the runner's $DATA for a test: BENCHRUN_RESULTS_DIR is
// set to <data>/runs, which is the live layout.
func benchData(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BENCHRUN_RESULTS_DIR", filepath.Join(data, "runs"))
	if got := benchDataDir(); got != data {
		t.Fatalf("benchDataDir() = %q, want %q", got, data)
	}
	return data
}

func benchWriteJSON(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// benchRequestFiles lists the request files the runner would glob: the
// top-level *.json of DATA/requests (the runner's rejected/ subdir and the
// .pending-* temp names are not requests).
func benchRequestFiles(t *testing.T, data string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(data, "requests"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	return out
}

// benchPost sends a POST through a mux wired the way the route table wires
// it: owner-gated. A viewer of nil is the auth-off bypass owner.
func benchPost(t *testing.T, s *Server, path, contentType, body string, viewer *users.User) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	switch path {
	case "/api/benchruns/submit":
		mux.Handle("POST /api/benchruns/submit", s.requireOwner(s.handleBenchrunSubmit))
	case "/api/benchruns/cancel":
		mux.Handle("POST /api/benchruns/cancel", s.requireOwner(s.handleBenchrunCancel))
	default:
		t.Fatalf("unknown bench path %q", path)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if viewer != nil {
		req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestLoadBenchRecipes: the snapshot parses, and a missing or broken file is
// nil (the page then offers no checkboxes) rather than an error the report
// page cannot swallow.
func TestLoadBenchRecipes(t *testing.T) {
	data := benchData(t)
	got := loadBenchRecipes(data)
	if got != nil {
		t.Fatalf("missing recipes.json = %+v, want nil", got)
	}

	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	got = loadBenchRecipes(data)
	if len(got) != 2 || got[0].Name != "nano-compact" || got[0].TimeoutMinutes != 45 {
		t.Fatalf("recipes = %+v", got)
	}
	if got[1].Description != "Nano Ultra long context" {
		t.Errorf("description = %q", got[1].Description)
	}

	benchWriteJSON(t, filepath.Join(data, "recipes.json"), `{"not":"a list"}`)
	if got := loadBenchRecipes(data); got != nil {
		t.Errorf("bad file = %+v, want nil", got)
	}
	// A nameless entry cannot be submitted, so it is not offered either.
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), `[{"name":"","description":"x"}]`)
	if got := loadBenchRecipes(data); len(got) != 0 {
		t.Errorf("nameless entry kept: %+v", got)
	}
}

// TestLoadBenchQueueAlive: Alive is the file's mtime, nothing else — a fresh
// snapshot is alive, an old one is not, and a missing file is not alive with
// no rows.
func TestLoadBenchQueueAlive(t *testing.T) {
	data := benchData(t)
	path := filepath.Join(data, "queue.json")

	q := loadBenchQueue(data)
	if q.Alive || q.Runs != nil {
		t.Fatalf("missing queue.json = %+v, want {false nil}", q)
	}

	benchWriteJSON(t, path, `{"updated":1,"service":"up","runs":[
		{"id":7,"recipe":"nano-compact","status":"queued","queued_at":1766400000.5,"error":null},
		{"id":6,"recipe":"nano-ultra","status":"done","queued_at":1766390000,"error":""}]}`)
	q = loadBenchQueue(data)
	if !q.Alive {
		t.Error("a just-written queue.json must be alive")
	}
	if len(q.Runs) != 2 || q.Runs[0].ID != 7 || q.Runs[0].Status != "queued" {
		t.Fatalf("runs = %+v", q.Runs)
	}
	if q.Updated != 1 {
		t.Errorf("updated = %v", q.Updated)
	}

	old := time.Now().Add(-2 * benchQueueStaleAfter)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if q := loadBenchQueue(data); q.Alive {
		t.Error("a queue.json older than the staleness window must not be alive")
	}

	// Broken JSON still reports liveness from the mtime alone.
	benchWriteJSON(t, path, `{`)
	if err := os.Chtimes(path, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if q := loadBenchQueue(data); !q.Alive || q.Runs != nil {
		t.Errorf("broken queue.json = %+v, want alive with no rows", q)
	}
}

// TestBenchSubmitWritesOneRequestFile: a valid submit writes exactly one
// request file, named <unixnano>-submit.json, holding the payload the
// runner's ingest_requests() expects.
func TestBenchSubmitWritesOneRequestFile(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[]}`)
	s := newTestServer(t)

	rec := benchPost(t, s, "/api/benchruns/submit", "application/json",
		`{"recipes":["nano-compact","nano-ultra"]}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["ok"] != true {
		t.Errorf("response = %v, want ok:true", resp)
	}

	files := benchRequestFiles(t, data)
	if len(files) != 1 {
		t.Fatalf("request files = %v, want exactly one", files)
	}
	if !strings.HasSuffix(files[0], "-submit.json") {
		t.Errorf("name %q must end in -submit.json (the runner globs *.json)", files[0])
	}
	// <unixnano> sorts the runner's ingest by time: 19 digits now.
	stem := strings.TrimSuffix(files[0], "-submit.json")
	if len(stem) != 19 {
		t.Errorf("name %q does not start with a unix-nanosecond stamp", files[0])
	}
	b, err := os.ReadFile(filepath.Join(data, "requests", files[0]))
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	if req["action"] != "submit" || req["priority"] != float64(0) {
		t.Errorf("payload = %v", req)
	}
	got, _ := json.Marshal(req["recipes"])
	if string(got) != `["nano-compact","nano-ultra"]` {
		t.Errorf("recipes = %s", got)
	}
	// No temp files left behind beside it.
	ents, _ := os.ReadDir(filepath.Join(data, "requests"))
	if len(ents) != 1 {
		t.Errorf("requests/ holds %d entries, want 1", len(ents))
	}
}

// TestBenchSubmitFormPost: the same submit through the form the page's
// checkboxes post (application/x-www-form-urlencoded).
func TestBenchSubmitFormPost(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[]}`)
	s := newTestServer(t)

	form := url.Values{"recipes": {"nano-ultra", "  ", ""}}
	rec := benchPost(t, s, "/api/benchruns/submit", "application/x-www-form-urlencoded",
		form.Encode(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("form submit code=%d body=%s", rec.Code, rec.Body.String())
	}
	files := benchRequestFiles(t, data)
	if len(files) != 1 {
		t.Fatalf("request files = %v", files)
	}
	b, _ := os.ReadFile(filepath.Join(data, "requests", files[0]))
	if !strings.Contains(string(b), `"nano-ultra"`) {
		t.Errorf("payload = %s", b)
	}
}

// TestBenchSubmitRejects: nothing is written for an unknown recipe, an empty
// pick, a batch over the runner's cap, or a runner that is not publishing —
// the last is a 409, because the file would sit unseen in requests/.
func TestBenchSubmitRejects(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[]}`)
	s := newTestServer(t)

	cases := []struct {
		name, contentType, body, want string
	}{
		{"unknown recipe", "application/json", `{"recipes":["nano-compact","nope"]}`, "unknown recipe: nope"},
		{"no recipes", "application/json", `{"recipes":[]}`, "pick at least one"},
		{"over the cap", "application/json",
			`{"recipes":["nano-compact","nano-compact","nano-compact","nano-compact","nano-compact","nano-compact","nano-compact","nano-compact","nano-compact"]}`,
			"at most 8"},
		{"bad JSON", "application/json", `{"recipes":`, "bad JSON body"},
	}
	for _, tc := range cases {
		rec := benchPost(t, s, "/api/benchruns/submit", tc.contentType, tc.body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: code=%d body=%s, want 400", tc.name, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: body = %s, want it to say %q", tc.name, rec.Body.String(), tc.want)
		}
	}
	if files := benchRequestFiles(t, data); len(files) != 0 {
		t.Errorf("rejected submits wrote files: %v", files)
	}
}

// TestBenchSubmitServiceDownIs409 is the same 409 as its own test: it needs
// its own BENCHRUN_RESULTS_DIR, so it cannot share the table above.
func TestBenchSubmitServiceDownIs409(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[]}`)
	stale := time.Now().Add(-2 * benchQueueStaleAfter)
	if err := os.Chtimes(filepath.Join(data, "queue.json"), stale, stale); err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t)

	rec := benchPost(t, s, "/api/benchruns/submit", "application/json",
		`{"recipes":["nano-compact"]}`, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code=%d body=%s, want 409", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not responding") {
		t.Errorf("body = %s", rec.Body.String())
	}
	if files := benchRequestFiles(t, data); len(files) != 0 {
		t.Errorf("a refused submit wrote %v", files)
	}

	// A missing queue.json is the same verdict: no runner, no snapshot.
	other := benchData(t)
	benchWriteJSON(t, filepath.Join(other, "recipes.json"), benchRecipesJSON)
	rec = benchPost(t, s, "/api/benchruns/submit", "application/json",
		`{"recipes":["nano-compact"]}`, nil)
	if rec.Code != http.StatusConflict {
		t.Errorf("missing queue.json code=%d, want 409", rec.Code)
	}
}

// TestBenchSubmitOwnerOnly: the write endpoints take the brain off the 4090,
// so a member gets 403 and no file (the same gate as a channel post).
func TestBenchSubmitOwnerOnly(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[]}`)
	s := newTestServer(t)

	member := &users.User{ID: "partner", Role: users.RoleMember}
	for _, path := range []string{"/api/benchruns/submit", "/api/benchruns/cancel"} {
		rec := benchPost(t, s, path, "application/json", `{"recipes":["nano-compact"],"id":1}`, member)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: member code=%d, want 403", path, rec.Code)
		}
	}
	if files := benchRequestFiles(t, data); len(files) != 0 {
		t.Errorf("a member wrote %v", files)
	}
}

// TestBenchCancel: only a row the snapshot calls 'queued' is cancellable, and
// cancelling it writes one <unixnano>-cancel.json.
func TestBenchCancel(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[
		{"id":7,"recipe":"nano-compact","status":"queued","queued_at":1766400000},
		{"id":6,"recipe":"nano-ultra","status":"running","queued_at":1766390000},
		{"id":5,"recipe":"nano-ultra","status":"done","queued_at":1766380000}]}`)
	s := newTestServer(t)

	for _, bad := range []struct{ body, want string }{
		{`{"id":6}`, "is running, not queued"},
		{`{"id":5}`, "is done, not queued"},
		{`{"id":99}`, "no run #99"},
		{`{"id":0}`, "positive run id"},
		{`{"id":"seven"}`, "bad JSON body"},
	} {
		rec := benchPost(t, s, "/api/benchruns/cancel", "application/json", bad.body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("cancel %s: code=%d body=%s, want 400", bad.body, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), bad.want) {
			t.Errorf("cancel %s: body = %s, want it to say %q", bad.body, rec.Body.String(), bad.want)
		}
	}
	if files := benchRequestFiles(t, data); len(files) != 0 {
		t.Fatalf("a refused cancel wrote %v", files)
	}

	rec := benchPost(t, s, "/api/benchruns/cancel", "application/json", `{"id":7}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel code=%d body=%s", rec.Code, rec.Body.String())
	}
	files := benchRequestFiles(t, data)
	if len(files) != 1 || !strings.HasSuffix(files[0], "-cancel.json") {
		t.Fatalf("request files = %v, want one *-cancel.json", files)
	}
	b, _ := os.ReadFile(filepath.Join(data, "requests", files[0]))
	var req map[string]any
	if err := json.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	if req["action"] != "cancel" || req["id"] != float64(7) {
		t.Errorf("payload = %v", req)
	}
}

// TestBenchQueueJSON: the refresh feed answers the same snapshot the page
// rendered, with runs never null (the JS walks it) and alive tracking mtime.
func TestBenchQueueJSON(t *testing.T) {
	data := benchData(t)
	s := newTestServer(t)

	get := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/benchruns/queue", nil)
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, req)
		return rec
	}
	rec := get()
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"alive":false`) || !strings.Contains(rec.Body.String(), `"runs":[]`) {
		t.Errorf("empty feed = %s", rec.Body.String())
	}

	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":2,"runs":[
		{"id":7,"recipe":"nano-compact","status":"queued","queued_at":1766400000}]}`)
	rec = get()
	if !strings.Contains(rec.Body.String(), `"alive":true`) || !strings.Contains(rec.Body.String(), `"recipe":"nano-compact"`) {
		t.Errorf("feed = %s", rec.Body.String())
	}
}

// TestBenchmarksPageRunBox: /benchmarks renders the run-a-benchmark box from
// recipes.json, the queue table from queue.json with Cancel only on queued
// rows, the "runner service not responding" line when the snapshot is stale,
// and the empty state when the runner has published nothing at all.
func TestBenchmarksPageRunBox(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), benchRecipesJSON)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"updated":1,"runs":[
		{"id":7,"recipe":"nano-compact","status":"queued","queued_at":1766400000},
		{"id":6,"recipe":"nano-ultra","status":"done","queued_at":1766390000,"error":"preflight failed"}]}`)

	s := newTestServer(t)
	body := moeGet(t, s, "/benchmarks")
	for _, want := range []string{
		"Run a benchmark",
		`value="nano-compact"`, "Nano 4B compact battery", "up to 45 min",
		"Every run uses 128K and 256K context.",
		"This stops the brain on the 4090 until the queued runs finish.",
		"benchmark(s)?", // the browser confirm before a submit
		`<tbody id="bench-queue-body">`,
		"#7", `data-cancel="7"`,
		"preflight failed",
		"refreshQueue", "15000", // the 15 s queue refresh
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	// The runner is up: the red line is in the DOM but hidden, and a done
	// row gets no Cancel button.
	if !strings.Contains(body, `id="bench-down" style="display:none"`) {
		t.Error("the down line should be hidden while the runner is alive")
	}
	if strings.Contains(body, `data-cancel="6"`) {
		t.Error("a done row must not offer Cancel")
	}

	// Stale snapshot: the red line shows, and so does the Cancel button on
	// the row the snapshot still calls queued.
	stale := time.Now().Add(-2 * benchQueueStaleAfter)
	if err := os.Chtimes(filepath.Join(data, "queue.json"), stale, stale); err != nil {
		t.Fatal(err)
	}
	body = moeGet(t, s, "/benchmarks")
	if !strings.Contains(body, `id="bench-down">runner service not responding`) {
		t.Error("the down line must show when queue.json is stale")
	}

	// Nothing published: no checkboxes, an empty queue, still a full page.
	t.Setenv("BENCHRUN_RESULTS_DIR", filepath.Join(data, "nowhere", "runs"))
	body = moeGet(t, s, "/benchmarks")
	for _, want := range []string{
		"No recipes published yet", "Nothing in the queue.",
		"id=\"bench-down\">runner service not responding", "Ollama A/B",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty-state body missing %q", want)
		}
	}
}