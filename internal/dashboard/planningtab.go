package dashboard

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planner"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// The Planning tab (/planning): plan jobs run on the night planner only
// inside a window that the planner container (specs/planner.md) opens. The dashboard
// never starts or stops anything; it shares files with that service under
// DATA = ~/.local/share/jarvis/planning:
//
//	DATA/schedule.json            we write; the service reads it every tick
//	DATA/requests/run-now-*.json  we write; the service consumes them
//	DATA/state.json               the service writes; a stale mtime = down
//	DATA/history.jsonl            the service appends one line per window

const (
	// planStaleAfter is how old state.json may be while the service is idle
	// (it ticks every 20 s). Opening and closing a window block for minutes
	// inside one tick, so those phases get planBusyStaleAfter.
	planStaleAfter     = 90 * time.Second
	planBusyStaleAfter = 45 * time.Minute
	planHistoryMax     = 20
	planFinishedMax    = 100
)

var planClockRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

type planSchedule struct {
	Enabled          bool   `json:"enabled"`
	NightStart       string `json:"night_start"`
	NightEnd         string `json:"night_end"`
	MaxWindowMinutes int    `json:"max_window_minutes"`
	PlannerModel     string `json:"planner_model"`
}

// planService is state.json plus the liveness verdict.
type planService struct {
	Alive           bool   `json:"alive"`
	Phase           string `json:"phase"`
	Reason          string `json:"reason"`
	StartedAt       any    `json:"started_at"`
	PendingPlans    int    `json:"pending_plans"`
	RunningPlans    int    `json:"running_plans"`
	NextNightWindow string `json:"next_night_window"`
	Note            string `json:"note"`
}

type waitingPlan struct {
	ID      string `json:"id"`
	Link    string `json:"link"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Model   string `json:"model"`
	Created string `json:"created"`
	Held    string `json:"held,omitempty"`
}

// finishedPlan is one row of the Finished plans table; Finished is RFC3339
// and the page formats it.
type finishedPlan struct {
	ID       string `json:"id"`
	Link     string `json:"link"`
	Title    string `json:"title"`
	Finished string `json:"finished"`
	Tasks    int    `json:"tasks"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
}

// planRun is one history.jsonl line. The times are passed through as the
// service wrote them (unix seconds or an ISO string); the page formats them.
type planRun struct {
	Reason      string  `json:"reason"`
	StartedAt   any     `json:"started_at"`
	EndedAt     any     `json:"ended_at"`
	Minutes     float64 `json:"minutes"`
	PlansBefore int     `json:"plans_before"`
	PlansAfter  int     `json:"plans_after"`
	Outcome     string  `json:"outcome"`
	Error       string  `json:"error"`
}

type planningView struct {
	Service        planService    `json:"service"`
	Schedule       planSchedule   `json:"schedule"`
	DefaultPlanner string         `json:"default_planner"`
	Requested      bool           `json:"requested"`
	Blocked        string         `json:"blocked"` // why Run now is disabled; "" = enabled
	Plans          []waitingPlan  `json:"plans"`
	PlansError     string         `json:"plans_error,omitempty"`
	Finished       []finishedPlan `json:"finished"`
	FinishedError  string         `json:"finished_error,omitempty"`
	History        []planRun      `json:"history"`
}

func planningDir() string {
	if d := os.Getenv("PLANWIN_DATA"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "jarvis", "planning")
}

// planDir is the directory the night planner writes mockup-<page>.html into.
func (s *Server) planDir(id string) string {
	return filepath.Join(filepath.Dir(s.historyPath), "plans", id)
}

// loadPlanSchedule mirrors the service: a missing or bad file is the defaults.
func loadPlanSchedule(dir string) planSchedule {
	d := planner.DefaultSettings()
	def := planSchedule{d.Enabled, d.NightStart, d.NightEnd, d.MaxWindowMinutes, d.PlannerModel}
	b, err := os.ReadFile(filepath.Join(dir, "schedule.json"))
	if err != nil {
		return def
	}
	s := def
	if json.Unmarshal(b, &s) != nil {
		return def
	}
	return s
}

func loadPlanService(dir string) planService {
	path := filepath.Join(dir, "state.json")
	fi, err := os.Stat(path)
	if err != nil {
		return planService{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return planService{}
	}
	var s planService
	if json.Unmarshal(b, &s) != nil {
		return planService{}
	}
	limit := planStaleAfter
	switch s.Phase {
	case "opening", "starting_engine", "closing":
		limit = planBusyStaleAfter
	}
	s.Alive = time.Since(fi.ModTime()) < limit
	return s
}

// loadPlanHistory returns the newest runs first; bad lines are skipped.
func loadPlanHistory(dir string) []planRun {
	out := []planRun{}
	f, err := os.Open(filepath.Join(dir, "history.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var r planRun
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Outcome != "" {
			out = append([]planRun{r}, out...)
		}
		if len(out) > planHistoryMax {
			out = out[:planHistoryMax]
		}
	}
	return out
}

func planRunRequested(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "requests", "run-now-*.json"))
	return len(m) > 0
}

