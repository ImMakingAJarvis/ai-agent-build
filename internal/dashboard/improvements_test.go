package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// ageProposal rewrites a proposal's created_at to make it look d old —
// Store.Add stamps now, and the stale signal keys off created_at.
func ageProposal(t *testing.T, st *improve.Store, p improve.Proposal, d time.Duration) {
	t.Helper()
	path := filepath.Join(st.Dir, p.ID+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["created_at"] = time.Now().Add(-d).UTC().Format(time.RFC3339)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestImprovementsBodiesCollapsed: the pile is the page's weight problem —
// 137 cards carrying ~600 KB of HTML, 77% of it the why/proposal bodies.
// Those bodies ship as closed <details> so the browser lays out titles, not
// the full text; the markup and the expand-all control have to be there.
func TestImprovementsBodiesCollapsed(t *testing.T) {
	s, st := newImprovementsServer(t)
	addProposal(t, st, "collapsed body")

	w := httptest.NewRecorder()
	s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements", nil))
	body := w.Body.String()

	if n := strings.Count(body, "<details class=\"block\">"); n != 2 {
		t.Errorf("expected 2 collapsed blocks (why + proposal), got %d", n)
	}
	if strings.Contains(body, "<details class=\"block\" open") {
		t.Error("a block ships open; the point is that they start collapsed")
	}
	for _, want := range []string{"the why", "the proposal text", `id="toggle-bodies"`} {
		if !strings.Contains(body, want) {
			t.Errorf("collapsed body lost %q", want)
		}
	}
}

// TestImprovementsTimestampsAreRFC3339: data-ts feeds new Date(), which is
// only guaranteed to parse ISO-8601. Go's Time.String() is not, and strict
// engines rendered "Invalid Date" on the card.
func TestImprovementsTimestampsAreRFC3339(t *testing.T) {
	s, st := newImprovementsServer(t)
	p := addProposal(t, st, "dated")

	w := httptest.NewRecorder()
	s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements", nil))
	body := w.Body.String()

	if strings.Contains(body, "+0000 UTC") {
		t.Error("a raw Go Time.String() reached data-ts")
	}
	_, err := time.Parse(time.RFC3339, p.CreatedAt.UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	// Every data-ts on the page must be a bare RFC3339 stamp (or empty).
	for _, m := range strings.Split(body, `data-ts="`)[1:] {
		v := m[:strings.Index(m, `"`)]
		if v == "" {
			continue // no last decision yet
		}
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			t.Errorf("data-ts %q is not RFC3339: %v", v, err)
		}
	}
}

// TestImprovementsPileAge: the page shows how old the undecided pile is —
// a banner with the pending count and the oldest wait, a per-card age that
// goes stale past staleAge, and the last decision once anything is decided.
// A pile of proposals with no dates on it is what made the 2026-12-14 pile
// unreadable (docs/improve-pile-triage-2026-12-14.md).
func TestImprovementsPileAge(t *testing.T) {
	s, st := newImprovementsServer(t)
	old := addProposal(t, st, "old proposal")
	fresh := addProposal(t, st, "fresh proposal")
	ageProposal(t, st, old, 72*time.Hour)
	ageProposal(t, st, fresh, time.Hour)

	get := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("page: %d", w.Code)
		}
		return w.Body.String()
	}

	body := get()
	for _, want := range []string{
		"2</strong> proposals waiting on a decision",
		"oldest <strong>3d</strong>",
		"nothing decided yet",
		"(3d waiting)",
		"(1h waiting)",
		// The banner names the stale count, not just the pending one —
		// one of the two proposals is past 48h.
		"1</strong> stale (&gt;48h)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// The stale class only lands on the aged undecided proposal.
	if !strings.Contains(body, `class="age stale">(3d waiting)`) {
		t.Error("the 72h-old proposal is not flagged stale")
	}
	if strings.Contains(body, `class="age stale">(1h waiting)`) {
		t.Error("a 1h-old proposal should not be stale")
	}

	if w := postDecide(t, s, fresh.ID, false, "not now"); w.Code != http.StatusOK {
		t.Fatalf("reject fresh: %d", w.Code)
	}
	body = get()
	if strings.Contains(body, "nothing decided yet") {
		t.Error("a decided pile still says nothing decided yet")
	}
	if !strings.Contains(body, "last decision") {
		t.Error("page lacks the last-decision marker")
	}
	if !strings.Contains(body, "1</strong> proposal waiting on a decision") {
		t.Error("pending count did not drop after the decision")
	}
	if strings.Contains(body, "(1h waiting)") {
		t.Error("a decided proposal should not carry a waiting age")
	}
}

// TestImprovementsStaleFilter: ?stale=1 narrows the list to the undecided
// proposals past staleAge, the filter chip carries the count, and the
// banner's stale link is the view's entry point. The premise-stale case
// (imp-20261212-50f30f reading urgent nine days after its loopd/voice
// premises stopped being true) is what the count-and-view exist for: the
// owner sees how much of the pile is aged and reviews it in one pass.
func TestImprovementsStaleFilter(t *testing.T) {
	s, st := newImprovementsServer(t)
	old := addProposal(t, st, "aged proposal")
	fresh := addProposal(t, st, "young proposal")
	decided := addProposal(t, st, "decided proposal")
	ageProposal(t, st, old, 72*time.Hour)
	ageProposal(t, st, fresh, time.Hour)
	if w := postDecide(t, s, decided.ID, false, ""); w.Code != http.StatusOK {
		t.Fatalf("reject: %d", w.Code)
	}
	// A decided proposal is never stale even when old.
	ageProposal(t, st, decided, 96*time.Hour)

	get := func(query string) string {
		w := httptest.NewRecorder()
		s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("page %q: %d %s", query, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	// The chip names the count and the view is reachable from it.
	all := get("")
	if !strings.Contains(all, `href="/improvements?status=proposed&stale=1"`) {
		t.Fatal("page lacks the stale view link")
	}
	if !strings.Contains(all, ">stale (1)</a>") {
		t.Fatal("filter chip misses the stale count")
	}

	stale := get("?status=proposed&stale=1")
	if !strings.Contains(stale, "aged proposal") {
		t.Error("stale view drops the aged proposal")
	}
	if strings.Contains(stale, "young proposal") || strings.Contains(stale, "decided proposal") {
		t.Error("stale view leaks a non-stale proposal")
	}
	if !strings.Contains(stale, `class="filters"` ) || !strings.Contains(stale, `stale (1)</a>`) {
		t.Error("stale view lacks the filter row")
	}
	// The stale chip is the active one in this view.
	if !strings.Contains(stale, `class="active">stale (1)`) {
		t.Error("stale chip not active in the stale view")
	}

	// stale=1 without a status filter narrows the same way.
	if body := get("?stale=1"); !strings.Contains(body, "aged proposal") || strings.Contains(body, "young proposal") {
		t.Error("?stale=1 alone does not narrow to the stale pile")
	}

	// Any other value of the param is ignored, not an error.
	if w := httptest.NewRecorder(); func() int {
		s.improvements.handleImprovementsPage(s)(w, httptest.NewRequest("GET", "/improvements?stale=yes", nil))
		return w.Code
	}() != http.StatusOK {
		t.Error("?stale=yes should be ignored, not rejected")
	}
}
