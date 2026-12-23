package dashboard

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/mockups"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
)

// The mock-up comparison on /benchmarks: the owner writes one brief, the
// night planner and the brain each draw a page, and the names stay hidden
// until the owner picks. The planner container draws them
// (specs/planner.md); this side writes the request and the pick
// (internal/mockups).

type mockupSide struct {
	Model   string  `json:"model"`
	Seconds float64 `json:"seconds"`
	Error   string  `json:"error,omitempty"`
}

type mockupView struct {
	ID      string `json:"id"`
	Brief   string `json:"brief"`
	Created string `json:"created"`
	Done    int    `json:"done"` // finished pages, 0-2; not which
	Ready   bool   `json:"ready"`
	Failed  bool   `json:"failed"`
	Pick    string `json:"pick,omitempty"`
	// Sides is set only after the pick, or when there is nothing left to pick.
	// The times would give the models away as surely as the names.
	Sides *[2]mockupSide `json:"sides,omitempty"`
}

func mockupsDir() string { return mockups.Dir(planningDir()) }

// modelName is the registry's display name, or the id.
func (s *Server) modelName(id string) string {
	if reg, err := loadRegistry(s.modelsPath); err == nil && reg != nil {
		if m, ok := reg.Get(id); ok {
			return m.DisplayName
		}
	}
	return id
}

func (s *Server) handleMockupList(w http.ResponseWriter, r *http.Request) {
	out := []mockupView{}
	for i, c := range mockups.List(mockupsDir()) {
		if i == 20 {
			break
		}
		v := mockupView{ID: c.ID, Brief: c.Brief, Created: c.Created.Format(time.RFC3339), Ready: c.Ready(), Failed: c.Failed()}
		for _, res := range c.Results {
			if res != nil {
				v.Done++
			}
		}
		if c.Pick != nil {
			v.Pick = c.Pick.Side
		}
		if c.Pick != nil || c.Failed() {
			var sides [2]mockupSide
			for i, id := range c.Models {
				sides[i].Model = s.modelName(id)
				if res := c.Results[i]; res != nil {
					sides[i].Seconds, sides[i].Error = res.Seconds, res.Error
				}
			}
			v.Sides = &sides
		}
		out = append(out, v)
	}
	respondJSONStatus(w, map[string]any{"comparisons": out}, http.StatusOK)
}

func (s *Server) handleMockupCreate(w http.ResponseWriter, r *http.Request) {
	if !planJSONOnly(w, r) {
		return
	}
	var in struct {
		Brief string `json:"brief"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		planError(w, "bad JSON body", http.StatusBadRequest)
		return
	}
	models := [2]string{loadPlanSchedule(planningDir()).PlannerModel, planworker.DefaultExecutorPolicy().DefaultExecutor}
	req, err := mockups.Create(mockupsDir(), in.Brief, models, time.Now())
	if err != nil {
		planError(w, err.Error(), http.StatusBadRequest)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true, "id": req.ID}, http.StatusOK)
}

func (s *Server) handleMockupPick(w http.ResponseWriter, r *http.Request) {
	if !planJSONOnly(w, r) {
		return
	}
	var in struct {
		Side string `json:"side"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		planError(w, "bad JSON body", http.StatusBadRequest)
		return
	}
	if err := mockups.Choose(mockupsDir(), filepath.Base(r.PathValue("id")), in.Side, time.Now()); err != nil {
		planError(w, err.Error(), http.StatusConflict)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true}, http.StatusOK)
}

// handleMockupPage serves a model's HTML. It is untrusted: the sandbox gives
// it no scripts, no network and no access to the dashboard.
func (s *Server) handleMockupPage(w http.ResponseWriter, r *http.Request) {
	b, err := mockups.HTML(mockupsDir(), r.PathValue("id"), r.PathValue("side"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(b)
}
