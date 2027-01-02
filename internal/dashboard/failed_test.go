package dashboard

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// seedFailed ingests a job, writes a state for it and optionally an
// output.txt tail, the way the runner leaves a finished round behind.
func seedFailed(t *testing.T, s *Server, id, status, errMsg, finishedAt, output string) {
	t.Helper()
	st := jobStore(t, s)
	if _, err := st.Ingest(agentjob.Spec{ID: id, Title: id, Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	state := agentjob.State{Status: status, Error: errMsg, FinishedAt: finishedAt, Model: "jarvis-brain"}
	if err := st.SetStatus(id, state); err != nil {
		t.Fatal(err)
	}
	if output != "" {
		if err := st.WriteFile(id, "output.txt", []byte(output)); err != nil {
			t.Fatal(err)
		}
	}
}

func failedPageBody(t *testing.T, s *Server) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.handleFailedPage(w, httptest.NewRequest("GET", "/failed", nil))
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestFailedPageEmpty(t *testing.T) {
	s, _ := newImprovementsServer(t)
	body := failedPageBody(t, s)
	for _, want := range []string{"No failed jobs", "Failed jobs", `href="/failed"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// TestFailedPageShowsTail: the point of the page — a round that only
// recorded "exit status 1" still shows what it was doing when it died.
func TestFailedPageShowsTail(t *testing.T) {
	s, _ := newImprovementsServer(t)
	seedFailed(t, s, "job-bare", agentjob.Failed, "exit status 1",
		"2026-12-14T01:00:00Z", "[claude-code:unrecognized_model]\nAPI Error: Connection refused\n")
	seedFailed(t, s, "job-good", agentjob.Done, "", "2026-12-14T01:00:00Z", "all good")

	body := failedPageBody(t, s)
	for _, want := range []string{
		"job-bare", "exit status 1", "API Error: Connection refused",
		`href="/jobs/job-bare"`, "1 carry only an exit status",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "job-good") {
		t.Errorf("a done job is listed on the failed page")
	}
}

// TestFailedPageBareCountCoversHiddenRows: the bare tally counts the whole
// store, not only the rows rendered — the 103rd failure is still a failure.
func TestFailedPageBareCountCoversHiddenRows(t *testing.T) {
	s, _ := newImprovementsServer(t)
	// More failures than the page renders, so the cap bites.
	for i := 0; i < failedShown+2; i++ {
		seedFailed(t, s, "bulk-"+strconv.Itoa(i), agentjob.Failed, "exit status 1",
			time.Now().UTC().Add(-time.Duration(i)*time.Minute).Format(time.RFC3339), "")
	}
	page := s.failedPage(httptest.NewRequest("GET", "/failed", nil))
	if page.Total != failedShown+2 {
		t.Fatalf("Total = %d, want %d", page.Total, failedShown+2)
	}
	if page.Shown != failedShown {
		t.Fatalf("Shown = %d, want %d", page.Shown, failedShown)
	}
	if page.Bare != page.Total {
		t.Fatalf("Bare = %d, want %d", page.Bare, page.Total)
	}
}

// TestFailedPageNewestFirst: triage reads top-down, so the newest failure
// leads and a job that never ran a round sinks to the bottom.
func TestFailedPageNewestFirst(t *testing.T) {
	s, _ := newImprovementsServer(t)
	seedFailed(t, s, "job-old", agentjob.Failed, "exit status 1", "2026-01-01T00:00:00Z", "")
	seedFailed(t, s, "job-new", agentjob.Failed, "exit status 1", "2026-12-01T00:00:00Z", "")
	seedFailed(t, s, "job-never", agentjob.Failed, "exit status 1", "", "")

	page := s.failedPage(httptest.NewRequest("GET", "/failed", nil))
	var order []string
	for _, row := range page.Rows {
		order = append(order, row.ID)
	}
	want := []string{"job-new", "job-old", "job-never"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

// TestFailedTailFallsBackToSummary: jobs recorded before output.txt existed
// keep their evidence in state.json's summary — read that instead.
func TestFailedTailFallsBackToSummary(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	if _, err := st.Ingest(agentjob.Spec{ID: "job-legacy", Title: "job-legacy", Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("job-legacy", agentjob.State{
		Status: agentjob.Failed, Error: "exit status 1", Summary: "Prompt is too long",
	}); err != nil {
		t.Fatal(err)
	}
	page := s.failedPage(httptest.NewRequest("GET", "/failed", nil))
	if len(page.Rows) != 1 || page.Rows[0].Tail != "Prompt is too long" || !page.Rows[0].HasTail {
		t.Fatalf("rows = %+v", page.Rows)
	}
}

func TestTailLinesKeepsLastLinesWithinBounds(t *testing.T) {
	var b strings.Builder
	for i := 0; i < failedTailLines+20; i++ {
		b.WriteString("line\n")
	}
	got := tailLines([]byte(b.String()))
	if n := len(strings.Split(got, "\n")); n != failedTailLines {
		t.Fatalf("kept %d lines, want %d:\n%s", n, failedTailLines, got)
	}
	if !strings.HasSuffix(got, "line") {
		t.Errorf("tail does not end with the last line: %q", got)
	}
	// A long single line is cut, not returned whole.
	long := tailLines([]byte(strings.Repeat("x", failedTailBytes*3)))
	if len(long) != failedTailBytes {
		t.Fatalf("long tail = %d bytes, want %d", len(long), failedTailBytes)
	}
	if tailLines(nil) != "" {
		t.Errorf("empty input produced a tail")
	}
}

// TestFailedCauseBreakdown: 117 failures read as a handful of causes.
// The biggest group leads, a cause seen once sits below it, and causes
// past the cap are counted on one line instead of dropped silently.
// TestFailedPageRecentTally: the first question about a hundred failures
// is whether the loop is still failing, so the page answers it with the
// last 24 h and 7 days.
func TestFailedPageRecentTally(t *testing.T) {
	s, _ := newImprovementsServer(t)
	now := time.Now()
	seedFailed(t, s, "r-now", agentjob.Failed, "exit status 1", now.Add(-2*time.Hour).Format(time.RFC3339), "")
	seedFailed(t, s, "r-week", agentjob.Failed, "exit status 1", now.Add(-3*24*time.Hour).Format(time.RFC3339), "")
	seedFailed(t, s, "r-old", agentjob.Failed, "exit status 1", now.Add(-90*24*time.Hour).Format(time.RFC3339), "")
	seedFailed(t, s, "r-never", agentjob.Failed, "exit status 1", "", "")

	page := s.failedPage(httptest.NewRequest("GET", "/failed", nil))
	if page.Recent24 != 1 || page.Recent7 != 2 {
		t.Fatalf("recent = %d/24h %d/7d, want 1/2", page.Recent24, page.Recent7)
	}
	if body := failedPageBody(t, s); !strings.Contains(body, "1</strong> failed in the last 24 h") {
		t.Errorf("page does not state the 24 h count")
	}
}

// TestFailedPageLabelsUntitledSideTask: a side-task that failed has no title
// of its own (spawn_task writes ""), so the row names the parent whose tool
// call it was fixing rather than printing a blank line under the id.
func TestFailedPageLabelsUntitledSideTask(t *testing.T) {
	s, _ := newImprovementsServer(t)
	st := jobStore(t, s)
	if _, err := st.Ingest(agentjob.Spec{ID: "fix-parent", Title: "the job that broke",
		Instructions: "x", Owner: agentjob.DefaultOwner}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "fix-child", Instructions: "Fix side-task.",
		ParentID: "fix-parent", Owner: agentjob.DefaultOwner}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("fix-child", agentjob.State{Status: agentjob.Failed,
		Error: "exit status 1", FinishedAt: "2026-12-21T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}

	body := failedPageBody(t, s)
	for _, want := range []string{"fix-child", "side-task of the job that broke"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestFailedPageNormalisesLoopbackTailAndEscapes(t *testing.T) {
	s, _ := newImprovementsServer(t)
	seedFailed(t, s, "job-engine", agentjob.Failed,
		"exit status 1: <b>localhost:11434</b> & failure",
		"2026-12-14T01:00:00Z",
		"API Error: http://127.0.0.1:11434/v1\n<tail><script>alert(1)</script>")

	body := failedPageBody(t, s)
	for _, raw := range []string{"localhost", "127.0.0.1"} {
		if strings.Contains(body, raw) {
			t.Errorf("page still renders raw loopback address %q:\n%s", raw, body)
		}
	}
	for _, want := range []string{
		"historical loopback engine endpoint (port 11434)",
		"&lt;b&gt;historical loopback engine endpoint (port 11434)&lt;/b&gt; &amp; failure",
		"&lt;tail&gt;&lt;script&gt;alert(1)&lt;/script&gt;",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing escaped/normalised text %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Errorf("recorded markup was rendered as HTML")
	}
}
