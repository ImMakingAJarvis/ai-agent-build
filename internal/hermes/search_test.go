package hermes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestLookupPrefersBrave pins the chain the Discord chat path now depends
// on: with a key configured, a lookup goes to Brave and its formatted
// results come back, so a "what happened today" question is answered from
// real results in the round instead of becoming a queued job.
func TestLookupPrefersBrave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Subscription-Token"); got != "test-key" {
			t.Errorf("subscription token = %q, want test-key", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"web":{"results":[
			{"title":"Launch today","url":"https://example.com/launch","description":"A <strong>test</strong> flight.","age":"2h"}
		]}}`))
	}))
	defer srv.Close()

	old := braveSearchURL
	braveSearchURL = srv.URL
	defer func() { braveSearchURL = old }()

	t.Setenv("BRAVE_API_KEY", "test-key")

	got, err := Lookup(context.Background(), "spacex news")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if !strings.Contains(got, "[Launch today](https://example.com/launch)") {
		t.Errorf("Lookup = %q, want the Brave result", got)
	}
	if strings.Contains(got, "<strong>") {
		t.Errorf("highlight tags should be stripped, got %q", got)
	}
}

// TestRunWebSearchNeedsQuery keeps the action's contract after the chain
// moved into Lookup: no query is an error, not a silent empty answer.
func TestRunWebSearchNeedsQuery(t *testing.T) {
	if _, err := runWebSearch(context.Background(), map[string]string{}); err == nil {
		t.Fatal("want an error for a missing query")
	}
}