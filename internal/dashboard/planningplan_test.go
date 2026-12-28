package dashboard

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func TestSplitPlanDoc(t *testing.T) {
	tests := []struct {
		name       string
		src        string
		wantDesign string
		wantNotes  map[string]string
	}{
		{
			name:       "design only",
			src:        "## Goal\n\nBuild the thing.\n",
			wantDesign: "## Goal\n\nBuild the thing.",
			wantNotes:  map[string]string{},
		},
		{
			name:       "two pages",
			src:        "## Goal\n\nBuild it.\n\n# Page: home\n\nMock-up: /home/u/.local/share/jarvis/plans/plan-a-1/mockup-home.html\n\nBig button on top.\n\n# Page: settings\n\nMock-up: /x/mockup-settings.html\n\nTwo columns.\n",
			wantDesign: "## Goal\n\nBuild it.",
			wantNotes: map[string]string{
				"home":     "Big button on top.",
				"settings": "Two columns.",
			},
		},
		{
			name:       "empty page notes",
			src:        "Design.\n\n# Page: empty\n\nMock-up: /x/mockup-empty.html\n",
			wantDesign: "Design.",
			wantNotes:  map[string]string{"empty": ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			design, notes := splitPlanDoc(tt.src)
			if design != tt.wantDesign {
				t.Errorf("design = %q, want %q", design, tt.wantDesign)
			}
			if notes == nil {
				t.Fatal("splitPlanDoc returned a nil notes map")
			}
			if len(notes) != len(tt.wantNotes) {
				t.Errorf("len(notes) = %d, want %d", len(notes), len(tt.wantNotes))
			}
			for name, want := range tt.wantNotes {
				got, ok := notes[name]
				if !ok {
					t.Errorf("notes[%q] is missing", name)
					continue
				}
				if got != want {
					t.Errorf("notes[%q] = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestCardSteps(t *testing.T) {
	tests := []struct {
		name        string
		description string
		wantGoal    string
		wantSteps   []string
	}{
		{
			name:        "goal and steps",
			description: "Build the first thing.\n\nSteps:\n1. do a\n2. do b\n",
			wantGoal:    "Build the first thing.",
			wantSteps:   []string{"do a", "do b"},
		},
		{
			name:        "page notes are not steps",
			description: "Build it.\n\nSteps:\n1. do a\n2. do b\n\nPage design: home\nMock-up to build to: /x/mockup-home.html\n\nBig button.\n",
			wantGoal:    "Build it.",
			wantSteps:   []string{"do a", "do b"},
		},
		{
			name:        "goal only",
			description: "Just a goal, no steps.",
			wantGoal:    "Just a goal, no steps.",
			wantSteps:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			goal, steps := cardSteps(tt.description)
			if goal != tt.wantGoal {
				t.Errorf("goal = %q, want %q", goal, tt.wantGoal)
			}
			if !reflect.DeepEqual(steps, tt.wantSteps) {
				t.Errorf("steps = %#v, want %#v", steps, tt.wantSteps)
			}
		})
	}
}

func TestLoadPlanPage(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-a-1", Title: "Plan: Night shift", Instructions: "plan"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-a-1", agentjob.State{Status: agentjob.Done, FinishedAt: "2026-01-02T03:04:05Z"}); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("plan-a-1", "plan.md", []byte("## Goal\n\nBuild it.\n\n# Page: home\n\nMock-up: /x/mockup-home.html\n\nBig button.\n")); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("plan-a-1", "tasks.json", []byte(`{"epic":"","tasks":[{"id":"one","title":"First card","description":"Build the first thing.\n\nSteps:\n1. do a\n2. do b\n","files":["a.go","b.go"],"dependencies":[],"acceptance_check":"go test ./a/","size":"S","executor_model":"m"},{"id":"two","title":"Second card","description":"Do the second.\n\nSteps:\n1. x\n","files":[],"dependencies":["one"],"acceptance_check":"go build ./...","size":"M","executor_model":"m"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-a-1-t1", Title: "First card", Instructions: "build"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-a-1-t1", agentjob.State{Status: agentjob.Done, FinishedAt: "2026-01-02T04:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.planDir("plan-a-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.planDir("plan-a-1"), "mockup-home.html"), []byte("<h1>Home</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := loadPlanPage(st, s.planDir("plan-a-1"), "plan-a-1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Night shift" || p.Status != "done" || p.Finished != "2026-01-02T03:04:05Z" {
		t.Errorf("plan metadata = %+v", p)
	}
	if !p.HasDesign || !strings.Contains(string(p.Design), "Build it.") {
		t.Errorf("design = %q, HasDesign = %v", p.Design, p.HasDesign)
	}
	if len(p.Cards) != 2 {
		t.Fatalf("cards = %d, want 2", len(p.Cards))
	}
	if p.Cards[0].Goal != "Build the first thing." || !reflect.DeepEqual(p.Cards[0].Steps, []string{"do a", "do b"}) {
		t.Errorf("first card goal/steps = %+v", p.Cards[0])
	}
	if p.Cards[0].Check != "go test ./a/" || p.Cards[0].Size != "S" || !reflect.DeepEqual(p.Cards[0].Files, []string{"a.go", "b.go"}) {
		t.Errorf("first card fields = %+v", p.Cards[0])
	}
	if p.Cards[0].Status != "done" || p.Cards[0].JobID != "plan-a-1-t1" {
		t.Errorf("first card job = %+v", p.Cards[0])
	}
	if p.Cards[1].Status != "not filed" {
		t.Errorf("second card status = %q, want not filed", p.Cards[1].Status)
	}
	if len(p.Mockups) != 1 {
		t.Fatalf("mockups = %d, want 1", len(p.Mockups))
	}
	if p.Mockups[0].Name != "home" || p.Mockups[0].Src != "/planning/plans/plan-a-1/mockups/home" {
		t.Errorf("mockup = %+v", p.Mockups[0])
	}
	if !p.Mockups[0].HasNotes || !strings.Contains(string(p.Mockups[0].Notes), "Big button.") {
		t.Errorf("mockup notes = %q, HasNotes = %v", p.Mockups[0].Notes, p.Mockups[0].HasNotes)
	}

	if _, err := st.Ingest(agentjob.Spec{ID: "plan-old-9", Title: "Plan: Old", Instructions: "plan"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-old-9", agentjob.State{Status: agentjob.Failed, FinishedAt: "2025-05-01T00:00:00Z", Error: "model timed out"}); err != nil {
		t.Fatal(err)
	}
	old, err := loadPlanPage(st, s.planDir("plan-old-9"), "plan-old-9")
	if err != nil {
		t.Fatal(err)
	}
	if old.HasDesign || len(old.Cards) != 0 || len(old.Mockups) != 0 || old.Error != "model timed out" {
		t.Errorf("old plan = %+v", old)
	}
	if _, err := loadPlanPage(st, s.planDir("plan-nope-1"), "plan-nope-1"); err == nil {
		t.Error("unknown plan id returned no error")
	}
}

func TestPlanningPlanPage(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-a-1", Title: "Plan: Night shift", Instructions: "plan"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-a-1", agentjob.State{Status: agentjob.Done, FinishedAt: "2026-01-02T03:04:05Z"}); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("plan-a-1", "plan.md", []byte("## Goal\n\nBuild it.\n\n# Page: home\n\nMock-up: /x/mockup-home.html\n\nBig button.\n")); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("plan-a-1", "tasks.json", []byte(`{"epic":"","tasks":[{"id":"one","title":"First card","description":"Build the first thing.\n\nSteps:\n1. do a\n2. do b\n","files":["a.go"],"dependencies":[],"acceptance_check":"go test ./a/","size":"S","executor_model":"m"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "plan-a-1-t1", Title: "First card", Instructions: "build"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-a-1-t1", agentjob.State{Status: agentjob.Done, FinishedAt: "2026-01-02T04:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.planDir("plan-a-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.planDir("plan-a-1"), "mockup-home.html"), []byte("<h1>Home</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := planDo(t, s, http.MethodGet, "/planning/plans/plan-a-1", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("plan page: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Night shift", "Design", "First card", "do b", "go test ./a/", `src="/planning/plans/plan-a-1/mockups/home"`, `<iframe sandbox`, "Big button."} {
		if !strings.Contains(body, want) {
			t.Errorf("plan page missing %q", want)
		}
	}

	rec = planDo(t, s, http.MethodGet, "/planning/plans/plan-a-1/mockups/home", "", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<h1>Home</h1>") {
		t.Fatalf("mock-up page: %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:" {
		t.Errorf("mock-up CSP = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("mock-up nosniff = %q", got)
	}

	// Model-written card and design text must be escaped, never interpreted.
	if err := st.WriteFile("plan-a-1", "tasks.json", []byte(`{"epic":"","tasks":[{"id":"one","title":"Use <b>bold</b> and <script>alert(1)</script>","description":"Build it.","files":[],"dependencies":[],"acceptance_check":"go test ./a/","size":"S","executor_model":"m"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("plan-a-1", "plan.md", []byte("## Goal\n\nUse <script>alert(1)</script> now.\n")); err != nil {
		t.Fatal(err)
	}
	rec = planDo(t, s, http.MethodGet, "/planning/plans/plan-a-1", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("escaped plan page: %d %s", rec.Code, rec.Body.String())
	}
	body = rec.Body.String()
	if !strings.Contains(body, `&lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Error("escaped script text is missing")
	}
	if strings.Contains(body, `<script>alert(1)</script>`) {
		t.Error("raw script text was rendered")
	}

	if _, err := st.Ingest(agentjob.Spec{ID: "plan-old-9", Title: "Plan: Old", Instructions: "plan"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("plan-old-9", agentjob.State{Status: agentjob.Failed, FinishedAt: "2025-05-01T00:00:00Z", Error: "model timed out"}); err != nil {
		t.Fatal(err)
	}
	rec = planDo(t, s, http.MethodGet, "/planning/plans/plan-old-9", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("old plan page: %d %s", rec.Code, rec.Body.String())
	}
	body = rec.Body.String()
	for _, want := range []string{"No design document was saved for this plan.", "No task cards were saved for this plan.", "No mock-ups were saved for this plan.", "model timed out"} {
		if !strings.Contains(body, want) {
			t.Errorf("old plan page missing %q", want)
		}
	}

	for _, path := range []string{
		"/planning/plans/not-a-plan",
		"/planning/plans/plan-missing-1",
		"/planning/plans/plan-a-1/mockups/missing",
		"/planning/plans/plan-a-1/mockups/not_valid",
		"/planning/plans/not-a-plan/mockups/home",
	} {
		if rec := planDo(t, s, http.MethodGet, path, "", "", nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, rec.Code)
		}
	}
	member := &users.User{ID: "sam", Role: "member"}
	for _, path := range []string{"/planning/plans/plan-a-1", "/planning/plans/plan-a-1/mockups/home"} {
		if rec := planDo(t, s, http.MethodGet, path, "", "", member); rec.Code != http.StatusForbidden {
			t.Errorf("member %s: %d, want 403", path, rec.Code)
		}
	}
}

func TestPlanningPlanMockup(t *testing.T) {
	s := newTestServer(t)
	if err := os.MkdirAll(s.planDir("plan-a-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.planDir("plan-a-1"), "mockup-home.html"), []byte("<h1>Home</h1><script>alert(1)</script>"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := planDo(t, s, http.MethodGet, "/planning/plans/plan-a-1/mockups/home", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mock-up: %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:" {
		t.Errorf("Content-Security-Policy = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if !strings.Contains(rec.Body.String(), "<h1>Home</h1>") {
		t.Errorf("mock-up body missing home heading: %s", rec.Body.String())
	}

	for _, path := range []string{
		"/planning/plans/plan-a-1/mockups/nosuchpage",
		"/planning/plans/plan-a-1/mockups/UPPER",
		"/planning/plans/plan-a-1/mockups/a",
		"/planning/plans/plan-a-1/mockups/..%2F..%2Fplan",
		"/planning/plans/not-a-plan/mockups/home",
	} {
		rec := planDo(t, s, http.MethodGet, path, "", "", nil)
		if rec.Code == http.StatusOK {
			t.Errorf("%s: unexpectedly returned 200", path)
		}
		if strings.Contains(rec.Body.String(), "<h1>Home</h1>") {
			t.Errorf("%s: returned the protected mock-up body", path)
		}
	}

	sibling := filepath.Join(filepath.Dir(s.planDir("plan-a-1")), "mockup-other.html")
	if err := os.WriteFile(sibling, []byte("<h1>Home</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = planDo(t, s, http.MethodGet, "/planning/plans/plan-a-1/mockups/other", "", "", nil)
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "<h1>Home</h1>") {
		t.Errorf("sibling mock-up was served: %d %s", rec.Code, rec.Body.String())
	}

	member := &users.User{ID: "sam", Role: "member"}
	rec = planDo(t, s, http.MethodGet, "/planning/plans/plan-a-1/mockups/home", "", "", member)
	if rec.Code != http.StatusForbidden {
		t.Errorf("member: %d, want 403", rec.Code)
	}
}
