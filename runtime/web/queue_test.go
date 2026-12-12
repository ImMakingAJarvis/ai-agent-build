package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// queueClient is a Client with a canned Queue (card m5-6m).
type queueClient struct {
	q   Queue
	err error
}

func (c queueClient) Overview(context.Context) (Overview, error) {
	return Overview{}, nil
}
func (c queueClient) Waiting(context.Context) (Waiting, error) {
	return Waiting{}, nil
}
func (c queueClient) Events(context.Context) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}
func (c queueClient) Queue(context.Context) (Queue, error) {
	return c.q, c.err
}
func (c queueClient) Order(context.Context, []string) error {
	return nil
}
func (c queueClient) Hold(context.Context, string, string) error {
	return nil
}
func (c queueClient) Release(context.Context, string) error {
	return nil
}
func (c queueClient) SetClass(context.Context, string, string) error {
	return nil
}

// sampleQueue is the live data the Queue page tests render: three ready
// tasks in the loop's order (one pinned and starting now, one bare, one
// pinned only) and two parked jobs — one with a Since, one without.
var sampleQueue = Queue{
	Queue: []QueueItem{
		{ID: "elr-m5-7-photo-batch", Title: "Photo batch", Class: "fix", Reason: "top of the order", Position: 1, Base: 10, Pin: 25, Effective: 35.0, Starts: true},
		{ID: "voice-stream-3", Title: "Voice stream", Class: "normal", Reason: "base priority", Position: 2, Base: 10, Effective: 10.0},
		{ID: "kafka-migrate-2", Title: "", Class: "fix", Reason: "pinned above the rest", Position: 3, Base: 10, Pin: 5, Effective: 15.5},
	},
	Backlog: []BacklogItem{
		{ID: "held-job-9", Title: "Held job", Class: "normal", Kind: "held", Reason: "owner hold", Since: "2026-12-06T18:00:00Z"},
		{ID: "parked-job-4", Title: "Parked job", Class: "normal", Kind: "parked", Reason: ""},
	},
}

// queueBody GETs target through the loopback guard and returns the page
// body, failing the test on a non-200.
func queueBody(t *testing.T, c Client, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200", target, rec.Code)
	}
	return rec.Body.String()
}

// rowOf returns one table row of body — from the <tr carrying data-id to
// its </tr> — failing the test when the row is not there.
func rowOf(t *testing.T, body, id string) string {
	t.Helper()
	mark := `data-id="` + id + `"`
	at := strings.Index(body, mark)
	if at < 0 {
		t.Fatalf("missing the %s row", id)
	}
	start := strings.LastIndex(body[:at], "<tr")
	end := strings.Index(body[at:], "</tr>")
	return body[start : at+end+len("</tr>")]
}

