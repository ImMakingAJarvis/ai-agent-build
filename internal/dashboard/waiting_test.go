package dashboard

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// TestWaitingPageRenderErrorIsClean500 pins the buffered render: a
// template that fails mid-render must answer 500 with the error text,
// never a 200 with a truncated page (the superfluous-WriteHeader log
// line from /waiting, 2026-12-21).
func TestWaitingPageRenderErrorIsClean500(t *testing.T) {
	s := newTestServer(t)
	s.tmpl = template.Must(template.New("waiting.html").Parse("partial{{.Nope}}"))
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/waiting", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "partial") {
		t.Error("a partial render must not reach the client")
	}
}

func TestWaitReason(t *testing.T) {
	now := time.Now()
	j := agentjob.Job{Spec: agentjob.Spec{ID: "a"}}
	if got := waitReason(j, nil, now); !strings.Contains(got, "no reason recorded") {
		t.Fatalf("empty wait: %q", got)
	}
	j.WaitOn = []string{"b"}
	if got := waitReason(j, map[string]string{"b": "failed"}, now); !strings.Contains(got, "b (failed)") {
		t.Fatalf("want the blocker and its status, got %q", got)
	}
}

// A waiting row must say whether the wait ends on its own: a yield carries a
// deadline (invariant 2), a loopd park carries none, and a deadline that has
// passed with the job still waiting means the wake never came.
func TestWaitReasonDeadline(t *testing.T) {
	now := time.Now()
	past := now.Add(-2 * time.Hour - 4 * time.Minute)
	future := now.Add(119 * time.Minute)

	noDeadline := agentjob.Job{Spec: agentjob.Spec{ID: "a"}}
	if got := waitReason(noDeadline, nil, now); !strings.Contains(got, "no deadline") {
		t.Errorf("no deadline: %q", got)
	}

	due := agentjob.Job{Spec: agentjob.Spec{ID: "b", WaitUntil: &future}}
	if got := waitReason(due, nil, now); !strings.Contains(got, "due back in 1h 59m") {
		t.Errorf("future deadline: %q", got)
	}

	lapsed := agentjob.Job{Spec: agentjob.Spec{ID: "c", WaitUntil: &past}}
	got := waitReason(lapsed, nil, now)
	if !strings.Contains(got, "deadline passed 2h 4m ago") || !strings.Contains(got, "has not been woken") {
		t.Errorf("past deadline: %q", got)
	}
}

// The runtime's wait_reason is the only record of why a loopd-parked job is
// waiting; before this it rendered as "no reason recorded".
func TestWaitReasonRuntimeReason(t *testing.T) {
	now := time.Now()
	for reason, want := range map[string]string{
		agentjob.WaitOperation: "an operation from its last round",
		agentjob.WaitApproval:  "the owner's approval",
		agentjob.WaitModel:     "a suspended model",
		agentjob.WaitChild:     "a child job",
		agentjob.WaitUser:      "the owner's next message",
		"something-new":        "something-new",
	} {
		j := agentjob.Job{Spec: agentjob.Spec{ID: "a"}}
		j.WaitReason = reason
		if got := waitReason(j, nil, now); !strings.Contains(got, want) {
			t.Errorf("wait_reason %q: %q", reason, got)
		}
	}
}

func TestWaitingResolveRefusesFormPost(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest("POST", "/api/waiting/resolve", strings.NewReader("action=cancel"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.handleWaitingResolve(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", rec.Code)
	}
}

// The page renders and offers to requeue an idle loop claim.
func TestWaitingPageListsIdleClaim(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "idle-1", Title: "idle claim", Driver: agentjob.DriverLoop}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimLoop("idle-1", "r"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/waiting", nil))
	for _, want := range []string{"Claimed, not working (1)", `data-id="idle-1"`, "Requeue all", "0 of 1"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("page is missing %q", want)
		}
	}
}

// An open question renders at the top with its age and an answer box; the
// asking job is listed under it, not twice.
func TestWaitingPageShowsOpenQuestion(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "asker-1", Title: "needs a decision"}); err != nil {
		t.Fatal(err)
	}
	j, err := st.Get("asker-1")
	if err != nil {
		t.Fatal(err)
	}
	j.State.Status = agentjob.Running
	if err := st.SetStatus("asker-1", j.State); err != nil {
		t.Fatal(err)
	}
	q, err := st.Ask("asker-1", "Should I kill it or revive it?", "stage done")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/waiting", nil))
	body := rec.Body.String()
	for _, want := range []string{"Needs your reply (1)", q.ID, "Should I kill it or revive it?",
		`data-answer="` + q.ID + `"`, "asked "} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if n := strings.Count(body, `data-id="asker-1"`); n != 0 {
		t.Errorf("the asking job is listed in a section %d time(s); it belongs under the question", n)
	}
	if got := askedAgo(q.AskedAt); got == "" || !strings.HasSuffix(got, "ago") {
		t.Errorf("askedAgo(%q) = %q", q.AskedAt, got)
	}
	if got := askedAgo("not a time"); got != "just now" {
		t.Errorf("unreadable stamp: %q", got)
	}
}

// The page must tell the owner whether a wait ends on its own: a yielded job
// shows its deadline, a loopd park with none says so, and a deadline that has
// passed reads as a wake that never came.
func TestWaitingPageShowsDeadlines(t *testing.T) {
	s := newTestServer(t)
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "yielded-1", Title: "yielded with a deadline"}); err != nil {
		t.Fatal(err)
	}
	// Yield only parks a job that is running (invariant: only a round in
	// flight can yield), so put it there first.
	y, err := st.Get("yielded-1")
	if err != nil {
		t.Fatal(err)
	}
	y.State.Status = agentjob.Running
	if err := st.SetStatus("yielded-1", y.State); err != nil {
		t.Fatal(err)
	}
	dl := time.Now().Add(2 * time.Hour)
	if err := st.Yield("yielded-1", []string{"img1"}, dl, "waiting on the image"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "parked-1", Title: "loopd park", Driver: agentjob.DriverLoop}); err != nil {
		t.Fatal(err)
	}
	p, err := st.Get("parked-1")
	if err != nil {
		t.Fatal(err)
	}
	p.State.Status = agentjob.Waiting
	p.State.WaitReason = agentjob.WaitOperation
	if err := st.SetStatus("parked-1", p.State); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/waiting", nil))
	body := rec.Body.String()
	for _, want := range []string{`data-id="yielded-1"`, "waits for img1", "due back in",
		`data-id="parked-1"`, "an operation from its last round", "no deadline"} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
}
