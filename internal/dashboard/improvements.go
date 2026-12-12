// The improvements page (improve-loop phase 2): the owner's decision UI
// for the improve loop's proposals (docs/improve-loop.md). GET
// /improvements lists them (status filter, why/proposal text); POST
// /api/improvements/{id}/decide records the one decision — first decision
// wins — and an approve auto-schedules the planning job through the same
// internal/improve.Schedule the jarvis-improve CLI uses.
package dashboard

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/improve"
)

type improvementsState struct {
	store *improve.Store
}

func initImprovements(historyDir string) *improvementsState {
	return &improvementsState{store: improve.NewStore(historyDir)}
}

// improvementsPage is the render data for GET /improvements.
type improvementsPage struct {
	// Status is the active filter ("" = all). Filters is the fixed filter
	// set and Counts the proposal count per status (over all proposals).
	Status    string
	Filters   []string
	Counts    map[string]int
	Proposals []improve.Proposal
	Err       string
}

// handleImprovementsPage renders the standalone improvements page.
func (is *improvementsState) handleImprovementsPage(s *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		switch status {
		case "":
		case improve.StatusProposed, improve.StatusApproved, improve.StatusScheduled, improve.StatusRejected:
		default:
			http.Error(w, "unknown status filter "+status, http.StatusBadRequest)
			return
		}
		all, err := is.store.List("")
		if err != nil {
			http.Error(w, "proposal store: "+err.Error(), http.StatusInternalServerError)
			return
		}
		counts := map[string]int{}
		for _, p := range all {
			counts[p.Status]++
		}
		ps, err := is.store.List(status)
		if err != nil {
			http.Error(w, "proposal store: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if ps == nil {
			ps = []improve.Proposal{}
		}
		page := improvementsPage{
			Status:    status,
			Filters:   []string{improve.StatusProposed, improve.StatusApproved, improve.StatusScheduled, improve.StatusRejected},
			Counts:    counts,
			Proposals: ps,
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.tmpl.ExecuteTemplate(w, "improvements.html", page); err != nil {
			http.Error(w, "render error", http.StatusInternalServerError)
		}
	}
}

// decideRequest is the body of POST /api/improvements/{id}/decide.
type decideRequest struct {
	Approve bool   `json:"approve"`
	By      string `json:"by"`
	Note    string `json:"note"`
}

// handleImprovementDecide records the decision. Approve then auto-schedules
// the planning job (same path as the CLI); if that enqueue fails the
// decision still stands and the answer says to retry with
// `jarvis-improve schedule <id>`.
func (is *improvementsState) handleImprovementDecide(s *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req decideRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
			http.Error(w, "bad request body", http.StatusBadRequest)
			return
		}
		by := strings.TrimSpace(req.By)
		if by == "" {
			by = "nathan" // the page is the owner's decision UI
		}
		p, err := is.store.Decide(id, by, strings.TrimSpace(req.Note), req.Approve)
		if err != nil {
			switch {
			case errors.Is(err, improve.ErrDecided):
				http.Error(w, err.Error(), http.StatusConflict)
			case errors.Is(err, improve.ErrNotFound):
				http.Error(w, err.Error(), http.StatusNotFound)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		if req.Approve {
			jobs, err := s.openAgentJobStore()
			if err != nil {
				is.reportScheduleFailure(w, p, "job store: "+err.Error())
				return
			}
			if _, err := improve.Schedule(jobs, is.store, p); err != nil {
				is.reportScheduleFailure(w, p, err.Error())
				return
			}
			p, err = is.store.Get(p.ID)
			if err != nil {
				http.Error(w, "scheduled but the proposal re-read failed: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
		respondJSON(w, p)
	}
}

func (is *improvementsState) reportScheduleFailure(w http.ResponseWriter, p improve.Proposal, detail string) {
	http.Error(w, "approval recorded but scheduling failed: "+detail+
		"; retry with jarvis-improve schedule "+p.ID, http.StatusInternalServerError)
}