// planTitleRe matches the titles every kind of planning job has had: "Plan:
// x" (uploads, the night planner, plans written by a cloud model), "Plan
// (later): x", and the Plane bridge's "Plane: plan epic x".
var planTitleRe = regexp.MustCompile(`^(?:Plan(?: \([^)]*\))?|Plane: plan epic):? +`)

// isPlan says whether a job is a planning job. The title decides, because the
// instructions have had several formats; the jobs a plan files are titled by
// their own work.
func isPlan(j agentjob.Job) bool {
	return strings.HasPrefix(j.ID, "plane-plan_epic-") || strings.HasPrefix(j.Title, "Plan: ") || strings.HasPrefix(j.Title, "Plan (")
}

func planTitle(j agentjob.Job) string {
	if t := planTitleRe.ReplaceAllString(j.Title, ""); t != "" {
		return t
	}
	return j.ID
}

// planLink is the plan's own page, or the job's page for a plan whose id that
// page does not take.
func planLink(id string) string {
	if planIDRe.MatchString(id) {
		return "/planning/plans/" + id
	}
	return "/jobs/" + url.PathEscape(id)
}

// waitingPlans lists the plan jobs that have not finished.
func (s *Server) waitingPlans() ([]waitingPlan, error) {
	out := []waitingPlan{}
	st, err := s.openAgentJobStore()
	if err != nil {
		return out, err
	}
	jobs, err := st.List()
	if err != nil {
		return out, err
	}
	for _, j := range jobs {
		if !isPlan(j) {
			continue
		}
		switch j.Status {
		case "ready", "waiting", "parked", "running":
		default:
			continue
		}
		instructions := j.Instructions
		if instructions == "" {
			if full, err := st.Get(j.ID); err == nil {
				instructions = full.Instructions
			}
		}
		// Only the night planner's jobs name their model here.
		var pj planworker.Job
		json.Unmarshal([]byte(instructions), &pj)
		p := waitingPlan{ID: j.ID, Link: planLink(j.ID), Title: planTitle(j),
			Status: j.Status, Model: pj.ModelID, Held: j.HeldReason}
		if !j.CreatedAt.IsZero() {
			p.Created = j.CreatedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, p)
	}
	return out, nil
}

// planTaskJobIDs returns the task jobs belonging to one plan, in id order.
func planTaskJobIDs(planID string, jobs []agentjob.Job) []string {
	out := []string{}
	for _, j := range jobs {
		rest, ok := strings.CutPrefix(j.ID, planID+"-")
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, "t") // older plans filed <id>-<n>
		if rest == "" || strings.TrimRight(rest, "0123456789") != "" {
			continue
		}
		out = append(out, j.ID)
	}
	sort.Strings(out)
	return out
}

// planTaskCount prefers the planner's task list, then a bare task array, and
// falls back to the plan's task jobs when tasks.json is missing or unusable.
func planTaskCount(st *agentjob.Store, id string, jobs []agentjob.Job) int {
	b, err := st.ReadFile(id, "tasks.json")
	if err == nil {
		var list struct {
			Tasks []json.RawMessage `json:"tasks"`
		}
		if json.Unmarshal(b, &list) == nil && len(list.Tasks) > 0 {
			return len(list.Tasks)
		}
		var cards []json.RawMessage
		if json.Unmarshal(b, &cards) == nil {
			return len(cards)
		}
	}
	return len(planTaskJobIDs(id, jobs))
}

// finishedPlans lists the newest planning jobs that are done, failed or skipped.
func (s *Server) finishedPlans() ([]finishedPlan, error) {
	out := []finishedPlan{}
	st, err := s.openAgentJobStore()
	if err != nil {
		return out, err
	}
	jobs, err := st.List()
	if err != nil {
		return out, err
	}
	for _, j := range jobs {
		if !isPlan(j) {
			continue
		}
		switch j.Status {
		case agentjob.Done, agentjob.Failed, "skipped":
		default:
			continue
		}
		p := finishedPlan{
			ID:     j.ID,
			Link:   planLink(j.ID),
			Title:  planTitle(j),
			Status: j.Status,
			Error:  j.Error,
			Tasks:  planTaskCount(st, j.ID, jobs),
		}
		p.Finished = j.FinishedAt
		if p.Finished == "" && !j.CreatedAt.IsZero() {
			p.Finished = j.CreatedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, k int) bool {
		ti, ie := time.Parse(time.RFC3339, out[i].Finished)
		tk, ke := time.Parse(time.RFC3339, out[k].Finished)
		if ie != nil || ke != nil {
			return ie == nil && ke != nil
		}
		return ti.After(tk)
	})
	if len(out) > planFinishedMax {
		out = out[:planFinishedMax]
	}
	return out, nil
}

