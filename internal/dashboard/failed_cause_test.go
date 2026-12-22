package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestFailedCauseOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  string
		tail string
		want string
	}{
		{"cloud quota", "exit status 1", "API Error: 400 You have reached your specified API usage limits.", "cloud-quota"},
		{"quota in the error wins", "model qwen4 not in registry", "API Error: 400 API usage limits", "model-registry"},
		{"budget", "budget: tick or token limit reached", "", "budget"},
		{"harness noop", "model gave 3 unusable replies in a row", "", "harness-noop"},
		{"harness no changes", "commit: harness made no changes", "", "harness-noop"},
		{"context thrash", "exit status 1", "Autocompact is thrashing: the context refilled to the limit", "context-thrash"},
		{"prompt too long", "exit status 1", "Prompt is too long", "prompt-too-long"},
		{"context size", "exit status 1", "exceeds the available context size (32768", "prompt-too-long"},
		{"engine down", "exit status 1", "API Error: Connection refused — a firewall or proxy", "engine-unreachable"},
		{"vision", "exit status 1", "API Error: 500 image input is not supported", "vision-unsupported"},
		{"auth", "Invalid API key · Fix external API key", "", "auth"},
		{"401", "plan step: /v1/chat/completions returned 401", "", "auth"},
		{"broker", "exit status 1", "connect to broker: RABBITMQ_URL is not set", "broker-config"},
		{"swap window", "photo round ended but no delivery marker", "", "swap-window"},
		{"timeout", "error fix timed out after 120 min", "", "timeout"},
		{"interrupted", "exit status 143", "", "interrupted"},
		{"nothing recorded", "", "", "no-error"},
		{"bare exit and no tail", "exit status 1", "", "other"},
		{"unknown failure", "exit status 1", "some brand new thing broke", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := failedCauseOf(tc.err, tc.tail).ID; got != tc.want {
				t.Errorf("failedCauseOf(%q, %q) = %q, want %q", tc.err, tc.tail, got, tc.want)
			}
		})
	}
}

// TestFailedCauseOfEveryCauseHasAnAction: the pill is only useful if it says
// what to do about it; an empty action would render a blank cell.
func TestFailedCauseOfEveryCauseHasAnAction(t *testing.T) {
	for _, c := range failedCauses {
		if c.ID == "" || c.Label == "" || c.Action == "" {
			t.Errorf("cause %+v is missing an id, label or action", c)
		}
	}
}

// TestFailedPageCauses: the summary bar groups the pile, and each bucket links
// back to a filtered view.
func TestFailedPageCauses(t *testing.T) {
	s, _ := newImprovementsServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	seedFailed(t, s, "f-quota-1", agentjob.Failed, "exit status 1",
		now.Add(-2*time.Hour).Format(time.RFC3339), "API Error: 400 API usage limits")
	seedFailed(t, s, "f-quota-2", agentjob.Failed, "exit status 1",
		now.Add(-40*24*time.Hour).Format(time.RFC3339), "API Error: 400 API usage limits")
	seedFailed(t, s, "f-bud", agentjob.Failed, "budget: tick or token limit reached",
		now.Add(-3*time.Hour).Format(time.RFC3339), "")

	page := s.failedPage(httptest.NewRequest("GET", "/failed", nil))
	if page.Total != 3 {
		t.Fatalf("Total = %d, want 3", page.Total)
	}
	if len(page.Causes) != 2 {
		t.Fatalf("Causes = %+v, want 2 buckets", page.Causes)
	}
	if page.Causes[0].ID != "cloud-quota" || page.Causes[0].N != 2 {
		t.Errorf("first bucket = %+v, want cloud-quota x2", page.Causes[0])
	}
	if page.Stale != 1 {
		t.Errorf("Stale = %d, want 1 (the 40-day-old failure)", page.Stale)
	}
	body := failedPageBody(t, s)
	for _, want := range []string{
		`href="/failed?cause=cloud-quota"`, "Cloud API quota", "Budget exhausted",
		"1 are older than 30 days", "5w ago",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

// TestFailedPageCauseFilter: ?cause= narrows the table and the page says how
// many matched, so a filter that hits nothing is not a blank table.
func TestFailedPageCauseFilter(t *testing.T) {
	s, _ := newImprovementsServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	seedFailed(t, s, "f-quota", agentjob.Failed, "exit status 1",
		now.Format(time.RFC3339), "API Error: 400 API usage limits")
	seedFailed(t, s, "f-bud", agentjob.Failed, "budget: tick or token limit reached",
		now.Format(time.RFC3339), "")

	req := httptest.NewRequest("GET", "/failed?cause=budget", nil)
	page := s.failedPage(req)
	if page.Filter != "budget" || page.Matched != 1 || len(page.Rows) != 1 {
		t.Fatalf("filtered page = filter %q matched %d rows %d", page.Filter, page.Matched, len(page.Rows))
	}
	if page.Rows[0].ID != "f-bud" {
		t.Errorf("filtered row = %q, want f-bud", page.Rows[0].ID)
	}

	req = httptest.NewRequest("GET", "/failed?cause=engine-unreachable", nil)
	page = s.failedPage(req)
	if page.Matched != 0 || len(page.Rows) != 0 {
		t.Fatalf("empty filter matched %d", page.Matched)
	}
	body := failedPageBodyFiltered(t, s, "cause=engine-unreachable")
	if !strings.Contains(body, "No failure in the store is categorised") {
		t.Errorf("empty filter has no explanation:\n%s", body)
	}
}

func failedPageBodyFiltered(t *testing.T, s *Server, query string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.handleFailedPage(w, httptest.NewRequest("GET", "/failed?"+query, nil))
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestFailedAge(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		finished string
		want     string
	}{
		{"", ""},
		{"not a time", ""},
		{"2026-12-21T11:30:00Z", "30m"},
		{"2026-12-21T06:00:00Z", "6h"},
		{"2026-12-18T12:00:00Z", "3d"},
		{"2026-11-09T12:00:00Z", "6w"},
		{"2026-07-01T12:00:00Z", "5mo"},
		{"2027-01-01T12:00:00Z", ""}, // in the future
	} {
		if got := failedAge(tc.finished, now); got != tc.want {
			t.Errorf("failedAge(%q) = %q, want %q", tc.finished, got, tc.want)
		}
	}
}

func TestAgeOrdering(t *testing.T) {
	if !older("6w", "3d") || older("3d", "6w") || older("", "3d") {
		t.Error("older() does not order ages by size")
	}
	// A bucket whose age is unknown takes any known age: that is how the
	// "oldest" column survives a job with no FinishedAt.
	if !older("3d", "") {
		t.Error("older(x, \"\") = false, want true")
	}
}