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

// The "jarvis-benchrun runs" section of /benchmarks: the 4090 benchmark
// runner's own results (scripts/jarvis-benchrun, specs/jarvis-benchrun.md).
// On finish — done or failed — the runner writes
// $DATA/runs/<id>-<recipe>/result.json next to the run's logs; the dashboard
// container mounts ~/.local/share/jarvis, so the page lists real runner runs
// without any new service. Bounded scan on purpose, like loadBenchRuns:
// top-level directories only, one small JSON each, newest `limit` kept.

// benchrunMetric is one name/value/unit triple of a result.
type benchrunMetric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// benchrunResult is the result.json the runner writes; this is the subset
// the page renders.
type benchrunResult struct {
	ID         int              `json:"id"`
	Recipe     string           `json:"recipe"`
	Status     string           `json:"status"`
	FinishedAt string           `json:"finished_at"`
	Error      string           `json:"error"`
	Metrics    []benchrunMetric `json:"metrics"`
}

// benchrunRow is one rendered line of the section.
type benchrunRow struct {
	Finished time.Time
	ID       int
	Recipe   string
	Status   string
	Metrics  string
	Error    string
}

// benchrunResultsDir is the runner's runs root ($DATA/runs in the script;
// BENCHRUN_RESULTS_DIR overrides it). HOME is /home/agent in the compose
// service, which mounts ~/.local/share/jarvis read-write.
func benchrunResultsDir() string {
	if d := os.Getenv("BENCHRUN_RESULTS_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "share", "jarvis", "benchmarks", "runs")
}

// loadBenchrunResults scans the runs root's top-level directories for
// result.json files and returns the newest `limit`, newest first.
// Directories without a result.json (queued or running runs, stray dirs)
// and unparseable JSON are skipped; a missing or unreadable root yields no
// rows (the section then shows its empty state) — the static report on the
// page must still render.
func loadBenchrunResults(root string, limit int) []benchrunRow {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var rows []benchrunRow
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, e.Name(), "result.json"))
		if err != nil {
			continue
		}
		var r benchrunResult
		if json.Unmarshal(b, &r) != nil {
			continue
		}
		fin, err := time.Parse(time.RFC3339, r.FinishedAt)
		if err != nil {
			continue
		}
		rows = append(rows, benchrunRow{
			Finished: fin,
			ID:       r.ID,
			Recipe:   r.Recipe,
			Status:   r.Status,
			Metrics:  benchrunMetrics(r.Metrics),
			Error:    r.Error,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Finished.After(rows[j].Finished) })
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// benchrunMetrics renders the metric list as one display string
// ("pp131072 276.5 tok/s · tg32 17.8 tok/s"); an empty list is "—".
func benchrunMetrics(ms []benchrunMetric) string {
	if len(ms) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(ms))
	for _, m := range ms {
		if m.Unit != "" {
			parts = append(parts, fmt.Sprintf("%s %g %s", m.Name, m.Value, m.Unit))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %g", m.Name, m.Value))
	}
	return strings.Join(parts, " · ")
}
