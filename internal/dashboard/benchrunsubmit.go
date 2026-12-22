package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The dashboard half of the 4090 benchmark runner (scripts/jarvis-benchrun,
// specs/jarvis-benchrun.md): Nathan picks recipes on /benchmarks, presses
// Run, watches the queue and cancels a queued run — no model in the loop.
// The container cannot run jarvis-benchrun (no SQLite, no swap rights), so
// everything crosses the boundary as files under the runner's $DATA, the
// parent of benchrunResultsDir():
//
//	DATA/recipes.json     the runner publishes — what may be submitted
//	DATA/queue.json       the runner publishes — its run rows; a stale mtime
//	                      means the service is down (benchQueueStaleAfter)
//	DATA/requests/*.json  we write; the runner ingests on its next poll tick
//
// The runner reads requests/ with sorted(glob("*.json")), so the file name
// has to sort by time (<unixnano>-<action>.json) and must not end in .json
// while it is still being written — the temp file is named .pending-*.
// A payload over the runner's 4 KiB cap or with an unknown recipe is moved
// to requests/rejected/ with a .reason file, which is why every name is
// checked against the runner's own snapshot before anything is written.

const (
	// benchQueueStaleAfter is how old DATA/queue.json may be before the page
	// says the runner is not responding and submit refuses with 409. The
	// runner rewrites it on every poll tick (BENCHRUN_POLL_S, 30 s) and
	// after every status change, so 90 s is three misses.
	benchQueueStaleAfter = 90 * time.Second
	// benchMaxRecipes matches the runner's own ingest cap: a batch bigger
	// than this is rejected there into requests/rejected/ instead.
	benchMaxRecipes = 8
)

// recipeInfo is one entry of DATA/recipes.json — the runner's snapshot of
// bench/recipes/*.json (name, description, timeout_minutes).
type recipeInfo struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	TimeoutMinutes int    `json:"timeout_minutes"`
}

// queueRow is one run row of DATA/queue.json, the subset the page shows.
type queueRow struct {
	ID       int     `json:"id"`
	Recipe   string  `json:"recipe"`
	Status   string  `json:"status"`
	QueuedAt float64 `json:"queued_at"`
	Error    string  `json:"error"`
}

// queueInfo is DATA/queue.json plus the liveness verdict: Alive says whether
// the runner has touched the file recently enough to be believed.
type queueInfo struct {
	Alive   bool
	Updated float64
	Runs    []queueRow
}

// QueuedAtText renders the row's queued_at for the template's
// <time data-at> — the page's script converts it to the viewer's timezone
// (standing rule: never raw UTC in a UI). Empty when the runner recorded no
// queued_at, so the cell shows an em dash instead of year 1.
func (q queueRow) QueuedAtText() string {
	if q.QueuedAt <= 0 {
		return ""
	}
	return time.Unix(int64(q.QueuedAt), 0).UTC().Format(time.RFC3339)
}

// benchDataDir is the runner's $DATA: the parent of the runs root the
// results section already scans, so BENCHRUN_RESULTS_DIR keeps covering the
// whole exchange in tests and in a non-default install.
func benchDataDir() string {
	return filepath.Dir(benchrunResultsDir())
}

// loadBenchRecipes parses DATA/recipes.json. A missing or unparseable file
// yields nil — the page then shows no checkboxes rather than an empty
// recipe that could not be submitted anyway.
func loadBenchRecipes(dataDir string) []recipeInfo {
	b, err := os.ReadFile(filepath.Join(dataDir, "recipes.json"))
	if err != nil {
		return nil
	}
	var out []recipeInfo
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	// A nameless entry would render a blank checkbox that can never match
	// a recipe on submit; drop it instead of showing it.
	kept := out[:0]
	for _, r := range out {
		if strings.TrimSpace(r.Name) != "" {
			kept = append(kept, r)
		}
	}
	return kept
}

// loadBenchQueue parses DATA/queue.json and reports whether the runner is
// still writing it. Alive is the file's mtime alone — the snapshot's own
// "updated" field says when the runner built it, not when it last proved it
// was up, and a dead service leaves the old file in place. A missing file
// is Alive=false with no rows.
func loadBenchQueue(dataDir string) queueInfo {
	path := filepath.Join(dataDir, "queue.json")
	fi, err := os.Stat(path)
	if err != nil {
		return queueInfo{}
	}
	q := queueInfo{Alive: time.Since(fi.ModTime()) < benchQueueStaleAfter}
	b, err := os.ReadFile(path)
	if err != nil {
		return q
	}
	var snap struct {
		Updated float64    `json:"updated"`
		Runs    []queueRow `json:"runs"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return q
	}
	q.Updated = snap.Updated
	q.Runs = snap.Runs
	return q
}

// writeBenchRequest writes one request file atomically — temp file in the
// same directory, then rename, so the runner's glob never sees a half
// request — and returns its path.
func writeBenchRequest(dataDir, action string, payload any) (string, error) {
	dir := filepath.Join(dataDir, "requests")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	name := fmt.Sprintf("%d-%s.json", time.Now().UnixNano(), action)
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// benchRecipeNames reads the picked recipes from a form post
// (recipes=a&recipes=b) or a JSON body ({"recipes":[...]}), trimmed and
// empties dropped. The cap is the runner's, not ours: over it the runner
// would reject the file into requests/rejected/.
func benchRecipeNames(r *http.Request) ([]string, error) {
	var names []string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body struct {
			Recipes []string `json:"recipes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, fmt.Errorf("bad JSON body: %w", err)
		}
		names = body.Recipes
	} else {
		if err := r.ParseForm(); err != nil {
			return nil, fmt.Errorf("bad form body: %w", err)
		}
		names = r.PostForm["recipes"]
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("pick at least one recipe")
	}
	if len(out) > benchMaxRecipes {
		return nil, fmt.Errorf("at most %d recipes at a time (got %d)", benchMaxRecipes, len(out))
	}
	return out, nil
}

