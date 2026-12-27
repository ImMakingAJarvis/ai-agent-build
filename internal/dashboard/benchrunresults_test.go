package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// writeBenchrunResult writes one run directory with a result.json, the
// shape scripts/jarvis-benchrun's write_result produces.
func writeBenchrunResult(t *testing.T, root, dir, body string) {
	t.Helper()
	d := filepath.Join(root, dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "result.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const benchrunDoneResult = `{
  "id": 7,
  "recipe": "nano-compact",
  "status": "done",
  "finished_at": "2026-12-21T12:00:00+00:00",
  "error": "",
  "metrics": [
    {"name": "pp131072", "value": 276.5, "unit": "tok/s"},
    {"name": "tg32", "value": 17.84, "unit": "tok/s"}
  ]
}`

const benchrunFailedResult = `{
  "id": 8,
  "recipe": "cascade3",
  "status": "failed",
  "finished_at": "2026-12-20T06:30:00+00:00",
  "error": "exit 3 (see run.log)",
  "metrics": []
}`

func TestLoadBenchrunResults(t *testing.T) {
	root := t.TempDir()
	writeBenchrunResult(t, root, "00007-nano-compact", benchrunDoneResult)
	writeBenchrunResult(t, root, "00008-cascade3", benchrunFailedResult)
	// Skipped: broken JSON, a dir without result.json (queued/running), a
	// result with an unparseable finished_at, and a stray file.
	writeBenchrunResult(t, root, "00009-broken", `{not json`)
	writeBenchrunResult(t, root, "00010-notime", `{"id":10,"recipe":"x","status":"done","finished_at":"yesterday","metrics":[]}`)
	os.MkdirAll(filepath.Join(root, "00011-running"), 0o755)
	if err := os.WriteFile(filepath.Join(root, "stray.json"), []byte(benchrunDoneResult), 0o644); err != nil {
		t.Fatal(err)
	}

	rows := loadBenchrunResults(root, 20)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (%+v)", len(rows), rows)
	}
	// Newest first: #7 (2026-12-21) before #8 (2026-12-20).
	if rows[0].ID != 7 || rows[1].ID != 8 {
		t.Errorf("order = #%d, #%d; want #7 first", rows[0].ID, rows[1].ID)
	}
	done := rows[0]
	if done.Recipe != "nano-compact" || done.Status != "done" || done.Error != "" {
		t.Errorf("done row = %+v", done)
	}
	if len(done.Metrics) != 2 || done.Metrics[0] != (benchrunMetric{"pp131072", 276.5, "tok/s"}) {
		t.Errorf("metrics = %+v", done.Metrics)
	}
	if done.Dir != "00007-nano-compact" {
		t.Errorf("dir = %q", done.Dir)
	}
	failed := rows[1]
	if failed.Status != "failed" || failed.Error != "exit 3 (see run.log)" {
		t.Errorf("failed row = %+v", failed)
	}
	if failed.Metrics == nil || len(failed.Metrics) != 0 {
		t.Errorf("empty metrics = %#v, want an empty list (the page's JS walks it)", failed.Metrics)
	}

	// The limit caps the list, newest kept.
	if rows := loadBenchrunResults(root, 1); len(rows) != 1 || rows[0].ID != 7 {
		t.Errorf("limit 1 = %+v", rows)
	}
	// A missing root is empty, not an error.
	if rows := loadBenchrunResults(filepath.Join(root, "nope"), 20); rows != nil {
		t.Errorf("missing root = %+v, want nil", rows)
	}
}

// TestBenchResultsJSON: the results feed through the real route table, never
// null.
func TestBenchResultsJSON(t *testing.T) {
	root := t.TempDir()
	t.Setenv("BENCHRUN_RESULTS_DIR", root)
	s := newTestServer(t)
	get := func() string {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/benchruns/results", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		return rec.Body.String()
	}
	if body := get(); !strings.Contains(body, `"results":[]`) {
		t.Errorf("empty feed = %s", body)
	}
	writeBenchrunResult(t, root, "00007-nano-compact", benchrunDoneResult)
	writeBenchrunResult(t, root, "00008-cascade3", benchrunFailedResult)
	body := get()
	for _, want := range []string{`"dir":"00007-nano-compact"`, `"name":"tg32"`, `"error":"exit 3 (see run.log)"`, `"metrics":[]`} {
		if !strings.Contains(body, want) {
			t.Errorf("feed missing %s: %s", want, body)
		}
	}
}

// TestBenchRunLog: the tails of a run's two logs, scrubbed, owner-only, and
// nothing outside the runs root.
func TestBenchRunLog(t *testing.T) {
	data := benchData(t)
	run := filepath.Join(data, "runs", "00008-cascade3")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"runs":[]}`)
	benchWriteJSON(t, filepath.Join(run, "preflight.log"), "weights found\n")
	benchWriteJSON(t, filepath.Join(run, "run.log"),
		"first line\n"+strings.Repeat("x", benchLogTail)+"\nERROR: no load at 256K\n")
	s := newTestServer(t)
	get := func(path string, viewer *users.User) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if viewer != nil {
			req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
		}
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, req)
		return rec
	}

	rec := get("/api/benchruns/logs/00008-cascade3", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("code=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{"weights found", "ERROR: no load at 256K", "last 128 KiB shown"} {
		if !strings.Contains(body, want) {
			t.Errorf("log missing %q", want)
		}
	}
	if strings.Contains(body, "first line") {
		t.Error("run.log is not cut to its tail")
	}
	if rec := get("/api/benchruns/logs/00099-none", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown run: code=%d, want 404", rec.Code)
	}
	for _, bad := range []string{"..", "%2e%2e%2f%2e%2e", "00008-cascade3%2f..%2f..", "requests", "00008-..%2fqueue.json"} {
		if rec := get("/api/benchruns/logs/"+bad, nil); rec.Code == http.StatusOK {
			t.Errorf("%s: served %q", bad, rec.Body.String())
		}
	}
	member := &users.User{ID: "partner", Role: users.RoleMember}
	if rec := get("/api/benchruns/logs/00008-cascade3", member); rec.Code != http.StatusForbidden {
		t.Errorf("member code=%d, want 403", rec.Code)
	}
}
