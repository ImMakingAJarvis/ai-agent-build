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
	Err      string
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "errors.html", page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}
