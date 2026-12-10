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

// overviewClient is a Client with a canned Overview and an optional
// fetch error (card ELR-127, M4.8d).
type overviewClient struct {
	ov  Overview
	err error
}

func (c overviewClient) Overview(context.Context) (Overview, error) { return c.ov, c.err }
func (c overviewClient) Waiting(context.Context) (Waiting, error) {
	return Waiting{}, nil
}
func (c overviewClient) Events(context.Context) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}
func (c overviewClient) Queue(context.Context) (Queue, error) {
	return Queue{}, nil
}
func (c overviewClient) Order(context.Context, []string) error {
	return nil
}
func (c overviewClient) Hold(context.Context, string, string) error {
	return nil
}
func (c overviewClient) Release(context.Context, string) error {
	return nil
}
func (c overviewClient) SetClass(context.Context, string, string) error {
	return nil
}

// sampleOverview is the live data the Overview page tests render: two
// slots (one idle), all five wait reasons, five next tasks, two models
// and two alerts (one with a known start).
var sampleOverview = Overview{
	Slots: []Slot{
		{Slot: 0, Job: "chat-1793154320-3d8d"},
		{Slot: 1, Job: ""},
	},
	Waiting: map[string]int{"operation": 3, "approval": 2, "model": 1, "child": 4, "user": 1},
	Next: []NextJob{
		{ID: "elr-m4-8b-overview-page", Title: "Overview read endpoints", Priority: 60},
		{ID: "elr-m4-8c-web-shell", Title: "Web shell", Priority: 60},
		{ID: "rac-gates-3", Title: "Rac gates", Priority: 50},
		{ID: "think-gate-2", Title: "Think gate", Priority: 30},
		{ID: "voice-stream-4", Title: "Voice stream", Priority: 30},
	},
	Models: []Model{
		{Name: "Qwen3.8-27B Q4_K_M", Slot: 0},
		{Name: "Qwen2.5-3B Q4_K_M", Slot: 1},
	},
	Alerts: []Alert{
		{Level: "error", Text: "op o1 of job rac-camera-2 is lost", Since: "2026-11-28T21:10:00Z"},
		{Level: "warning", Text: "draining"},
	},
}

// overviewBody GETs target through the loopback guard and returns the
// page body, failing the test on a non-200.
func overviewBody(t *testing.T, c Client, target string) string {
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

func TestOverviewRendersSlotCards(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/")
	for _, want := range []string{
		`<section id="slots">`, `Slot 0`, "chat-1793154320-3d8d",
		`class="slot idle"`, `Slot 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestOverviewRendersWaitingCounts(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/")
	for _, want := range []string{
		`<section id="waiting">`,
		"<b>3</b>operation", "<b>2</b>approval", "<b>1</b>model", "<b>4</b>child", "<b>1</b>user",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestOverviewRendersNextFive(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/")
	for _, want := range []string{
		`<section id="next">`,
		"<td>1</td>", "<td>5</td>",
		"Overview read endpoints", "Web shell", "Rac gates", "Think gate", "Voice stream",
		`<td class="num">60</td>`, `<td class="num">50</td>`, `<td class="num">30</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestOverviewRendersModelsAndAlerts(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/")
	for _, want := range []string{
		`<section id="models">`, "Qwen3.8-27B Q4_K_M", "Qwen2.5-3B Q4_K_M",
		`<section id="alerts">`, `class="alert bad"`, "op o1 of job rac-camera-2 is lost",
		`<time datetime="2026-11-28T21:10:00Z">`, "draining",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestOverviewEscapesHTML(t *testing.T) {
	ov := sampleOverview
	ov.Next = []NextJob{{ID: "job-x", Title: "Do <script>alert(1)</script> it", Priority: 10}}
	body := overviewBody(t, overviewClient{ov: ov}, "/ui/")
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("raw <script> in the page: the title was not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("escaped title missing from the page")
	}
}

func TestOverviewFragmentHasNoLayout(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/?fragment=1")
	if !strings.Contains(body, "<main>") {
		t.Error("fragment missing <main>")
	}
	for _, bad := range []string{"<!doctype", "<html", "<header", "<nav", "moment.min.js"} {
		if strings.Contains(body, bad) {
			t.Errorf("fragment carries layout marker %q", bad)
		}
	}
}

func TestOverviewTimeUsesTimeElement(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/")
	if !strings.Contains(body, `<time datetime="2026-11-28T21:10:00Z">2026-11-28T21:10:00Z</time>`) {
		t.Error("the alert's since is not a <time datetime> element")
	}
	if !strings.Contains(body, `<time datetime="2026-`) {
		t.Error("the as-of stamp is not a <time datetime> element")
	}
}

func TestOverviewHasNoPostForms(t *testing.T) {
	body := overviewBody(t, overviewClient{ov: sampleOverview}, "/ui/")
	lower := strings.ToLower(body)
	for _, bad := range []string{"<form", `method="post"`, "<input", "<button"} {
		if strings.Contains(lower, bad) {
			t.Errorf("page carries %q: the Overview is read only", bad)
		}
	}
}

func TestOverviewAPIErrorShowsBanner(t *testing.T) {
	body := overviewBody(t, overviewClient{err: errors.New("GET /v1/overview: down")}, "/ui/")
	if !strings.Contains(body, "Overview data unavailable") {
		t.Error("API error did not show the banner")
	}
	if !strings.Contains(body, "down") {
		t.Error("banner missing the error text")
	}
}
