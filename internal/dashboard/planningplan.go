// Package dashboard: the plan page (/planning/plans/{id}) shows what the night
// planner wrote for one plan (specs/planner.md): the design document, the task
// cards and each mock-up beside its design notes.
package dashboard

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// splitPlanDoc separates the design text from the per-page notes written by
// the night planner. A page block starts with "# Page: " and may include a
// "Mock-up: " line before its notes.
func splitPlanDoc(src string) (string, map[string]string) {
	lines := strings.Split(src, "\n")
	notes := map[string]string{}
	designEnd := len(lines)

	for i := 0; i < len(lines); {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "# Page: ") {
			i++
			continue
		}

		if designEnd == len(lines) {
			designEnd = i
		}
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, "# Page: "))

		end := i + 1
		for end < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[end]), "# Page: ") {
			end++
		}
		body := lines[i+1 : end]

		for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
			body = body[1:]
		}
		if len(body) > 0 && strings.HasPrefix(strings.TrimSpace(body[0]), "Mock-up: ") {
			body = body[1:]
			for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
				body = body[1:]
			}
		}

		notes[name] = strings.TrimSpace(strings.Join(body, "\n"))
		i = end
	}

	return strings.TrimSpace(strings.Join(lines[:designEnd], "\n")), notes
}

// planCardView is one task card on the plan page, including its job status.
type planCardView struct {
	Title  string
	Goal   string
	Files  []string
	Steps  []string
	Check  string
	Size   string
	Status string
	JobID  string
}

// planMockupView is one mock-up and the notes written for its page.
type planMockupView struct {
	Name     string
	Src      string
	Notes    template.HTML
	HasNotes bool
}

// planPage is the plan page view; Finished is RFC3339 and formatted by the
// template.
type planPage struct {
	ID        string
	Title     string
	Status    string
	Error     string
	Finished  string
	Design    template.HTML
	HasDesign bool
	Cards     []planCardView
	Mockups   []planMockupView
}

// planTasks is the tasks.json shape written by the night planner.
type planTasks struct {
	Tasks []planTask `json:"tasks"`
}

// planTask is the JSON shape of planworker.Task.
type planTask struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	Files           []string `json:"files"`
	AcceptanceCheck string   `json:"acceptance_check"`
	Size            string   `json:"size"`
}

var planMockupNameRe = regexp.MustCompile(`^mockup-([a-z][a-z0-9-]{1,40})\.html$`)

// planPageNameRe is the page-name rule the night planner uses for
// mockup-<page>.html; anything else never reaches the filesystem.
var planPageNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)

// cardSteps separates a card's goal from its numbered steps. A page card's
// design notes follow the steps and are not included in the last step.
func cardSteps(description string) (goal string, steps []string) {
	lines := strings.Split(description, "\n")
	goalLines := []string{}
	stepsAt := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "Steps:" {
			stepsAt = i
			break
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			goalLines = append(goalLines, trimmed)
		}
	}
	goal = strings.Join(goalLines, " ")
	if stepsAt < 0 {
		return goal, nil
	}

	for _, line := range lines[stepsAt+1:] {
		trimmed := strings.TrimSpace(line)
		separator := strings.Index(trimmed, ". ")
		if separator <= 0 {
			break
		}
		digits := trimmed[:separator]
		for _, r := range digits {
			if r < '0' || r > '9' {
				return goal, steps
			}
		}
		steps = append(steps, strings.TrimSpace(trimmed[separator+2:]))
	}
	return goal, steps
}

// loadPlanPage loads one plan's job, design, cards and mock-ups. Missing plan
// artifacts leave the corresponding parts empty rather than failing the page.
func loadPlanPage(st *agentjob.Store, planDir, id string) (planPage, error) {
	p := planPage{ID: id, Title: id}
	job, err := st.Get(id)
	if err != nil {
		return p, err
	}
	p.Title = strings.TrimPrefix(job.Title, "Plan: ")
	p.Status = job.Status
	p.Error = job.Error
	p.Finished = job.FinishedAt
	if p.Finished == "" && !job.CreatedAt.IsZero() {
		p.Finished = job.CreatedAt.UTC().Format(time.RFC3339)
	}

	notes := map[string]string{}
	if b, err := st.ReadFile(id, "plan.md"); err == nil {
		design, pageNotes := splitPlanDoc(string(b))
		notes = pageNotes
		if strings.TrimSpace(design) != "" {
			p.Design = template.HTML(renderNotesMarkdown(design))
			p.HasDesign = true
		}
	}

	if b, err := st.ReadFile(id, "tasks.json"); err == nil {
		var list planTasks
		if json.Unmarshal(b, &list) == nil {
			for i, t := range list.Tasks {
				jobID := fmt.Sprintf("%s-t%d", id, i+1)
				status := "not filed"
				if tj, gerr := st.Get(jobID); gerr == nil {
					status = tj.Status
				}
				goal, steps := cardSteps(t.Description)
				p.Cards = append(p.Cards, planCardView{
					Title:  t.Title,
					Goal:   goal,
					Files:  t.Files,
					Steps:  steps,
					Check:  t.AcceptanceCheck,
					Size:   t.Size,
					Status: status,
					JobID:  jobID,
				})
			}
		}
	}

	entries, _ := os.ReadDir(planDir)
	names := []string{}
	for _, entry := range entries {
		if match := planMockupNameRe.FindStringSubmatch(entry.Name()); len(match) == 2 {
			names = append(names, match[1])
		}
	}
	sort.Strings(names)
	for _, name := range names {
		mockup := planMockupView{
			Name: name,
			Src:  "/planning/plans/" + url.PathEscape(id) + "/mockups/" + name,
		}
		if note := notes[name]; note != "" {
			mockup.Notes = template.HTML(renderNotesMarkdown(note))
			mockup.HasNotes = true
		}
		p.Mockups = append(p.Mockups, mockup)
	}
	return p, nil
}

// handlePlanningPlanPage renders the design, task cards and mock-ups saved
// for one planning job. The route is owner-only like the rest of /planning.
func (s *Server) handlePlanningPlanPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !planIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "the job store is not readable: "+err.Error(), http.StatusInternalServerError)
		return
	}
	page, err := loadPlanPage(st, s.planDir(id), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "planningplan.html", page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

// handlePlanningPlanMockup serves one planner-written page as untrusted
// HTML. The sandbox and CSP give it no scripts, network or dashboard origin.
func (s *Server) handlePlanningPlanMockup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	page := r.PathValue("page")
	if !planIDRe.MatchString(id) || !planPageNameRe.MatchString(page) {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(s.planDir(id))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open("mockup-" + page + ".html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}
