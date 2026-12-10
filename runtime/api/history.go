// history.go is the finished-jobs feed (card m9-6c): GET /v1/history
// answers the most recent done and failed jobs — the History page and
// the Models page memory panel read it. Deps.History is the hook
// cmd/loopd wires to the job store; HistoryFromStore is the store-side
// implementation the hook runs.
package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// The GET /v1/history limit: the default when ?limit= is absent, and the
// cap when it asks for more.
const (
	historyDefaultLimit = 50
	historyMaxLimit     = 200
)

// HistoryJob is one finished job in the GET /v1/history answer.
type HistoryJob struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Driver   string `json:"driver"`
	PRURL    string `json:"pr_url"`
	Started  string `json:"started"`
	Finished string `json:"finished"`
}

// History is the GET /v1/history answer: the finished jobs, most recent
// first. Jobs is always an array, never null.
type History struct {
	Jobs []HistoryJob `json:"jobs"`
}

// HistoryFromStore builds a History from the job store: it keeps only the
// done and failed jobs, sorts them by FinishedAt descending (RFC3339; a
// job whose FinishedAt does not parse sorts last, ties by ID ascending)
// and takes at most limit of them (a limit <= 0 takes all). cmd/loopd
// wires this to Deps.History.
func HistoryFromStore(store *agentjob.Store, limit int) (History, error) {
	jobs, err := store.List()
	if err != nil {
		return History{}, err
	}
	type row struct {
		job      agentjob.Job
		finished time.Time
	}
	rows := make([]row, 0, len(jobs))
	for _, j := range jobs {
		if j.Status != agentjob.Done && j.Status != agentjob.Failed {
			continue
		}
		fin, _ := time.Parse(time.RFC3339, j.FinishedAt)
		rows = append(rows, row{job: j, finished: fin})
	}
	sort.Slice(rows, func(a, b int) bool {
		if !rows[a].finished.Equal(rows[b].finished) {
			return rows[a].finished.After(rows[b].finished)
		}
		return rows[a].job.ID < rows[b].job.ID
	})
	if limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	h := History{Jobs: make([]HistoryJob, 0, len(rows))}
	for _, r := range rows {
		h.Jobs = append(h.Jobs, HistoryJob{
			ID:       r.job.ID,
			Title:    r.job.Title,
			Status:   r.job.Status,
			Driver:   r.job.Driver,
			PRURL:    r.job.PRURL,
			Started:  r.job.StartedAt,
			Finished: r.job.FinishedAt,
		})
	}
	return h, nil
}

// handleHistory serves GET /v1/history?limit=n: {"jobs":[HistoryJob...]}
// — the finished jobs (done and failed), most recent first. limit defaults
// to 50 and caps at 200; a limit that is not a positive number is 400. A
// server without Deps.History answers 503; a History error is 500
// {"error":"history: <msg>"}. Every string passes the Redactor
// (writeJSON), so Title and PRURL never leak a secret.
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	limit := historyDefaultLimit
	if qs := r.URL.Query().Get("limit"); qs != "" {
		n, err := strconv.Atoi(qs)
		if err != nil || n <= 0 {
			httpError(w, http.StatusBadRequest, "limit must be a positive number")
			return
		}
		limit = n
	}
	if limit > historyMaxLimit {
		limit = historyMaxLimit
	}
	if s.deps.History == nil {
		httpError(w, http.StatusServiceUnavailable, "history is not wired")
		return
	}
	h, err := s.deps.History(limit)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "history: %v", err)
		return
	}
	if h.Jobs == nil {
		h.Jobs = []HistoryJob{}
	}
	s.writeJSON(w, h)
}