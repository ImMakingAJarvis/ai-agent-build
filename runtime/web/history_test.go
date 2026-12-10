// history_test.go covers the History page and the Client's History read
// (card m9-6g). It also carries the History methods of the test stubs
// defined in the other test files of this package: the Client interface
// grew with this card, and those files are not on the card's list, so
// the compatibility methods live here — a method on a package-local type
// may be defined in any file of the package (the same pattern card
// m9-6e used for Connections).
package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The stubs' History methods: none of them reads the finished-jobs
// feed, so they answer the empty History. fakeClient, overviewClient,
// waitingClient, queueClient and connsClient have value receivers;
// actionClient and taskClient are always used through a pointer.
func (fakeClient) History(context.Context, int) (History, error) { return History{}, nil }
func (overviewClient) History(context.Context, int) (History, error) {
	return History{}, nil
}
func (waitingClient) History(context.Context, int) (History, error) { return History{}, nil }
func (queueClient) History(context.Context, int) (History, error) {
	return History{}, nil
}
func (connsClient) History(context.Context, int) (History, error) { return History{}, nil }
func (c *actionClient) History(context.Context, int) (History, error) {
	return History{}, nil
}
func (c *taskClient) History(context.Context, int) (History, error) { return History{}, nil }

// historyClient is a Client whose History answer the test controls, and
// which records the limit each call carried.
type historyClient struct {
	h      History
	err    error
	limits []int
}

