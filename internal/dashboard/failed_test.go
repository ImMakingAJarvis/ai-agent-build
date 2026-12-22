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
func TestFailedCauseBreakdown(t *testing.T) {
	s, _ := newImprovementsServer(t)
	seedFailed(t, s, "c-bare-1", agentjob.Failed, "exit status 1", "2026-12-20T01:00:00Z", "")
	seedFailed(t, s, "c-bare-2", agentjob.Failed, "exit status 1", "2026-12-20T02:00:00Z", "")
	seedFailed(t, s, "c-bare-3", agentjob.Failed, "exit status 1", "2026-12-19T02:00:00Z", "")
	seedFailed(t, s, "c-budget", agentjob.Failed, "budget: tick or token limit reached", "2026-12-18T02:00:00Z", "")
	seedFailed(t, s, "c-quiet", agentjob.Failed, "", "2026-12-17T02:00:00Z", "")
	// Seven more distinct one-off causes, so the cap bites.
	for i := 0; i < 7; i++ {
		seedFailed(t, s, "c-one-"+strconv.Itoa(i), agentjob.Failed,
			"one-off cause "+strconv.Itoa(i), "2026-12-16T02:00:00Z", "")
	}
	page := s.failedPage(httptest.NewRequest("GET", "/failed", nil))
	if len(page.Causes) != failedCauseShown {
		t.Fatalf("causes = %d rows, want %d: %+v", len(page.Causes), failedCauseShown, page.Causes)
	}
	if page.Causes[0].Cause != "exit status 1" || page.Causes[0].Count != 3 {
		t.Fatalf("top cause = %+v, want exit status 1 ×3", page.Causes[0])
	}
	if page.Causes[0].Newest != "2026-12-20T02:00:00Z" {
		t.Errorf("newest in the top group = %q", page.Causes[0].Newest)
	}
	// 10 distinct causes in the seed, 6 shown: the other four are the
	// one-offs that tie on count and lose on the newest-finished tiebreak.
	if page.MoreCauses != 4 || page.MoreJobs != 4 {
		t.Fatalf("overflow = %d causes / %d jobs, want 4 / 4", page.MoreCauses, page.MoreJobs)
	}
	body := failedPageBody(t, s)
	for _, want := range []string{
		"What is failing", "no error recorded", "4 smaller causes (4 jobs) not listed",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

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

func TestFailedCauseTrimsToTheNamingLine(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", noErrorCause},
		{"   ", noErrorCause},
		{"exit status 1", "exit status 1"},
		{"model gave 3 unusable replies\nand more", "model gave 3 unusable replies"},
		{"connect  to\tthe   broker", "connect to the broker"},
	} {
		if got := failedCause(tc.in); got != tc.want {
			t.Errorf("failedCause(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// The cap cuts on a rune boundary, not through one.
	long := failedCause(strings.Repeat("é", failedCauseLen*2))
	if n := len([]rune(long)); n != failedCauseLen {
		t.Fatalf("long cause = %d runes, want %d", n, failedCauseLen)
	}
	if !strings.HasSuffix(long, "…") {
		t.Errorf("long cause is not marked as cut: %q", long)
	}
}
