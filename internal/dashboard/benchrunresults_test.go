package dashboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if want := "pp131072 276.5 tok/s · tg32 17.84 tok/s"; done.Metrics != want {
		t.Errorf("metrics = %q, want %q", done.Metrics, want)
	}
	failed := rows[1]
	if failed.Status != "failed" || failed.Error != "exit 3 (see run.log)" {
		t.Errorf("failed row = %+v", failed)
	}
	if failed.Metrics != "—" {
		t.Errorf("empty metrics = %q, want —", failed.Metrics)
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

// TestBenchmarksPageBenchrunSection: /benchmarks carries a "jarvis-benchrun
// runs" section rendered from the runs scan — rows with data-at times
// (viewer's timezone), status chips, and the empty state when the scan
// finds nothing (the static report still renders).
func TestBenchmarksPageBenchrunSection(t *testing.T) {
	root := t.TempDir()
	writeBenchrunResult(t, root, "00007-nano-compact", benchrunDoneResult)
	t.Setenv("BENCHRUN_RESULTS_DIR", root)

	s := newTestServer(t)
	body := moeGet(t, s, "/benchmarks")

	for _, want := range []string{
		"jarvis-benchrun runs",
		"nano-compact",
		`data-at="2026-12-21T12:00:00Z"`,
		"pp131072 276.5 tok/s",
		`<span class="chip good">done</span>`,
		`time[data-at]`, // the viewer-timezone conversion script
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}

	// Empty scan: the empty state, still with the static report below.
	t.Setenv("BENCHRUN_RESULTS_DIR", filepath.Join(root, "missing"))
	body = moeGet(t, s, "/benchmarks")
	if !strings.Contains(body, "No jarvis-benchrun runs yet") {
		t.Error("empty state missing")
	}
	if !strings.Contains(body, "Ollama A/B") {
		t.Error("static report missing from the empty-scan page")
	}
}
