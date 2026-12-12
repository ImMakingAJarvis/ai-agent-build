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

// waitingClient is a Client with a canned Waiting (card ELR-128, M4.8e).
type waitingClient struct {
	wt  Waiting
	err error
}

func (c waitingClient) Overview(context.Context) (Overview, error) {
	return Overview{}, nil
}
func (c waitingClient) Waiting(context.Context) (Waiting, error) {
	return c.wt, c.err
}
func (c waitingClient) Events(context.Context) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}
func (c waitingClient) Queue(context.Context) (Queue, error) {
	return Queue{}, nil
}
func (c waitingClient) Order(context.Context, []string) error {
	return nil
}
func (c waitingClient) Hold(context.Context, string, string) error {
	return nil
}
func (c waitingClient) Release(context.Context, string) error {
	return nil
}
func (c waitingClient) SetClass(context.Context, string, string) error {
	return nil
}

// sampleWaiting is the live data the Waiting page tests render: tasks in
// four of the five fixed groups (child empty), and one task that saved
// no snapshot (the API answers snapshot: null for it).
var sampleWaiting = Waiting{
	Groups: []WaitGroup{
		{Reason: "operation", Tasks: []WaitTask{
			{ID: "elr-m4-5b-photo-batch", Title: "Photo batch", WaitingSince: "2026-11-29T01:30:00Z", Seconds: 754,
				Snapshot: &Snapshot{File: "state/elr-m4-5b.snap", Tokens: 31204, Bytes: 118440, Tier: "warm"}},
			{ID: "voice-stream-3", Title: "", WaitingSince: "2026-11-29T01:52:00Z", Seconds: 240,
				Snapshot: &Snapshot{File: "state/voice-stream-3.snap", Tokens: 18010, Bytes: 70211, Tier: "cold"}},
		}},
		{Reason: "approval", Tasks: []WaitTask{
			{ID: "kafka-migrate-2", Title: "Kafka migrate", WaitingSince: "2026-11-28T22:20:00Z", Seconds: 12000,
				Snapshot: &Snapshot{File: "state/kafka-migrate-2.snap", Tokens: 52331, Bytes: 201908, Tier: "archived"}},
		}},
		{Reason: "model", Tasks: []WaitTask{
			{ID: "think-gate-1", Title: "Think gate", WaitingSince: "2026-11-29T01:48:00Z", Seconds: 42},
		}},
		{Reason: "child", Tasks: nil},
		{Reason: "user", Tasks: []WaitTask{
			{ID: "discord-ask-77", Title: "Ask Nathan", WaitingSince: "2026-11-28T19:45:00Z", Seconds: 22500,
				Snapshot: &Snapshot{File: "state/discord-ask-77.snap", Tokens: 8204, Bytes: 33611, Tier: "warm"}},
		}},
	},
}

// waitingBody GETs target through the loopback guard and returns the
// page body, failing the test on a non-200.
func waitingBody(t *testing.T, c Client, target string) string {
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

func TestWaitingRendersFiveGroupsInOrder(t *testing.T) {
	body := waitingBody(t, waitingClient{wt: sampleWaiting}, "/ui/waiting")
	sections := []string{
		`<section id="operation">`, `<section id="approval">`,
		`<section id="model">`, `<section id="child">`, `<section id="user">`,
	}
	last := -1
	for _, s := range sections {
		at := strings.Index(body, s)
		if at < 0 {
			t.Fatalf("page missing %s", s)
		}
		if at < last {
			t.Fatalf("%s is out of order", s)
		}
		last = at
	}
	for _, want := range []string{
		"Waiting on an operation (2)", "Waiting on an approval (1)",
		"Waiting on a model (1)", "Waiting on a child (0)", "Waiting on the user (1)",
		"elr-m4-5b-photo-batch", "kafka-migrate-2", "think-gate-1", "discord-ask-77",
		"Photo batch", "Ask Nathan",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestWaitingEmptyGroupShowsNone(t *testing.T) {
	body := waitingBody(t, waitingClient{wt: sampleWaiting}, "/ui/waiting")
	child := strings.Index(body, `<section id="child">`)
	user := strings.Index(body, `<section id="user">`)
	if child < 0 || user < 0 || user < child {
		t.Fatal("missing the child or user section")
	}
	mid := body[child:user]
	if !strings.Contains(mid, "none") {
		t.Errorf("the empty child group does not show none: %q", mid)
	}
	if strings.Contains(mid, "<table") {
		t.Error("the empty child group renders a table")
	}
}

func TestWaitingShowsSnapshotLocation(t *testing.T) {
	body := waitingBody(t, waitingClient{wt: sampleWaiting}, "/ui/waiting")
	for _, want := range []string{
		"state/elr-m4-5b.snap", `<td class="num">31,204</td>`, `<td class="num">118,440</td>`,
		`<span class="tag ok">warm</span>`, `<span class="tag warn">cold</span>`,
		`<span class="tag bad">archived</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// the task that saved no snapshot shows the placeholder, not a file
	think := strings.Index(body, "think-gate-1")
	if think < 0 {
		t.Fatal("missing the think-gate-1 row")
	}
	row := body[think : think+strings.Index(body[think:], "</tr>")]
	if !strings.Contains(row, "—") {
		t.Errorf("no-snapshot row missing the placeholder: %q", row)
	}
	if strings.Contains(row, "state/") {
		t.Errorf("no-snapshot row carries a file: %q", row)
	}
}

func TestWaitingShowsDuration(t *testing.T) {
	body := waitingBody(t, waitingClient{wt: sampleWaiting}, "/ui/waiting")
	for _, want := range []string{
		`<time datetime="PT12M34S">12 min</time>`,
		`<time datetime="PT4M">4 min</time>`,
		`<time datetime="PT3H20M">3 h 20 min</time>`,
		`<time datetime="PT42S">42 s</time>`,
		`<time datetime="PT6H15M">6 h 15 min</time>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestWaitingEscapesHTML(t *testing.T) {
	wt := sampleWaiting
	wt.Groups[0].Tasks[0].Title = "Do <script>alert(1)</script> it"
	body := waitingBody(t, waitingClient{wt: wt}, "/ui/waiting")
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("raw <script> in the page: the title was not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("escaped title missing from the page")
	}
}

func TestWaitingFragmentHasNoLayout(t *testing.T) {
	body := waitingBody(t, waitingClient{wt: sampleWaiting}, "/ui/waiting?fragment=1")
	if !strings.Contains(body, "<main>") {
		t.Error("fragment missing <main>")
	}
	for _, bad := range []string{"<!doctype", "<html", "<header", "<nav", "moment.min.js"} {
		if strings.Contains(body, bad) {
			t.Errorf("fragment carries layout marker %q", bad)
		}
	}
}

func TestWaitingHasNoPostForms(t *testing.T) {
	body := waitingBody(t, waitingClient{wt: sampleWaiting}, "/ui/waiting")
	lower := strings.ToLower(body)
	for _, bad := range []string{"<form", `method="post"`, "<input", "<button"} {
		if strings.Contains(lower, bad) {
			t.Errorf("page carries %q: the Waiting page is read only", bad)
		}
	}
}
