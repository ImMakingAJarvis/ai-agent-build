package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/improve"
)

func newImprovementsServer(t *testing.T) (*Server, *improve.Store) {
	t.Helper()
	dir := t.TempDir()
	s := &Server{
		historyPath:  filepath.Join(dir, "jobs.jsonl"),
		improvements: initImprovements(dir),
	}
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatal(err)
	}
	s.tmpl = tmpl
	return s, s.improvements.store
}

func addProposal(t *testing.T, st *improve.Store, title string) improve.Proposal {
	t.Helper()
	p, err := st.Add(improve.Proposal{Title: title, Area: "dashboard", Why: "the why", Proposal: "the proposal text"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func postDecide(t *testing.T, s *Server, id string, approve bool, note string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(decideRequest{Approve: approve, By: "nathan", Note: note})
	req := httptest.NewRequest("POST", "/api/improvements/"+id+"/decide", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.improvements.handleImprovementDecide(s)(w, req)
	return w
}

func jobStore(t *testing.T, s *Server) *agentjob.Store {
	t.Helper()
	st, err := agentjob.Open(filepath.Dir(s.historyPath))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestImprovementsApproveSchedules: an approve records the decision and
// queues the planning job with the CLI's instructions, class and tags.
func TestImprovementsApproveSchedules(t *testing.T) {
	s, st := newImprovementsServer(t)
	p := addProposal(t, st, "faster queue")

	w := postDecide(t, s, p.ID, true, "go")
	if w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	var got improve.Proposal
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != improve.StatusScheduled || got.JobID != improve.JobID(p.ID) {
		t.Fatalf("proposal = %+v", got)
	}
	if got.DecidedBy != "nathan" || got.Note != "go" {
		t.Fatalf("decision fields = %+v", got)
	}

	j, err := jobStore(t, s).Get(improve.JobID(p.ID))
	if err != nil {
		t.Fatalf("planning job missing: %v", err)
	}
	if j.Status != agentjob.Ready {
		t.Fatalf("job status = %q", j.Status)
	}
	if j.Class != agentjob.ClassBuild || j.Driver != "local" || j.Source != "improve-approval" {
		t.Fatalf("job spec = class %q driver %q source %q", j.Class, j.Driver, j.Source)
	}
	if len(j.Tags) != 2 || j.Tags[0] != "improve" || j.Tags[1] != "plan" {
		t.Fatalf("job tags = %v", j.Tags)
	}
	if j.ReasoningEffort == "" {
		t.Fatal("job has no reasoning effort")
	}
	for _, want := range []string{p.ID, "the why", "the proposal text", "do not re-ask"} {
		if !strings.Contains(j.Instructions, want) {
			t.Fatalf("instructions missing %q", want)
		}
	}
}

// TestImprovementsRejectNoJob: a reject records the decision and queues
// nothing.
func TestImprovementsRejectNoJob(t *testing.T) {
	s, st := newImprovementsServer(t)
	p := addProposal(t, st, "drop it")

	w := postDecide(t, s, p.ID, false, "not now")
	if w.Code != http.StatusOK {
		t.Fatalf("reject: %d %s", w.Code, w.Body.String())
	}
	got, err := st.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != improve.StatusRejected || got.JobID != "" {
		t.Fatalf("proposal = %+v", got)
	}
	if _, err := jobStore(t, s).Get(improve.JobID(p.ID)); err == nil {
		t.Fatal("a rejected proposal scheduled a job")
	}
}

// TestImprovementsFirstDecisionWins: a second decision is refused.
func TestImprovementsFirstDecisionWins(t *testing.T) {
	s, st := newImprovementsServer(t)
	p := addProposal(t, st, "decided once")

	if w := postDecide(t, s, p.ID, false, ""); w.Code != http.StatusOK {
		t.Fatalf("first decide: %d", w.Code)
	}
	w := postDecide(t, s, p.ID, true, "late")
	if w.Code != http.StatusConflict {
		t.Fatalf("second decide: want 409, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestImprovementsDecideNotFound(t *testing.T) {
	s, _ := newImprovementsServer(t)
	w := postDecide(t, s, "imp-20260101-abcdef", true, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d (%s)", w.Code, w.Body.String())
	}
}

// TestImprovementsPageFiltering: the page lists proposals and the status
// filter shows only that status; the filter links carry per-status counts.
func TestImprovementsPageFiltering(t *testing.T) {
	s, st := newImprovementsServer(t)
	addProposal(t, st, "alpha")
	p2 := addProposal(t, st, "beta")
	p3 := addProposal(t, st, "gamma")
	if w := postDecide(t, s, p2.ID, false, ""); w.Code != http.StatusOK {
		t.Fatalf("reject beta: %d", w.Code)
	}
	if w := postDecide(t, s, p3.ID, true, ""); w.Code != http.StatusOK {
		t.Fatalf("approve gamma: %d", w.Code)
	}

	get := func(query string) string {
		w := httptest.NewRecorder()
		s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("page %q: %d %s", query, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	all := get("")
	if !strings.Contains(all, "alpha") || !strings.Contains(all, "beta") || !strings.Contains(all, "gamma") {
		t.Fatal("all view misses a proposal")
	}
	if !strings.Contains(all, "rejected") || !strings.Contains(all, "scheduled") {
		t.Fatal("all view misses decided state")
	}
	if !strings.Contains(all, `class="pill proposed"`) || !strings.Contains(all, `class="pill rejected"`) {
		t.Fatal("all view misses status pills")
	}

	proposed := get("?status=proposed")
	if !strings.Contains(proposed, "alpha") || strings.Contains(proposed, "beta") || strings.Contains(proposed, "gamma") {
		t.Fatal("proposed filter leaks other statuses")
	}
	rejected := get("?status=rejected")
	if !strings.Contains(rejected, "beta") || strings.Contains(rejected, "alpha") {
		t.Fatal("rejected filter wrong")
	}
	scheduled := get("?status=scheduled")
	if !strings.Contains(scheduled, "gamma") || !strings.Contains(scheduled, improve.JobID(p3.ID)) {
		t.Fatal("scheduled filter misses the job link")
	}

	w := httptest.NewRecorder()
	s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements?status=bogus", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad filter: want 400, got %d", w.Code)
	}
}

// TestImprovementsPageRenders: the standalone page carries the nav, the
// decision buttons and the viewer-local-timezone rendering hook.
func TestImprovementsPageRenders(t *testing.T) {
	s, st := newImprovementsServer(t)
	addProposal(t, st, "render me")

	w := httptest.NewRecorder()
	s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("page: %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"render me",
		"/api/improvements/",
		"btn-approve",
		"btn-reject",
		"toLocaleString",
		`href="/"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// Times render in the viewer's local timezone: the UTC value only
	// reaches the page inside data-ts attributes for the .ts script hook.
	if !strings.Contains(body, `class="ts" data-ts="`) || !strings.Contains(body, "toLocaleString") {
		t.Fatal("page lacks the viewer-local time hook")
	}
}
