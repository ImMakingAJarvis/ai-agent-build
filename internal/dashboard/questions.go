// Jobs' questions on the dashboard: the open ones, and answering one. An
// answer here is the same as a Discord reply: it reaches the asking job.
package dashboard

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// openQuestions are the questions the viewer may answer, oldest first.
func (s *Server) openQuestions(r *http.Request, st *agentjob.Store) ([]agentjob.Question, error) {
	all, err := st.Questions()
	if err != nil {
		return nil, err
	}
	out := []agentjob.Question{}
	for _, q := range all {
		if s.canSee(r, q.Owner) && st.IsOpen(q) {
			out = append(out, q)
		}
	}
	return out, nil
}

func (s *Server) handleQuestions(w http.ResponseWriter, r *http.Request) {
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	qs, err := s.openQuestions(r, st)
	if err != nil {
		http.Error(w, "load questions: "+err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, map[string]any{"open": qs})
}

func (s *Server) handleQuestionAnswer(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "want application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		ID     string `json:"id"`
		Answer string `json:"answer"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || strings.TrimSpace(req.Answer) == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	q, err := st.Question(req.ID)
	if err != nil || !s.canSee(r, q.Owner) {
		http.Error(w, "no such question", http.StatusNotFound)
		return
	}
	if _, err := st.AnswerQuestion(req.ID, req.Answer, "dashboard"); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, agentjob.ErrNotOpen) {
			code = http.StatusConflict
		}
		http.Error(w, err.Error(), code)
		return
	}
	respondJSON(w, map[string]any{"ok": true})
}