func (c *historyClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (c *historyClient) Waiting(context.Context) (Waiting, error)   { return Waiting{}, nil }
func (c *historyClient) Events(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (c *historyClient) Queue(context.Context) (Queue, error)           { return Queue{}, nil }
func (c *historyClient) Order(context.Context, []string) error          { return nil }
func (c *historyClient) Hold(context.Context, string, string) error     { return nil }
func (c *historyClient) Release(context.Context, string) error          { return nil }
func (c *historyClient) SetClass(context.Context, string, string) error { return nil }
func (c *historyClient) Connections(context.Context) (Conns, error)     { return Conns{}, nil }
func (c *historyClient) Task(context.Context, string) (Task, error)     { return Task{}, nil }
func (c *historyClient) TaskMessages(context.Context, string) ([]Message, error) {
	return nil, nil
}
func (c *historyClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (c *historyClient) Decide(context.Context, string, string, string, string) error {
	return nil
}
func (c *historyClient) History(_ context.Context, limit int) (History, error) {
	c.limits = append(c.limits, limit)
	return c.h, c.err
}

// sampleHistory is the feed the page renders: three finished jobs, most
// recent first (the API's order), one failed.
func sampleHistory() History {
	return History{Jobs: []HistoryJob{
		{ID: "elr-m9-5i-docs", Title: "spec and docs for the two MCP roles",
			Status: "done", Driver: "local", Started: "2026-12-09T15:02:00Z",
			Finished: "2026-12-09T15:47:10Z", PRURL: "https://github.test/pr/1"},
		{ID: "elr-m9-5h-mount", Title: "mount the MCP server at POST /mcp",
			Status: "done", Driver: "sonnet",
			Started: "2026-12-09T12:40:00Z", Finished: "2026-12-09T13:22:48Z"},
		{ID: "rac-camera-2", Title: "camera gate: frame diff check",
			Status: "failed", Driver: "igpu",
			Started: "2026-12-08T20:30:00Z", Finished: "2026-12-08T21:10:00Z"},
	}}
}

// historyBody renders target through the shell with client c and returns
// the body (the LoopbackOnly guard needs a loopback RemoteAddr).
func historyBody(t *testing.T, c Client, target string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "127.0.0.1:44444"
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d: %s", target, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestHistoryPageRows(t *testing.T) {
	body := historyBody(t, &historyClient{h: sampleHistory()}, "/ui/history")
	for _, want := range []string{
		"elr-m9-5i-docs",
		"spec and docs for the two MCP roles",
		"elr-m9-5h-mount",
		"mount the MCP server at POST /mcp",
		"rac-camera-2",
		"camera gate: frame diff check",
		`<span class="tag ok">done</span>`,
		`<span class="tag bad">failed</span>`,
		`<span class="mono">local</span>`,
		`<span class="mono">sonnet</span>`,
		`<span class="mono">igpu</span>`,
		`<time datetime="2026-12-09T15:47:10Z">`,
		`<time datetime="2026-12-09T13:22:48Z">`,
		`<time datetime="2026-12-08T21:10:00Z">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("history page missing %q", want)
		}
	}
	// Every row links to the task page: one id link and one "open" link
	// per job.
	for _, id := range []string{"elr-m9-5i-docs", "elr-m9-5h-mount", "rac-camera-2"} {
		if n := strings.Count(body, `/ui/task/`+id); n != 2 {
			t.Errorf("history page: %d links to /ui/task/%s, want 2", n, id)
		}
	}
	// Newest first: the first id link comes before the second, and the
	// second before the third.
	first := strings.Index(body, `/ui/task/elr-m9-5i-docs`)
	second := strings.Index(body, `/ui/task/elr-m9-5h-mount`)
	third := strings.Index(body, `/ui/task/rac-camera-2`)
	if !(first < second && second < third) {
		t.Errorf("history rows out of order: %d %d %d", first, second, third)
	}
	// The default limit shows 20 and the input carries it back.
	if !strings.Contains(body, "Showing the 20 most recent") ||
		!strings.Contains(body, `name="limit"`) ||
		!strings.Contains(body, `value="20"`) {
		t.Errorf("history page missing the default limit input or note")
	}
}

func TestHistoryPageEmpty(t *testing.T) {
	body := historyBody(t, &historyClient{h: History{}}, "/ui/history")
	if !strings.Contains(body, "no-history") || !strings.Contains(body, "No finished jobs yet") {
		t.Errorf("history page with an empty store missing the empty state: %s", body)
	}
	if strings.Contains(body, "<table") {
		t.Errorf("history page with an empty store rendered a table")
	}
}

func TestHistoryPageLimit(t *testing.T) {
	c := &historyClient{h: sampleHistory()}
	body := historyBody(t, c, "/ui/history?limit=7")
	if len(c.limits) != 1 || c.limits[0] != 7 {
		t.Errorf("History called with limits %v, want [7]", c.limits)
	}
	if !strings.Contains(body, "Showing the 7 most recent") ||
		!strings.Contains(body, `value="7"`) {
		t.Errorf("history page did not render the ?limit= it was given")
	}
	// A limit over the cap clamps to 200; a junk limit falls back to 20.
	c2 := &historyClient{}
	historyBody(t, c2, "/ui/history?limit=9999")
	if c2.limits[0] != 200 {
		t.Errorf("History called with limit %d, want 200", c2.limits[0])
	}
	c3 := &historyClient{}
	historyBody(t, c3, "/ui/history?limit=abc")
	if c3.limits[0] != 20 {
		t.Errorf("History called with limit %d, want 20", c3.limits[0])
	}
}

func TestHistoryPageAPIError(t *testing.T) {
	body := historyBody(t, &historyClient{err: io.ErrUnexpectedEOF}, "/ui/history")
	if !strings.Contains(body, `id="api-error"`) || !strings.Contains(body, "History data unavailable") {
		t.Errorf("history page on a read error missing the banner: %s", body)
	}
}

// TestHTTPClientHistory checks the client read itself: GET
// /v1/history?limit= with the bearer token, decoded into the History
// type (card m9-6g mirrors m9-6c's JSON).
func TestHTTPClientHistory(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jobs":[{"id":"j1","title":"t","status":"done","driver":"local","finished":"2026-12-09T15:47:10Z"}]}`)
	}))
	defer srv.Close()
	h, err := NewHTTPClient(srv.URL, "tok", nil).History(context.Background(), 7)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if gotPath != "/v1/history?limit=7" {
		t.Errorf("client requested %q, want /v1/history?limit=7", gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("client sent Authorization %q, want the bearer token", gotAuth)
	}
	if len(h.Jobs) != 1 || h.Jobs[0].ID != "j1" || h.Jobs[0].Status != "done" ||
		h.Jobs[0].Finished != "2026-12-09T15:47:10Z" {
		t.Errorf("client decoded %+v, want the one job with its stamps", h.Jobs)
	}
}