func TestQueuePageRows(t *testing.T) {
	body := queueBody(t, queueClient{q: sampleQueue}, "/ui/queue")
	// the rows come in the order the loop decides by
	last := -1
	for _, id := range []string{"elr-m5-7-photo-batch", "voice-stream-3", "kafka-migrate-2"} {
		at := strings.Index(body, `data-id="`+id+`"`)
		if at < 0 {
			t.Fatalf("page missing the %s row", id)
		}
		if at < last {
			t.Fatalf("%s is out of order", id)
		}
		last = at
	}
	// the reasons and the effective priorities, one decimal
	for _, want := range []string{
		"top of the order", "base priority", "pinned above the rest",
		`<td class="num">35.0</td>`, `<td class="num">10.0</td>`, `<td class="num">15.5</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// the pinned and starts-now tags appear only on their rows
	first := rowOf(t, body, "elr-m5-7-photo-batch")
	second := rowOf(t, body, "voice-stream-3")
	third := rowOf(t, body, "kafka-migrate-2")
	if !strings.Contains(first, `<span class="tag">pinned</span>`) || !strings.Contains(first, `<span class="tag">starts now</span>`) {
		t.Errorf("row 1 missing its pinned/starts-now tags: %q", first)
	}
	if !strings.Contains(first, `<td class="num">1</td>`) {
		t.Errorf("row 1 missing its position: %q", first)
	}
	if strings.Contains(second, "pinned") || strings.Contains(second, "starts now") {
		t.Errorf("row 2 carries a tag it should not: %q", second)
	}
	if !strings.Contains(third, `<span class="tag">pinned</span>`) {
		t.Errorf("row 3 missing its pinned tag: %q", third)
	}
	if strings.Contains(third, "starts now") {
		t.Errorf("row 3 carries a starts-now tag it should not: %q", third)
	}
}

func TestQueuePageBacklogSeparate(t *testing.T) {
	body := queueBody(t, queueClient{q: sampleQueue}, "/ui/queue")
	qs := strings.Index(body, `<section id="queue">`)
	bs := strings.Index(body, `<section id="backlog">`)
	if qs < 0 || bs < 0 || bs < qs {
		t.Fatal("missing the queue or backlog section")
	}
	queueSection := body[qs : qs+strings.Index(body[qs:], "</section>")]
	backlogSection := body[bs:]
	for _, id := range []string{"held-job-9", "parked-job-4"} {
		if strings.Contains(queueSection, id) {
			t.Errorf("the backlog job %s is in the queue table", id)
		}
		if !strings.Contains(backlogSection, id) {
			t.Errorf("the backlog section missing %s", id)
		}
	}
	for _, id := range []string{"elr-m5-7-photo-batch", "voice-stream-3", "kafka-migrate-2"} {
		if strings.Contains(backlogSection, id) {
			t.Errorf("the queue job %s is in the backlog list", id)
		}
	}
	// the Since renders as a <time datetime>, the empty one as a placeholder
	if !strings.Contains(body, `<time datetime="2026-12-06T18:00:00Z">`) {
		t.Error("the parked job missing its Since <time datetime>")
	}
}

func TestQueuePageEmpty(t *testing.T) {
	body := queueBody(t, queueClient{q: Queue{}}, "/ui/queue")
	if n := strings.Count(body, `<p class="note">none</p>`); n != 2 {
		t.Errorf("the empty page shows %d none, want 2 (queue and backlog)", n)
	}
	if strings.Contains(body, "<table") {
		t.Error("the empty page renders tables")
	}
}

func TestQueuePageAPIError(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ui/queue", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(queueClient{q: sampleQueue, err: errors.New("loopd is down")}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with a banner", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="api-error"`) {
		t.Error("page missing the api-error banner")
	}
	if !strings.Contains(body, "loopd is down") {
		t.Error("the banner missing the error text")
	}
}

func TestQueuePageFragment(t *testing.T) {
	body := queueBody(t, queueClient{q: sampleQueue}, "/ui/queue?fragment=1")
	if !strings.Contains(body, "<main>") {
		t.Error("fragment missing <main>")
	}
	for _, bad := range []string{"<!doctype", "<html", "<header", "<nav", "moment.min.js"} {
		if strings.Contains(body, bad) {
			t.Errorf("fragment carries layout marker %q", bad)
		}
	}
}

func TestQueuePageEscapes(t *testing.T) {
	q := sampleQueue
	q.Queue[1].Title = "Do <script>alert(1)</script> it"
	body := queueBody(t, queueClient{q: q}, "/ui/queue")
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("raw <script> in the page: the title was not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("escaped title missing from the page")
	}
}

func TestQueuePageNavLink(t *testing.T) {
	for _, target := range []string{"/ui/", "/ui/waiting", "/ui/queue"} {
		body := queueBody(t, queueClient{q: sampleQueue}, target)
		if !strings.Contains(body, `<a href="/ui/queue">Queue</a>`) {
			t.Errorf("GET %s: the nav missing the Queue link", target)
		}
	}
}

func TestQueuePageLoopbackOnly(t *testing.T) {
	// Card m9-6m: beyond loopback the guard no longer 403s — it 302s a
	// request without a session cookie to the login page.
	req := httptest.NewRequest(http.MethodGet, "/ui/queue", nil)
	req.RemoteAddr = "10.0.0.5:55555"
	rec := httptest.NewRecorder()
	testShell(queueClient{q: sampleQueue}).ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 for a non-loopback RemoteAddr", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/login" {
		t.Fatalf("Location = %q, want /ui/login", loc)
	}
}
