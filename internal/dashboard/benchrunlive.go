package dashboard

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// The live view on /benchmarks: what the running benchmark is asking and what
// the model has answered so far. The bench client writes it to
// $RUN_DIR/live.json (bench/coding/livefeed.py). Only that file is read here;
// nothing on this path talks to the engine being measured.

// benchLiveMax bounds live.json; the writer clips prompt and reply well below.
const benchLiveMax = 4 << 20

// benchLive is live.json. State is step (working, no text to show), waiting
// (prompt sent), answering, done or failed.
type benchLive struct {
	Run         int     `json:"run"`
	Recipe      string  `json:"recipe"`
	Now         float64 `json:"now"`
	Label       string  `json:"label"`
	State       string  `json:"state"`
	Prompt      string  `json:"prompt"`
	PromptChars int     `json:"prompt_chars"`
	Thinking    string  `json:"thinking"`
	Reply       string  `json:"reply"`
	Error       string  `json:"error"`
	Started     float64 `json:"started"`
	First       float64 `json:"first"`
	Updated     float64 `json:"updated"`
}

// handleBenchLive is GET /api/benchruns/live, owner-only like the run logs.
// 204: nothing to show, or nothing newer than ?since=<updated>.
func (s *Server) handleBenchLive(w http.ResponseWriter, r *http.Request) {
	for _, run := range loadBenchQueue(benchDataDir()).Runs {
		if run.Status != "running" {
			continue
		}
		dir := fmt.Sprintf("%05d-%s", run.ID, run.Recipe)
		if !benchRunDirRE.MatchString(dir) {
			break
		}
		f, err := os.Open(filepath.Join(benchrunResultsDir(), dir, "live.json"))
		if err != nil {
			break
		}
		defer f.Close()
		var live benchLive
		if json.NewDecoder(io.LimitReader(f, benchLiveMax)).Decode(&live) != nil {
			break
		}
		if since, err := strconv.ParseFloat(r.URL.Query().Get("since"), 64); err == nil && live.Updated == since {
			break
		}
		scrub := s.scrub()
		live.Prompt, live.Error = scrub.apply(live.Prompt), scrub.apply(live.Error)
		live.Thinking, live.Reply = scrub.apply(live.Thinking), scrub.apply(live.Reply)
		live.Run, live.Recipe = run.ID, run.Recipe
		live.Now = float64(time.Now().UnixMilli()) / 1000
		w.Header().Set("Cache-Control", "no-store")
		respondJSONStatus(w, live, http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