// runNowBlocked says why Run now cannot be pressed, with the status the POST
// answers; ("", 0) means it can.
func runNowBlocked(sched planSchedule, svc planService) (string, int) {
	switch {
	case !svc.Alive:
		return "The planning service is not responding (docker logs jarvis-planner).", http.StatusConflict
	case !sched.Enabled:
		return "Planning is turned off. Turn it on in the schedule below.", http.StatusConflict
	case svc.Phase != "" && svc.Phase != "idle":
		return "A planning window is already open.", http.StatusConflict
	case svc.PendingPlans <= 0:
		return "No plans are waiting for the night planner.", http.StatusBadRequest
	}
	return "", 0
}

func (s *Server) planningState() planningView {
	dir := planningDir()
	v := planningView{
		Service:   loadPlanService(dir),
		Schedule:  loadPlanSchedule(dir),
		Requested: planRunRequested(dir),
		History:   loadPlanHistory(dir),
	}
	if cfg, err := settings.Load(s.settingsPath); err == nil {
		v.DefaultPlanner = cfg.DefaultPlanner
	}
	v.Blocked, _ = runNowBlocked(v.Schedule, v.Service)
	plans, err := s.waitingPlans()
	v.Plans = plans
	if err != nil {
		v.PlansError = err.Error()
	}
	finished, err := s.finishedPlans()
	v.Finished = finished
	if err != nil {
		v.FinishedError = err.Error()
	}
	return v
}

func (s *Server) handlePlanningPage(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "planning.html", s.planningState()); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

func (s *Server) handlePlanningJSON(w http.ResponseWriter, r *http.Request) {
	respondJSONStatus(w, s.planningState(), http.StatusOK)
}

func planError(w http.ResponseWriter, msg string, status int) {
	respondJSONStatus(w, map[string]any{"error": msg}, status)
}

// planJSONOnly refuses anything but a JSON body. A page on another site
// cannot send one without a CORS preflight, so it cannot take the brain down
// with a hidden form post while the login is off.
func planJSONOnly(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return true
	}
	planError(w, "send application/json", http.StatusUnsupportedMediaType)
	return false
}

// writePlanFile writes path atomically (temp file, then rename), so the
// service never reads half a file.
func writePlanFile(path string, payload any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(b, '\n'))
	if cerr := tmp.Chmod(0o644); err == nil {
		err = cerr
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// handlePlanningRunNow is POST /api/planning/run-now: one request file. A
// second click while the first is unconsumed writes nothing.
func (s *Server) handlePlanningRunNow(w http.ResponseWriter, r *http.Request) {
	if !planJSONOnly(w, r) {
		return
	}
	dir := planningDir()
	if msg, status := runNowBlocked(loadPlanSchedule(dir), loadPlanService(dir)); msg != "" {
		planError(w, msg, status)
		return
	}
	if !planRunRequested(dir) {
		path := filepath.Join(dir, "requests", fmt.Sprintf("run-now-%d.json", time.Now().UnixNano()))
		if err := writePlanFile(path, map[string]string{"action": "run-now"}); err != nil {
			planError(w, "could not write the request file: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	respondJSONStatus(w, map[string]any{"ok": true}, http.StatusOK)
}

// handlePlanningSchedule is POST /api/planning/schedule. It keeps any key it
// does not edit (planner_model among them).
func (s *Server) handlePlanningSchedule(w http.ResponseWriter, r *http.Request) {
	if !planJSONOnly(w, r) {
		return
	}
	var in struct {
		Enabled    *bool  `json:"enabled"`
		NightStart string `json:"night_start"`
		NightEnd   string `json:"night_end"`
		MaxHours   int    `json:"max_hours"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		planError(w, "bad JSON body (max hours must be a whole number)", http.StatusBadRequest)
		return
	}
	switch {
	case in.Enabled == nil:
		planError(w, "enabled is required", http.StatusBadRequest)
		return
	case !planClockRe.MatchString(in.NightStart) || !planClockRe.MatchString(in.NightEnd):
		planError(w, "night start and end must be HH:MM", http.StatusBadRequest)
		return
	case in.NightStart >= in.NightEnd:
		planError(w, "night start must be before night end", http.StatusBadRequest)
		return
	case in.MaxHours < 1 || in.MaxHours > 8:
		planError(w, "max hours must be 1 to 8", http.StatusBadRequest)
		return
	}
	path := filepath.Join(planningDir(), "schedule.json")
	out := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &out) != nil || out == nil {
			out = map[string]any{}
		}
	}
	out["enabled"] = *in.Enabled
	out["night_start"] = in.NightStart
	out["night_end"] = in.NightEnd
	out["max_window_minutes"] = in.MaxHours * 60
	if err := writePlanFile(path, out); err != nil {
		planError(w, "could not write the schedule: "+err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true}, http.StatusOK)
}
