package dashboard

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The state the run-a-benchmark section of /benchmarks draws
// (templates/benchrun.html): the runner's two snapshots, the brain's swap
// window, and the request files the runner has not taken yet or has refused.
// The page gets it inlined on load and polls it from
// GET /api/benchruns/queue, so there is one renderer, in the page.

const (
	// benchRequestsShown caps the waiting and refused request lists.
	benchRequestsShown = 20
	// benchRejectedFor is how long a refused request stays on the page.
	benchRejectedFor = 24 * time.Hour
	// benchWindowTag is the runner's WINDOW_TAG: a swap window for exactly
	// this is a benchmark window; any other belongs to a game, call or photo
	// batch and the runner waits for it.
	benchWindowTag = "gpu-bench"
)

// The phases of the runner, as one word for the page to explain.
const (
	benchPhaseDown      = "down"      // queue.json is missing or stale
	benchPhaseRunning   = "running"   // a run is in flight, brain out
	benchPhaseStarting  = "starting"  // our window is open, next run about to start
	benchPhaseBlocked   = "blocked"   // queued behind somebody else's window
	benchPhaseWaiting   = "waiting"   // queued: preflight, or a brain round finishing
	benchPhaseRestoring = "restoring" // nothing left to run, brain coming back
	benchPhaseIdle      = "idle"
)

// benchWindow is the brain's swap window (jarvis-swap's swap-window.json).
type benchWindow struct {
	Open     bool     `json:"open"` // the brain is off the 4090
	Ours     bool     `json:"ours"` // ... for a benchmark
	For      []string `json:"for"`
	OpenedAt string   `json:"opened_at"`
}

// benchRequest is one file of DATA/requests/ (waiting) or
// DATA/requests/rejected/ (refused, with the runner's reason).
type benchRequest struct {
	Action  string   `json:"action"`
	Recipes []string `json:"recipes"`
	ID      int      `json:"id"`
	At      float64  `json:"at"`
	Reason  string   `json:"reason,omitempty"`
}

// benchState is the whole feed.
type benchState struct {
	Now      float64        `json:"now"` // server clock, so elapsed times ignore the browser's
	Phase    string         `json:"phase"`
	Alive    bool           `json:"alive"`
	Present  bool           `json:"present"`
	Readable bool           `json:"readable"`
	AgeS     float64        `json:"age_s"`
	Updated  float64        `json:"updated"`
	Window   benchWindow    `json:"window"`
	Runs     []queueRow     `json:"runs"`
	Recipes  []recipeInfo   `json:"recipes"` // null: recipes.json missing or broken
	Pending  []benchRequest `json:"pending"`
	Rejected []benchRequest `json:"rejected"`
	Max      int            `json:"max_recipes"`
}

func (s *Server) benchState() benchState {
	dataDir := benchDataDir()
	q := loadBenchQueue(dataDir)
	win := loadBenchWindow(s.windowPath)
	now := time.Now()
	st := benchState{
		Now:      float64(now.UnixMilli()) / 1000,
		Phase:    benchPhase(q, win),
		Alive:    q.Alive,
		Present:  q.Present,
		Readable: q.Readable,
		AgeS:     q.Age.Seconds(),
		Updated:  q.Updated,
		Window:   win,
		Runs:     q.Runs,
		Recipes:  loadBenchRecipes(dataDir),
		Pending:  loadBenchRequests(filepath.Join(dataDir, "requests"), time.Time{}),
		Rejected: loadBenchRequests(filepath.Join(dataDir, "requests", "rejected"), now.Add(-benchRejectedFor)),
		Max:      benchMaxRecipes,
	}
	if st.Runs == nil {
		st.Runs = []queueRow{} // never null: the page's JS walks it
	}
	return st
}

// loadBenchWindow reads who holds the 4090. No file means the brain does.
func loadBenchWindow(path string) benchWindow {
	open, _, forList := readSwapWindow(path)
	w := benchWindow{Open: open, For: forList}
	if w.For == nil {
		w.For = []string{}
	}
	w.Ours = open && len(forList) == 1 && forList[0] == benchWindowTag
	if b, err := os.ReadFile(path); err == nil {
		var st struct {
			OpenedAt string `json:"opened_at"`
		}
		if json.Unmarshal(b, &st) == nil {
			w.OpenedAt = st.OpenedAt
		}
	}
	return w
}

// benchPhase says what the runner is doing. A dead runner wins over whatever
// its last snapshot claimed.
func benchPhase(q queueInfo, win benchWindow) string {
	if !q.Alive {
		return benchPhaseDown
	}
	queued := false
	for _, r := range q.Runs {
		switch r.Status {
		case "running":
			return benchPhaseRunning
		case "queued":
			queued = true
		}
	}
	switch {
	case queued && win.Ours:
		return benchPhaseStarting
	case queued && win.Open:
		return benchPhaseBlocked
	case queued:
		return benchPhaseWaiting
	case win.Ours:
		return benchPhaseRestoring
	}
	return benchPhaseIdle
}

// loadBenchRequests lists the request files of dir written after since,
// newest first. The time is the name's <unixnano> stamp (writeBenchRequest),
// or the file's mtime for one written by hand.
func loadBenchRequests(dir string, since time.Time) []benchRequest {
	out := []benchRequest{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var at time.Time
		stamp, _, _ := strings.Cut(e.Name(), "-")
		if ns, err := strconv.ParseInt(stamp, 10, 64); err == nil && len(stamp) == 19 {
			at = time.Unix(0, ns)
		} else if fi, err := e.Info(); err == nil {
			at = fi.ModTime()
		} else {
			continue // taken by the runner between the listing and now
		}
		if at.Before(since) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var req benchRequest
		// A refused file may be refused for being unreadable: list it anyway.
		_ = json.Unmarshal(b, &req)
		if req.Recipes == nil {
			req.Recipes = []string{}
		}
		req.At = float64(at.UnixMilli()) / 1000
		reason, _ := os.ReadFile(path + ".reason")
		req.Reason = strings.TrimSpace(string(reason))
		out = append(out, req)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
	if len(out) > benchRequestsShown {
		out = out[:benchRequestsShown]
	}
	return out
}

// handleBenchQueueJSON is GET /api/benchruns/queue, the page's poll. It
// reads the same snapshot the submit gate does, so the Run button and the
// endpoint's own 409 agree about whether the runner is up.
func (s *Server) handleBenchQueueJSON(w http.ResponseWriter, r *http.Request) {
	respondJSONStatus(w, s.benchState(), http.StatusOK)
}
