// The Errors page (card eq-4 of the Error queue plan, docs/work-board/
// error-queue-plan.md): GET /errors lists the open error reports — a job
// failed, a fix job is on it, the failed job waits — and the last 50
// resolved. Read-only; the state is the agent job store plus the error
// queue's per-fix records (internal/errq).
package dashboard

import (
	"net/http"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
)

// resolvedShown is how many resolved reports the page lists.
const resolvedShown = 50

// errorsPage is the render data for GET /errors.
type errorsPage struct {
	Open     []errq.Entry
	Resolved []errq.Entry
	// Quota holds the entries whose error text is a cloud API quota
	// refusal (improve job cloud-quota-outage-fallback, 2026-12-14): the
	// page banner says so instead of leaving the operator to read it out
	// of a resolved-table row.
	Quota      []errq.Entry
	QuotaReset string // "regain access on" date from the newest match, "" if none
	Err        string
}

// handleErrorsPage renders the Errors page.
func (s *Server) handleErrorsPage(w http.ResponseWriter, r *http.Request) {
	page := errorsPage{}
	st, err := s.openAgentJobStore()
	if err != nil {
		page.Err = "job store: " + err.Error()
	} else if page.Open, page.Resolved, err = errq.List(st, resolvedShown); err != nil {
		page.Err = "error queue: " + err.Error()
	}
	// Normalise only the display copy: the fix job and its stored summary keep
	// the original diagnostic text.
	for i := range page.Open {
		page.Open[i].FixTitle = errorTextForDisplay(page.Open[i].FixTitle)
		page.Open[i].FixSummary = errorTextForDisplay(page.Open[i].FixSummary)
	}
	for i := range page.Resolved {
		page.Resolved[i].FixTitle = errorTextForDisplay(page.Resolved[i].FixTitle)
		page.Resolved[i].FixSummary = errorTextForDisplay(page.Resolved[i].FixSummary)
	}
	// Classify quota failures across both tables; the newest match's
	// "regain access on" date (if any) goes in the banner.
	var newest = ""
	for _, e := range append(append([]errq.Entry{}, page.Open...), page.Resolved...) {
		if !e.IsQuota {
			continue
		}
		page.Quota = append(page.Quota, e)
		if e.QuotaReset > newest {
			newest = e.QuotaReset
		}
	}
	page.QuotaReset = newest
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "errors.html", page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}
