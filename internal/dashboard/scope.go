// Per-viewer record filtering (multi-user card mu-9, contract in
// docs/multi-user.md §6): members see only the records they own; the
// owner sees everything. users.CanSee is the single decision; detail
// routes for another user's record answer 404, not 403, so existence
// does not leak.
package dashboard

import (
	"net/http"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// canSee reports whether the request's viewer may see a record owned by
// owner (an empty owner resolves to nathan).
func (s *Server) canSee(r *http.Request, owner string) bool {
	return users.CanSee(s.viewer(r), owner)
}

// filterJobRecords keeps only the recent-job records the viewer may see.
func (s *Server) filterJobRecords(recs []JobRecord, r *http.Request) []JobRecord {
	out := make([]JobRecord, 0, len(recs))
	for _, rec := range recs {
		if s.canSee(r, rec.Owner) {
			out = append(out, rec)
		}
	}
	return out
}

// filterAgentJobs keeps only the live job records the viewer may see.
func (s *Server) filterAgentJobs(jobs []agentjob.Job, r *http.Request) []agentjob.Job {
	out := make([]agentjob.Job, 0, len(jobs))
	for _, j := range jobs {
		if s.canSee(r, j.Owner) {
			out = append(out, j)
		}
	}
	return out
}

// filterQueueBands removes other users' jobs from every band.
func (s *Server) filterQueueBands(bands []queueBand, r *http.Request) []queueBand {
	for i := range bands {
		jobs := make([]queueJob, 0, len(bands[i].Jobs))
		for _, j := range bands[i].Jobs {
			if s.canSee(r, j.Owner) {
				jobs = append(jobs, j)
			}
		}
		bands[i].Jobs = jobs
	}
	return bands
}

// jobVisibleFor resolves a job id to its owner and applies CanSee. A job
// that exists in neither the live store nor the history is "visible" —
// the handler answers its own not-found, and refusing early would only
// confirm which ids are real.
func (s *Server) jobVisibleFor(r *http.Request, id string) bool {
	owner, found := "", false
	if st, err := s.openAgentJobStore(); err == nil {
		if j, err := st.Get(id); err == nil {
			owner, found = j.Owner, true
		}
	}
	if !found {
		// The same lookup the job page uses, so the owner the scope check
		// resolves is the owner the page renders. An id older than the
		// recent tail is still in the history, and still someone's job.
		if rec, ok := s.historyRecord(id); ok {
			owner, found = rec.Owner, true
		}
	}
	if !found {
		return true
	}
	return s.canSee(r, owner)
}

// jobDenied renders the §6 answer for another user's record: 404 (never
// 403 — a 403 confirms the job exists).
func (s *Server) jobDenied(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		respondJSONStatus(w, map[string]any{"error": "not found"}, http.StatusNotFound)
		return
	}
	http.NotFound(w, r)
}
// jobScope wraps a per-job detail handler: a member asking for another
// user's job id is answered 404 before the handler runs (§6).
func (s *Server) jobScope(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.jobVisibleFor(r, r.PathValue("id")) {
			s.jobDenied(w, r)
			return
		}
		h(w, r)
	})
}
