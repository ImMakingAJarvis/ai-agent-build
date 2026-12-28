package dashboard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The "Recent bench.run results" section of /benchmarks: the live half of
// the page. jarvis-bench-worker (cap.bench.run, specs/bench-worker.md)
// writes one artifact directory per request under its OutDir (default
// ~/.local/share/jarvis/artifacts, BW_OUT_DIR) holding report.md +
// index.json; the dashboard container mounts that share dir, so the page
// can list real worker runs without any new service. This scan is bounded
// on purpose: the root's top-level directories plus one level inside
// cap-bench.run/ (the worker's default grouping dir), one small JSON each,
// newest `limit` kept.

// benchIndex is the bench-worker index.json subset this page renders. Both
// bench modes write "scores" but with different shapes: llama-bench writes
// a map of test ("pp128", "tg32", …) -> {tps, spread}; live writes
// {runs, tasks, tool_call, long_context}. Hence RawMessage.
type benchIndex struct {
	Capability  string          `json:"capability"`
	Correlation string          `json:"correlation"`
	Worker      string          `json:"worker"`
	Created     time.Time       `json:"created"`
	Bench       string          `json:"bench"`
	Model       string          `json:"model"`
	ModelName   string          `json:"model_name"`
	ModelSize   string          `json:"model_size"`
	Device      string          `json:"device"`
	BaseURL     string          `json:"base_url"`
	PromptN     int             `json:"prompt_tokens"`
	GenN        int             `json:"gen_tokens"`
	Runs        int             `json:"runs"`
	Scores      json.RawMessage `json:"scores"`
}

// benchRunRow is one rendered line of the live section.
type benchRunRow struct {
	Created  time.Time
	Corr     string
	Bench    string
	Target   string // model (llama-bench) or base_url (live)
	Device   string
	Workload string
	Scores   string
	Worker   string
}

// benchArtifactsDir is the root bench-worker wrote artifacts under. The
// default matches BW_OUT_DIR (HOME is /home/agent in the compose service,
// which mounts ~/.local/share/jarvis); BENCH_ARTIFACTS_DIR overrides it.
func benchArtifactsDir() string {
	if d := os.Getenv("BENCH_ARTIFACTS_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "share", "jarvis", "artifacts")
}

// benchWorkerGroupDir is the subdirectory of the artifact root the
// bench-worker files requests without an explicit OutDir into: the
// capworker default is <OutDirBase>/cap-<capability>/<corr>/
// (internal/capworker). Requests that name an OutDir land wherever the
// submitter put them — often a top-level directory of their own — so the
// scan covers both placements.
const benchWorkerGroupDir = "cap-bench.run"

// loadBenchRuns scans the artifact root for bench.run index.json files
// and returns the newest `limit`, newest first. It reads the top-level
// directories and, one level deeper inside cap-bench.run/ (the worker's
// default grouping directory) — still bounded: two fixed levels, no tree
// walk. Directories without an index, other capabilities, and unparseable
// JSON are skipped; a missing or unreadable root yields no rows (the
// section then shows its empty state) — the static report below must
// still render.
func loadBenchRuns(root string, limit int) []benchRunRow {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var rows []benchRunRow
	collect := func(dir string) {
		b, err := os.ReadFile(filepath.Join(dir, "index.json"))
		if err != nil {
			return
		}
		var idx benchIndex
		if json.Unmarshal(b, &idx) != nil || idx.Capability != "bench.run" {
			return
		}
		rows = append(rows, benchRunRow{
			Created:  idx.Created,
			Corr:     idx.Correlation,
			Bench:    idx.Bench,
			Target:   benchTarget(&idx),
			Device:   idx.Device,
			Workload: benchWorkload(&idx),
			Scores:   benchScores(&idx),
			Worker:   idx.Worker,
		})
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		d := filepath.Join(root, e.Name())
		collect(d)
		if e.Name() != benchWorkerGroupDir {
			continue
		}
		subs, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, s := range subs {
			if s.IsDir() {
				collect(filepath.Join(d, s.Name()))
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Created.After(rows[j].Created) })
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// benchTarget names what was benched: the resolved model for llama-bench,
// the target URL for the live bench.
func benchTarget(idx *benchIndex) string {
	if idx.Bench == "live" {
		if idx.BaseURL != "" {
			return idx.BaseURL
		}
		return "—"
	}
	name := idx.ModelName
	if name == "" {
		name = idx.Model
	}
	if name == "" {
		return "—"
	}
	if idx.ModelSize != "" {
		return name + " · " + idx.ModelSize
	}
	return name
}

// benchWorkload describes the run shape ("pp128 tg32 ×3" or "2 run(s)").
func benchWorkload(idx *benchIndex) string {
	if idx.Bench == "live" {
		return fmt.Sprintf("%d run(s)", idx.Runs)
	}
	if idx.PromptN == 0 && idx.GenN == 0 {
		return "—"
	}
	return fmt.Sprintf("pp%d tg%d ×%d", idx.PromptN, idx.GenN, idx.Runs)
}

// benchScores renders the score payload as one display string. llama-bench:
// every test in key order ("pp128 276.5 tok/s · tg32 17.8 tok/s"). live:
// the average gen tok/s over its runs, the task pass count and the
// long-context decode rate when present.
func benchScores(idx *benchIndex) string {
	if len(idx.Scores) == 0 {
		return "—"
	}
	if idx.Bench == "live" {
		var ls struct {
			Runs []struct {
				GenTS float64 `json:"gen_tps"`
			} `json:"runs"`
			Tasks []struct {
				Pass bool `json:"pass"`
			} `json:"tasks"`
			LongCtx *struct {
				DecodeTS float64 `json:"decode_tps"`
			} `json:"long_context"`
		}
		if json.Unmarshal(idx.Scores, &ls) != nil {
			return "—"
		}
		var parts []string
		if len(ls.Runs) > 0 {
			sum := 0.0
			for _, r := range ls.Runs {
				sum += r.GenTS
			}
			parts = append(parts, fmt.Sprintf("avg gen %.1f tok/s", sum/float64(len(ls.Runs))))
		}
		if len(ls.Tasks) > 0 {
			pass := 0
			for _, t := range ls.Tasks {
				if t.Pass {
					pass++
				}
			}
			parts = append(parts, fmt.Sprintf("tasks %d/%d", pass, len(ls.Tasks)))
		}
		if ls.LongCtx != nil {
			parts = append(parts, fmt.Sprintf("long-ctx decode %.1f tok/s", ls.LongCtx.DecodeTS))
		}
		if len(parts) == 0 {
			return "—"
		}
		return strings.Join(parts, " · ")
	}
	var lb map[string]struct {
		TPS float64 `json:"tps"`
	}
	if json.Unmarshal(idx.Scores, &lb) != nil || len(lb) == 0 {
		return "—"
	}
	keys := make([]string, 0, len(lb))
	for k := range lb {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %.1f tok/s", k, lb[k].TPS))
	}
	return strings.Join(parts, " · ")
}