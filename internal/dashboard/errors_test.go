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

// The fix job's summary is the tail of a round's output; rendered inline it
// made every row a ~1.4 KB run-on paragraph (improve job
// errors-page-verify, 2026-12-20). It belongs in a collapsed block.
func TestErrorsPageFixSummaryCollapsed(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	if _, err := st.Ingest(agentjob.Spec{ID: "job-a", Title: "job-a", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	fix, _, err := errq.Submit(st, settings.Default(), errq.Report{SourceJob: "job-a", Source: "worker", Error: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	notes := "first line\n\n- **Root cause:** the broker race"
	if err := st.SetStatus(fix, agentjob.State{Status: agentjob.Done, Summary: notes}); err != nil {
		t.Fatal(err)
	}
	if err := errq.Resolve(st, fix); err != nil {
		t.Fatal(err)
	}
	body := errorsPageBody(t, s)
	if !strings.Contains(body, `<details class="fixnotes">`) || !strings.Contains(body, notes) {
		t.Errorf("fix summary not in a collapsed details block:\n%s", body)
	}
	if strings.Contains(body, `<span class="sub">`) {
		t.Errorf("fix summary still rendered inline:\n%s", body)
	}
}

func TestErrorsPageQuotaBanner(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	for _, id := range []string{"job-a", "job-b"} {
		if _, err := st.Ingest(agentjob.Spec{ID: id, Title: id, Instructions: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	set := settings.Default()
	// One line, as the real report was: the fix job's title keeps only the
	// error's first line, so the reset date must be on it.
	quotaErr := "exit status 1: API Error: 400 You have reached your specified API usage limits. You will regain access on 2027-01-01 at 00:00 UTC"
	if _, _, err := errq.Submit(st, set, errq.Report{SourceJob: "job-a", Source: "agent-round", Error: quotaErr}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := errq.Submit(st, set, errq.Report{SourceJob: "job-b", Source: "agent-round", Error: "HTTP 401 unauthorized"}); err != nil {
		t.Fatal(err)
	}
	body := errorsPageBody(t, s)
	for _, want := range []string{`id="quota-banner"`, "Cloud driver out of quota", "2027-01-01", `class="pill quota"`} {
		if !strings.Contains(body, want) {
			t.Errorf("quota banner missing %q", want)
		}
	}
	// The banner counts only quota reports, not the 401.
	if !strings.Contains(body, "1 error report matches") {
		t.Errorf("banner count wrong (want 1, singular):\n%s", body)
	}
}

func TestErrorsPageNoQuotaBanner(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	if _, err := st.Ingest(agentjob.Spec{ID: "job-a", Title: "job-a", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := errq.Submit(st, settings.Default(), errq.Report{SourceJob: "job-a", Source: "worker", Error: "HTTP 429 too many requests"}); err != nil {
		t.Fatal(err)
	}
	body := errorsPageBody(t, s)
	if strings.Contains(body, "quota-banner") {
		t.Errorf("banner shown without a quota failure:\n%s", body)
	}
}

func TestErrorsPageNormalisesLoopbackErrorTextAndEscapes(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	if _, err := st.Ingest(agentjob.Spec{ID: "job-a", Title: "job-a", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	fix, _, err := errq.Submit(st, settings.Default(), errq.Report{
		SourceJob: "job-a", Source: "worker",
		Error: "API Error: http://localhost:11434/v1 <b>boom</b> & more",
	})
	if err != nil {
		t.Fatal(err)
	}
	notes := "fix 127.0.0.1:11434 <script>alert(1)</script>"
	if err := st.SetStatus(fix, agentjob.State{Status: agentjob.Done, Summary: notes}); err != nil {
		t.Fatal(err)
	}
	if err := errq.Resolve(st, fix); err != nil {
		t.Fatal(err)
	}
	body := errorsPageBody(t, s)
	for _, raw := range []string{"localhost", "127.0.0.1"} {
		if strings.Contains(body, raw) {
			t.Errorf("page still renders raw loopback address %q:\n%s", raw, body)
		}
	}
	for _, want := range []string{
		"historical loopback engine endpoint (port 11434)",
		"&lt;b&gt;boom&lt;/b&gt; &amp; more",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing escaped/normalised text %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Errorf("recorded markup was rendered as HTML")
	}
}
