package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

const planIdleState = `{"updated":1,"phase":"idle","pending_plans":2,"running_plans":0,"note":""}`

// planData points PLANWIN_DATA at a temp dir; state "" writes no state.json.
func planData(t *testing.T, state string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PLANWIN_DATA", dir)
	if state != "" {
		benchWriteJSON(t, filepath.Join(dir, "state.json"), state)
	}
	return dir
}

func planPost(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return planDo(t, s, http.MethodPost, path, "application/json", body, nil)
}

func planDo(t *testing.T, s *Server, method, path, contentType, body string, viewer *users.User) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if viewer != nil {
		req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	return rec
}

func planRequests(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "requests", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPlanningRunNowWritesOneFile(t *testing.T) {
	s := newTestServer(t)
	dir := planData(t, planIdleState)
	for i := 0; i < 2; i++ {
		if rec := planPost(t, s, "/api/planning/run-now", "{}"); rec.Code != http.StatusOK {
			t.Fatalf("click %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	files := planRequests(t, dir)
	if len(files) != 1 || !strings.HasPrefix(filepath.Base(files[0]), "run-now-") {
		t.Fatalf("request files = %v", files)
	}
	b, _ := os.ReadFile(files[0])
	if strings.TrimSpace(string(b)) != `{"action":"run-now"}` {
		t.Errorf("payload = %s", b)
	}
}

func TestPlanningRunNowRefused(t *testing.T) {
	s := newTestServer(t)
	cases := []struct {
		name, state, schedule string
		want                  int
	}{
		{"no service", "", "", http.StatusConflict},
		{"nothing waiting", `{"phase":"idle","pending_plans":0}`, "", http.StatusBadRequest},
		{"window open", `{"phase":"running","pending_plans":2}`, "", http.StatusConflict},
		{"turned off", planIdleState, `{"enabled":false}`, http.StatusConflict},
	}
	for _, c := range cases {
		dir := planData(t, c.state)
		if c.schedule != "" {
			benchWriteJSON(t, filepath.Join(dir, "schedule.json"), c.schedule)
		}
		if rec := planPost(t, s, "/api/planning/run-now", "{}"); rec.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, rec.Code, c.want, rec.Body)
		}
		if f := planRequests(t, dir); len(f) != 0 {
			t.Errorf("%s: wrote %v", c.name, f)
		}
	}
}

// A form post is what another website could send without a preflight; a
// member may not take the brain down either.
func TestPlanningPostsGuarded(t *testing.T) {
	s := newTestServer(t)
	dir := planData(t, planIdleState)
	for _, path := range []string{"/api/planning/run-now", "/api/planning/schedule"} {
		if rec := planDo(t, s, http.MethodPost, path, "application/x-www-form-urlencoded", "a=1", nil); rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s form post: %d", path, rec.Code)
		}
		member := users.User{ID: "sam", Role: "member"}
		if rec := planDo(t, s, http.MethodPost, path, "application/json", "{}", &member); rec.Code != http.StatusForbidden {
			t.Errorf("%s member: %d", path, rec.Code)
		}
	}
	if f := planRequests(t, dir); len(f) != 0 {
		t.Errorf("wrote %v", f)
	}
}

func TestPlanningServiceStaleness(t *testing.T) {
	old := time.Now().Add(-5 * time.Minute)
	for phase, alive := range map[string]bool{"idle": false, "running": false, "starting_engine": true} {
		dir := planData(t, `{"phase":"`+phase+`"}`)
		if err := os.Chtimes(filepath.Join(dir, "state.json"), old, old); err != nil {
			t.Fatal(err)
		}
		if got := loadPlanService(dir).Alive; got != alive {
			t.Errorf("%s five minutes old: alive = %v, want %v", phase, got, alive)
		}
	}
}

func TestPlanningSchedule(t *testing.T) {
	s := newTestServer(t)
	dir := planData(t, "")
	path := filepath.Join(dir, "schedule.json")
	for name, body := range map[string]string{
		"25:00":      `{"enabled":true,"night_start":"25:00","night_end":"26:00","max_hours":4}`,
		"start>=end": `{"enabled":true,"night_start":"06:00","night_end":"06:00","max_hours":4}`,
		"zero hours": `{"enabled":true,"night_start":"01:00","night_end":"06:00","max_hours":0}`,
		"nine hours": `{"enabled":true,"night_start":"01:00","night_end":"06:00","max_hours":9}`,
		"no enabled": `{"night_start":"01:00","night_end":"06:00","max_hours":4}`,
	} {
		if rec := planPost(t, s, "/api/planning/schedule", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a rejected schedule was written")
	}
	benchWriteJSON(t, path, `{"planner_model":"other"}`)
	rec := planPost(t, s, "/api/planning/schedule", `{"enabled":false,"night_start":"02:30","night_end":"05:00","max_hours":2}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	b, _ := os.ReadFile(path)
	want := `{"enabled":false,"max_window_minutes":120,"night_end":"05:00","night_start":"02:30","planner_model":"other"}`
	if strings.TrimSpace(string(b)) != want {
		t.Errorf("schedule.json = %s", b)
	}
}

func TestPlanningPage(t *testing.T) {
	s := newTestServer(t)
	for _, state := range []string{"", planIdleState} {
		dir := planData(t, state)
		benchWriteJSON(t, filepath.Join(dir, "history.jsonl"),
			"{\"outcome\":\"done\",\"reason\":\"night\"}\nnot json\n{\"outcome\":\"error\",\"error\":\"</script>\"}\n")
		rec := planDo(t, s, http.MethodGet, "/planning", "", "", nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Run planning now") {
			t.Fatalf("page: %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), `"</script>"`) {
			t.Error("history text is not escaped inside the script")
		}
		h := loadPlanHistory(dir)
		if len(h) != 2 || h[0].Outcome != "error" {
			t.Errorf("history = %+v, want 2 newest first", h)
		}
		if rec := planDo(t, s, http.MethodGet, "/api/planning", "", "", nil); rec.Code != http.StatusOK {
			t.Errorf("api: %d %s", rec.Code, rec.Body)
		}
	}
}

func TestPlanningFinishedPlansPage(t *testing.T) {
	s := newTestServer(t)
	planData(t, planIdleState)
	owner := users.DefaultUser()
	rec := planDo(t, s, http.MethodGet, "/planning", "", "", &owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("page: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{"Finished plans", `id="finished"`, "finished_error", "a.href = f.link", "Waiting plans"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestPlanningWaitingPlansSkipsPlanTasks(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	planning, err := planJobInstructions("plan-a-1", "epic-a-1", "A", "m", "high", "text")
	if err != nil {
		t.Fatal(err)
	}
	for id, instructions := range map[string]string{"plan-a-1": planning, "plan-a-1-2": "build the thing"} {
		if _, err := st.Ingest(agentjob.Spec{ID: id, Title: map[bool]string{true: "Plan: A", false: "build A"}[id == "plan-a-1"], Instructions: instructions}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.waitingPlans()
	if err != nil || len(got) != 1 || got[0].ID != "plan-a-1" || got[0].Model != "m" {
		t.Fatalf("waiting = %+v (%v), want only plan-a-1", got, err)
	}
}

func TestPlanningFinishedPlans(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	planningA, err := planJobInstructions("plan-a-1", "epic-a-1", "A", "m", "high", "text")
	if err != nil {
		t.Fatal(err)
	}
	planningB, err := planJobInstructions("plan-b-2", "epic-b-2", "B", "m", "high", "text")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-a-1", Title: "Plan: A", Instructions: planningA}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-a-1", agentjob.State{Status: agentjob.Done, FinishedAt: "2026-01-02T03:04:05Z"}); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("plan-a-1", "tasks.json", []byte(`{"epic":"","tasks":[{"title":"one"},{"title":"two"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-b-2", Title: "Plan: B", Instructions: planningB}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-b-2", agentjob.State{Status: agentjob.Failed, FinishedAt: "2026-01-03T03:04:05Z", Error: "model timed out"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-b-2-t1", Title: "t1", Instructions: "build it"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-c-3", Title: "C: build the thing", Instructions: "build the thing"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-c-3", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}

	got, err := s.finishedPlans()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "plan-b-2" || got[1].ID != "plan-a-1" {
		t.Fatalf("finished = %+v, want [plan-b-2 plan-a-1]", got)
	}
	if got[1].Tasks != 2 {
		t.Errorf("plan-a-1 tasks = %d, want 2", got[1].Tasks)
	}
	if got[0].Tasks != 1 {
		t.Errorf("plan-b-2 tasks = %d, want 1 from the task-job fallback", got[0].Tasks)
	}
	if got[0].Error != "model timed out" {
		t.Errorf("plan-b-2 error = %q, want model timed out", got[0].Error)
	}
	for _, row := range got {
		if row.ID == "plan-b-2-t1" || row.ID == "plan-c-3" {
			t.Errorf("unexpected finished row %s", row.ID)
		}
	}

	rec := planDo(t, s, http.MethodGet, "/api/planning", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("api: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "finished") || !strings.Contains(body, "plan-a-1") {
		t.Errorf("api body missing finished plans: %s", body)
	}
}

// Every kind of planning job there has been shows, whatever its status.
func TestPlanningShowsEveryKindOfPlan(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []struct{ id, title, status string }{
		{"plan-odo-spec-1795481457", "Plan: odo-spec.md", agentjob.Done},
		{"plan-odo-spec-1795481457-3", "Scaffold the repo", agentjob.Done},
		{"jobdb-plan-1", "Plan: jobs in PostgreSQL", agentjob.Failed},
		{"oss-plan-1", "Plan (later): open-source release", "skipped"},
		{"plane-plan_epic-cc1e1352", "Plane: plan epic HERMES-1 (Hermes)", agentjob.Failed},
		{"plane-run_task-f6eea5c1", "Plane: run task TST-3", agentjob.Failed},
		{"pf-2", "Plan flow upgrades: settings page", agentjob.Done},
		{"later-plan-1", "Plan: not started", "ready"},
	} {
		if _, err := st.Ingest(agentjob.Spec{ID: j.id, Title: j.title, Instructions: "text"}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetStatus(j.id, agentjob.State{Status: j.status}); err != nil {
			t.Fatal(err)
		}
	}
	finished, err := s.finishedPlans()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]finishedPlan{}
	for _, p := range finished {
		got[p.ID] = p
	}
	want := map[string]finishedPlan{
		"plan-odo-spec-1795481457": {Title: "odo-spec.md", Status: "done", Tasks: 1, Link: "/planning/plans/plan-odo-spec-1795481457"},
		"jobdb-plan-1":             {Title: "jobs in PostgreSQL", Status: "failed", Link: "/jobs/jobdb-plan-1"},
		"oss-plan-1":               {Title: "open-source release", Status: "skipped", Link: "/jobs/oss-plan-1"},
		"plane-plan_epic-cc1e1352": {Title: "HERMES-1 (Hermes)", Status: "failed", Link: "/jobs/plane-plan_epic-cc1e1352"},
	}
	if len(got) != len(want) {
		t.Errorf("finished = %+v, want %d rows", finished, len(want))
	}
	for id, w := range want {
		g := got[id]
		if g.Title != w.Title || g.Status != w.Status || g.Tasks != w.Tasks || g.Link != w.Link {
			t.Errorf("%s = %+v, want %+v", id, g, w)
		}
	}
	waiting, err := s.waitingPlans()
	if err != nil || len(waiting) != 1 || waiting[0].ID != "later-plan-1" {
		t.Errorf("waiting = %+v (%v), want only later-plan-1", waiting, err)
	}
}
