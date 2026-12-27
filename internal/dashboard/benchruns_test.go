package dashboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeBenchIndex writes one artifact directory with an index.json.
func writeBenchIndex(t *testing.T, root, dir, body string) {
	t.Helper()
	d := filepath.Join(root, dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "index.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const llamaBenchIndex = `{
  "capability": "bench.run",
  "correlation": "bench-gate-1794356619",
  "worker": "bench.run@cpu/bench-worker",
  "created": "2026-11-11T00:23:43.998555375Z",
  "bench": "llama-bench",
  "model": "llama3.2:1b",
  "model_name": "llama 1B Q8_0",
  "model_size": "1.22 GiB",
  "device": "igpu",
  "prompt_tokens": 128,
  "gen_tokens": 32,
  "runs": 1,
  "scores": {"pp128": {"spread": 0, "tps": 276.47}, "tg32": {"spread": 0, "tps": 17.84}}
}`

const liveBenchIndex = `{
  "capability": "bench.run",
  "correlation": "live-2",
  "worker": "bench.run@gpu/bench-worker",
  "created": "2026-12-13T05:00:00Z",
  "bench": "live",
  "base_url": "http://jarvis-engine:8080",
  "runs": 2,
  "fill_tokens": 512,
  "scores": {
    "runs": [
      {"prompt_n": 128, "prompt_tps": 900.0, "gen_n": 64, "gen_tps": 12.5, "wall_s": 6.0},
      {"prompt_n": 128, "prompt_tps": 950.0, "gen_n": 64, "gen_tps": 13.5, "wall_s": 5.8}
    ],
    "tasks": [{"pass": true}, {"pass": false}],
    "tool_call": true
  }
}`

// nestedLlamaBenchIndex is a llama-bench index like the bench-worker writes
// for a request without an explicit OutDir: <root>/cap-bench.run/<corr>/.
const nestedLlamaBenchIndex = `{
  "capability": "bench.run",
  "correlation": "nested1",
  "worker": "bench.run@cpu/bench-worker",
  "created": "2026-12-01T00:00:00Z",
  "bench": "llama-bench",
  "model": "llama3.2:1b",
  "model_name": "llama 1B Q8_0",
  "device": "cpu",
  "prompt_tokens": 512,
  "gen_tokens": 512,
  "runs": 2,
  "scores": {"pp512": {"spread": 1.2, "tps": 100.5}, "tg512": {"spread": 0.4, "tps": 20.1}}
}`

func TestLoadBenchRuns(t *testing.T) {
	root := t.TempDir()
	writeBenchIndex(t, root, "bench-gate-1794356619", llamaBenchIndex)
	writeBenchIndex(t, root, "cap-live", liveBenchIndex)
	// The worker's default OutDir grouping: cap-bench.run/<corr>/index.json.
	writeBenchIndex(t, root, "cap-bench.run/nested1", nestedLlamaBenchIndex)
	// Not bench.run, broken JSON, a stray file, and a dir without an
	// index: all skipped.
	writeBenchIndex(t, root, "cap-img", `{"capability": "image.describe", "correlation": "img1"}`)
	writeBenchIndex(t, root, "cap-broken", `{not json`)
	writeBenchIndex(t, root, "cap-noindex", `{}`)
	if err := os.WriteFile(filepath.Join(root, "stray.json"), []byte(llamaBenchIndex), 0o644); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(root, "empty-dir"), 0o755)

	rows := loadBenchRuns(root, 12)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3 ( %+v)", len(rows), rows)
	}
	// Newest first: the live run (2026-12-13), the nested default-OutDir run
	// (2026-12-01), then the top-level gate bench (2026-11-11).
	if rows[0].Corr != "live-2" || rows[1].Corr != "nested1" ||
		rows[2].Corr != "bench-gate-1794356619" {
		t.Errorf("order = %s, %s, %s; want live-2, nested1, bench-gate",
			rows[0].Corr, rows[1].Corr, rows[2].Corr)
	}
	nested := rows[1]
	if nested.Device != "cpu" || nested.Workload != "pp512 tg512 ×2" {
		t.Errorf("nested device/workload = %q / %q", nested.Device, nested.Workload)
	}
	got := rows[2]
	if got.Target != "llama 1B Q8_0 · 1.22 GiB" {
		t.Errorf("target = %q", got.Target)
	}
	if got.Device != "igpu" || got.Workload != "pp128 tg32 ×1" {
		t.Errorf("device/workload = %q / %q", got.Device, got.Workload)
	}
	if want := "pp128 276.5 tok/s · tg32 17.8 tok/s"; got.Scores != want {
		t.Errorf("scores = %q, want %q", got.Scores, want)
	}
	live := rows[0]
	if live.Target != "http://jarvis-engine:8080" || live.Workload != "2 run(s)" {
		t.Errorf("live target/workload = %q / %q", live.Target, live.Workload)
	}
	if want := "avg gen 13.0 tok/s · tasks 1/2"; live.Scores != want {
		t.Errorf("live scores = %q, want %q", live.Scores, want)
	}

	// The limit caps the list, newest kept.
	if rows := loadBenchRuns(root, 1); len(rows) != 1 || rows[0].Corr != "live-2" {
		t.Errorf("limit 1 = %+v", rows)
	}
	// A missing root is empty, not an error.
	if rows := loadBenchRuns(filepath.Join(root, "nope"), 12); rows != nil {
		t.Errorf("missing root = %+v, want nil", rows)
	}
}

// TestBenchmarksPageLiveSection: the page carries a live section rendered
// from the artifact scan — rows with data-at times (viewer's timezone), and
// the empty state when the scan finds nothing.
func TestBenchmarksPageLiveSection(t *testing.T) {
	root := t.TempDir()
	writeBenchIndex(t, root, "bench-gate-1794356619", llamaBenchIndex)
	t.Setenv("BENCH_ARTIFACTS_DIR", root)

	s := newTestServer(t)
	body := moeGet(t, s, "/benchmarks")

	for _, want := range []string{
		"Recent bench.run results",
		"bench-gate-1794356619",
		`data-at="2026-11-11T00:23:43Z"`,
		"pp128 276.5 tok/s",
		"llama 1B Q8_0",
		`time[data-at]`, // the viewer-timezone conversion script
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}

	// Empty scan: the empty state, still with the static report below.
	t.Setenv("BENCH_ARTIFACTS_DIR", filepath.Join(root, "missing"))
	body = moeGet(t, s, "/benchmarks")
	if !strings.Contains(body, "No bench.run results yet") {
		t.Error("empty state missing")
	}
	if !strings.Contains(body, "Ollama A/B") {
		t.Error("static report missing from the empty-scan page")
	}
}

