package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

func errorsPageBody(t *testing.T, s *Server) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.handleErrorsPage(w, httptest.NewRequest("GET", "/errors", nil))
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestErrorsPageEmpty(t *testing.T) {
	s, _ := newImprovementsServer(t)
	body := errorsPageBody(t, s)
	for _, want := range []string{"No open error reports", "Nothing resolved yet", `href="/errors"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestErrorsPageOpenAndResolved(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	for _, id := range []string{"job-a", "job-b"} {
		if _, err := st.Ingest(agentjob.Spec{ID: id, Title: id, Instructions: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	set := settings.Default()
	fixA, _, err := errq.Submit(st, set, errq.Report{SourceJob: "job-a", Source: "worker", Error: "HTTP 401 unauthorized"})
	if err != nil {
		t.Fatal(err)
	}
	fixB, _, err := errq.Submit(st, set, errq.Report{SourceJob: "job-b", Source: "worker", Error: "disk full"})
	if err != nil {
		t.Fatal(err)
	}
	body := errorsPageBody(t, s)
	for _, want := range []string{"Open (2)", fixA, fixB, "HTTP 401 unauthorized", `href="/jobs/job-a"`, "data-at="} {
		if !strings.Contains(body, want) {
			t.Errorf("open page missing %q", want)
		}
	}
	if err := st.SetStatus(fixA, agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if err := errq.Resolve(st, fixA); err != nil {
		t.Fatal(err)
	}
	body = errorsPageBody(t, s)
	if !strings.Contains(body, "Open (1)") || !strings.Contains(body, `id="resolved"`) || !strings.Contains(body, "resumed") {
		t.Errorf("resolved page wrong:\n%s", body)
	}
}