// benchRequestID reads the run id from a form post (id=N) or a JSON body
// ({"id":N}). The runner only accepts an int, so a non-numeric id never
// reaches it.
func benchRequestID(r *http.Request) (int, error) {
	raw := ""
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body struct {
			ID json.Number `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return 0, fmt.Errorf("bad JSON body: %w", err)
		}
		raw = body.ID.String()
	} else {
		if err := r.ParseForm(); err != nil {
			return 0, fmt.Errorf("bad form body: %w", err)
		}
		raw = r.PostFormValue("id")
	}
	id, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("a positive run id is required")
	}
	return id, nil
}

// handleBenchrunSubmit is POST /api/benchruns/submit — the Run button. It
// writes one request file and nothing else: an unknown recipe is a 400 with
// no file behind it (all-or-nothing, as the runner's own ingest is), and a
// runner that has stopped publishing queue.json is a 409, because the file
// would sit in requests/ unseen until it comes back.
func (s *Server) handleBenchrunSubmit(w http.ResponseWriter, r *http.Request) {
	dataDir := benchDataDir()
	names, err := benchRecipeNames(r)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": err.Error()}, http.StatusBadRequest)
		return
	}
	known := make(map[string]bool, len(names))
	for _, rec := range loadBenchRecipes(dataDir) {
		known[rec.Name] = true
	}
	for _, n := range names {
		if !known[n] {
			respondJSONStatus(w, map[string]any{"error": "unknown recipe: " + n}, http.StatusBadRequest)
			return
		}
	}
	if q := loadBenchQueue(dataDir); !q.Alive {
		respondJSONStatus(w, map[string]any{
			"error": "the benchmark runner service is not responding — queue.json is stale, " +
				"so the request would sit unseen (systemctl status jarvis-benchrun)",
		}, http.StatusConflict)
		return
	}
	payload := map[string]any{"action": "submit", "recipes": names, "priority": 0}
	if _, err := writeBenchRequest(dataDir, "submit", payload); err != nil {
		respondJSONStatus(w, map[string]any{"error": "could not write the request file: " + err.Error()},
			http.StatusInternalServerError)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true, "recipes": names}, http.StatusOK)
}

// handleBenchrunCancel is POST /api/benchruns/cancel — the Cancel button on
// a queued row. Only a row the snapshot calls 'queued' is cancellable: the
// runner's own UPDATE is scoped to status='queued', so a request for a
// running or finished run would be accepted and silently do nothing.
func (s *Server) handleBenchrunCancel(w http.ResponseWriter, r *http.Request) {
	dataDir := benchDataDir()
	id, err := benchRequestID(r)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": err.Error()}, http.StatusBadRequest)
		return
	}
	q := loadBenchQueue(dataDir)
	found := false
	for _, row := range q.Runs {
		if row.ID != id {
			continue
		}
		found = true
		if row.Status != "queued" {
			respondJSONStatus(w, map[string]any{
				"error": fmt.Sprintf("run #%d is %s, not queued — nothing to cancel", id, row.Status),
			}, http.StatusBadRequest)
			return
		}
		break
	}
	if !found {
		respondJSONStatus(w, map[string]any{
			"error": fmt.Sprintf("no run #%d in the queue snapshot", id),
		}, http.StatusBadRequest)
		return
	}
	payload := map[string]any{"action": "cancel", "id": id}
	if _, err := writeBenchRequest(dataDir, "cancel", payload); err != nil {
		respondJSONStatus(w, map[string]any{"error": "could not write the request file: " + err.Error()},
			http.StatusInternalServerError)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true, "cancelled": id}, http.StatusOK)
}

// handleBenchQueueJSON is GET /api/benchruns/queue, the queue table's 15 s
// refresh feed. It answers the same snapshot the server-side render read, so
// the table and the submit button's own 409 can never disagree about
// whether the runner is up.
func (s *Server) handleBenchQueueJSON(w http.ResponseWriter, r *http.Request) {
	q := loadBenchQueue(benchDataDir())
	runs := q.Runs
	if runs == nil {
		runs = []queueRow{} // never null: the page's JS walks it
	}
	respondJSONStatus(w, map[string]any{
		"alive":   q.Alive,
		"updated": q.Updated,
		"runs":    runs,
	}, http.StatusOK)
}