package dashboard

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The finished runs on /benchmarks: the 4090 benchmark
// runner's own results (scripts/jarvis-benchrun, specs/jarvis-benchrun.md).
// On finish — done or failed — the runner writes
// $DATA/runs/<id>-<recipe>/result.json next to the run's logs; the dashboard
// container mounts ~/.local/share/jarvis, so the page lists real runner runs
// without any new service. Bounded scan on purpose, like loadBenchRuns:
// top-level directories only, one small JSON each, newest `limit` kept.

const (
	// benchResultsLimit is how many finished runs the page gets: enough
	// history to compare a recipe with its earlier runs.
	benchResultsLimit = 60
	// benchLogTail bounds each log file in handleBenchRunLog.
	benchLogTail = 128 << 10
)

// benchRunDirRE is the runner's run_dir_for(): f"{id:05d}-{recipe}".
var benchRunDirRE = regexp.MustCompile(`^[0-9]{5,}-[A-Za-z0-9][A-Za-z0-9._-]*$`)

// benchrunMetric is one name/value/unit triple of a result.
type benchrunMetric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// benchrunResult is the result.json the runner writes; this is the subset
// the page renders. Dir is the run's directory name under the runs root,
// filled in by the loader: it is where the logs are.
type benchrunResult struct {
	Dir        string           `json:"dir"`
	ID         int              `json:"id"`
	Recipe     string           `json:"recipe"`
	Status     string           `json:"status"`
	FinishedAt string           `json:"finished_at"`
	Error      string           `json:"error"`
	Metrics    []benchrunMetric `json:"metrics"`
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
func loadBenchrunResults(root string, limit int) []benchrunResult {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	type dated struct {
		benchrunResult
		finished time.Time
	}
	var rows []dated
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
		r.Dir = e.Name()
		if r.Metrics == nil {
			r.Metrics = []benchrunMetric{} // never null: the page's JS walks it
		}
		rows = append(rows, dated{r, fin})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].finished.After(rows[j].finished) })
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	var out []benchrunResult
	for _, r := range rows {
		out = append(out, r.benchrunResult)
	}
	return out
}

// handleBenchResultsJSON is GET /api/benchruns/results: the finished runs
// the page lists and compares. Apart from the queue feed because it scans
// the runs root, so the page asks only when a run has finished.
func (s *Server) handleBenchResultsJSON(w http.ResponseWriter, r *http.Request) {
	res := loadBenchrunResults(benchrunResultsDir(), benchResultsLimit)
	if res == nil {
		res = []benchrunResult{}
	}
	respondJSONStatus(w, map[string]any{"results": res}, http.StatusOK)
}

// handleBenchRunLog is GET /api/benchruns/logs/{dir}: the tails of one run's
// preflight.log and run.log as plain text. A failed run's error says only
// "exit 1 (see run.log)", so without this the reason needs a terminal. The
// directory name must have the runner's own <id>-<recipe> shape, which has no
// path separator in it, and the file names are fixed; secret values are
// scrubbed the way job logs are.
func (s *Server) handleBenchRunLog(w http.ResponseWriter, r *http.Request) {
	dir := r.PathValue("dir")
	if !benchRunDirRE.MatchString(dir) {
		http.Error(w, "bad run directory name", http.StatusBadRequest)
		return
	}
	var out strings.Builder
	for _, name := range []string{"preflight.log", "run.log"} {
		text, size, _, err := tailFile(filepath.Join(benchrunResultsDir(), dir, name), benchLogTail)
		if err != nil {
			continue
		}
		fmt.Fprintf(&out, "===== %s/%s (%d bytes", dir, name, size)
		if size > benchLogTail {
			fmt.Fprintf(&out, ", last %d KiB shown", benchLogTail>>10)
		}
		fmt.Fprintf(&out, ") =====\n%s\n", s.scrub().apply(text))
	}
	if out.Len() == 0 {
		http.Error(w, "no logs in "+dir, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	io.WriteString(w, out.String())
}
