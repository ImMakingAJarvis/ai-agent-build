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
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/improve"
)

type improvementsState struct {
	store *improve.Store
}

func initImprovements(historyDir string) *improvementsState {
	return &improvementsState{store: improve.NewStore(historyDir)}
}

// proposalRow is a proposal as the page renders it: the stored fields plus
// the server-computed age. The pile is the problem the row exists for — a
// proposal that has sat for days needs to look older than one from this
// morning, and the age is computed once here so the template stays dumb.
type proposalRow struct {
	improve.Proposal
	// Age is how long the proposal has waited, e.g. "3d", "14h", "42m".
	Age string
	// Stale marks an undecided proposal past staleAge: the pile has not
	// moved and the page should say so.
	Stale bool
	// CreatedTS and DecidedTS are the two timestamps in RFC3339, the form
	// the .ts script hook feeds to new Date(). They exist because the
	// embedded Proposal's own fields would reach the template through
	// Go's Time.String() ("2026-12-14 11:09:34.273526037 +0000 UTC"),
	// which is not a portable date string — ECMA-262 guarantees Date.parse
	// only ISO-8601, and stricter engines answer Invalid Date for the
	// rest, so the card showed a broken time on some phones.
	CreatedTS string
	DecidedTS string
}

// staleAge is the wait after which an undecided proposal is flagged. The
// pile triaged on 2026-12-14 (docs/improve-pile-triage-2026-12-14.md) had
// proposals two days old with no decision at all, so two days is the line.
const staleAge = 48 * time.Hour

// improvementsPage is the render data for GET /improvements.
type improvementsPage struct {
	// Status is the active filter ("" = all). Filters is the fixed filter
	// set and Counts the proposal count per status (over all proposals).
	Status    string
	Filters   []string
	Counts    map[string]int
	Proposals []proposalRow
	Err       string

	// Pending is the number of undecided proposals and OldestAge how long
	// the oldest one has waited — the pile at a glance, above the filter
	// row. LastDecision is the most recent decided_at, RFC3339, "" when
	// nothing has been decided yet.
	Pending        int
	OldestAge      string
	LastDecisionTS string

	// StaleCount is how many undecided proposals are past staleAge — the
	// banner names the number so the pile's age is visible without
	// scanning rows. StaleFilter records ?stale=1, which narrows the list
	// to the stale ones (imp-20261212-50f30f sat nine days reading urgent
	// after its premises stopped being true; the count and the view are
	// what tell the owner to re-check before deciding). StaleAfter is the
	// threshold as the page words it ("48h"), rendered from the constant
	// so the copy cannot drift from the code.
	StaleCount  int
	StaleFilter bool
	StaleAfter  string
}

// ageString renders a wait the way the page shows it: minutes under an
// hour, hours under two days, days above that.
func ageString(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Hour:
		m := int(d.Minutes())
		if m < 1 {
			m = 1 // a proposal created seconds ago still reads "1m", never "0m"
		}
		return fmt.Sprintf("%dm", m)
	case d < 2*time.Hour*24:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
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
		// ?stale=1 (or true) narrows the list to the stale undecided
		// proposals; any other value is ignored, not an error — it is a
		// view toggle, not a filter the links depend on.
		staleQ := strings.TrimSpace(r.URL.Query().Get("stale"))
		staleFilter := staleQ == "1" || strings.EqualFold(staleQ, "true")
		all, err := is.store.List("")
		if err != nil {
			http.Error(w, "proposal store: "+err.Error(), http.StatusInternalServerError)
			return
		}
		counts := map[string]int{}
		now := time.Now()
		var oldest, lastDecision time.Time
		staleCount := 0
		for _, p := range all {
			counts[p.Status]++
			if p.Status == improve.StatusProposed {
				if oldest.IsZero() || p.CreatedAt.Before(oldest) {
					oldest = p.CreatedAt
				}
				if now.Sub(p.CreatedAt) >= staleAge {
					staleCount++
				}
			}
			if p.DecidedAt != nil && p.DecidedAt.After(lastDecision) {
				lastDecision = *p.DecidedAt
			}
		}
		ps, err := is.store.List(status)
		if err != nil {
			http.Error(w, "proposal store: "+err.Error(), http.StatusInternalServerError)
			return
		}
		rows := make([]proposalRow, 0, len(ps))
		for _, p := range ps {
			waited := now.Sub(p.CreatedAt)
			stale := p.Status == improve.StatusProposed && waited >= staleAge
			if staleFilter && !stale {
				continue
			}
			row := proposalRow{
				Proposal:  p,
				Age:       ageString(waited),
				Stale:     stale,
				CreatedTS: p.CreatedAt.UTC().Format(time.RFC3339),
			}
			if p.DecidedAt != nil {
				row.DecidedTS = p.DecidedAt.UTC().Format(time.RFC3339)
			}
			rows = append(rows, row)
		}
		page := improvementsPage{
			Status:      status,
			Filters:     []string{improve.StatusProposed, improve.StatusApproved, improve.StatusScheduled, improve.StatusRejected},
			Counts:      counts,
			Proposals:   rows,
			Pending:     counts[improve.StatusProposed],
			StaleCount:  staleCount,
			StaleFilter: staleFilter,
			StaleAfter:  fmt.Sprintf("%dh", int(staleAge.Hours())),
		}
		if !oldest.IsZero() {
			page.OldestAge = ageString(now.Sub(oldest))
		}
		if !lastDecision.IsZero() {
			page.LastDecisionTS = lastDecision.UTC().Format(time.RFC3339)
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
