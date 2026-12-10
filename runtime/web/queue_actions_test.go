package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// actionClient is a Client that records its queue writes (card m5-6n)
// and serves a canned Queue for the move handlers; any of the writes can
// be made to fail to exercise the ?error= redirect.
type actionClient struct {
	q          Queue
	holdErr    error
	releaseErr error
	classErr   error
	orderErr   error
	queueErr   error
	holdCalls    []actionCall
	releaseCalls []string
	classCalls   []actionCall
	orderCalls   [][]string
}

// actionCall is one recorded Hold or SetClass call: the id and the
// second field (the reason or the class).
type actionCall struct{ id, second string }

func (c *actionClient) Overview(context.Context) (Overview, error) {
	return Overview{}, nil
}
func (c *actionClient) Waiting(context.Context) (Waiting, error) {
	return Waiting{}, nil
}
func (c *actionClient) Events(context.Context) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}
func (c *actionClient) Queue(context.Context) (Queue, error) {
	return c.q, c.queueErr
}
func (c *actionClient) Order(ctx context.Context, ids []string) error {
	if c.orderErr != nil {
		return c.orderErr
	}
	c.orderCalls = append(c.orderCalls, ids)
	return nil
}
func (c *actionClient) Hold(ctx context.Context, id, reason string) error {
	if c.holdErr != nil {
		return c.holdErr
	}
	c.holdCalls = append(c.holdCalls, actionCall{id, reason})
	return nil
}
func (c *actionClient) Release(ctx context.Context, id string) error {
	if c.releaseErr != nil {
		return c.releaseErr
	}
	c.releaseCalls = append(c.releaseCalls, id)
	return nil
}
func (c *actionClient) SetClass(ctx context.Context, id, class string) error {
	if c.classErr != nil {
		return c.classErr
	}
	c.classCalls = append(c.classCalls, actionCall{id, class})
	return nil
}

// moveQueue is the ready order the move tests act on.
var moveQueue = Queue{Queue: []QueueItem{
	{ID: "t-1", Class: "fix", Position: 1},
	{ID: "t-2", Class: "normal", Position: 2},
	{ID: "t-3", Class: "background", Position: 3},
}}

// postAction POSTs the urlencoded form to target through the whole
// shell (LoopbackOnly and the page handlers) from a loopback address
// and returns the answer. origin, when non-empty, is sent as the Origin
// header — "" mimics curl, which sends none.
func postAction(t *testing.T, c Client, target, form, origin string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:44444"
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	return rec
}

// wantRedirect303 fails the test unless rec is a 303 to want.
func wantRedirect303(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 See Other", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}
}

func TestHoldPost(t *testing.T) {
	c := &actionClient{}
	rec := postAction(t, c, "/ui/queue/hold", "id=t-2&reason=wait%20for%20the%20window", "")
	wantRedirect303(t, rec, "/ui/queue")
	if len(c.holdCalls) != 1 || c.holdCalls[0] != (actionCall{"t-2", "wait for the window"}) {
		t.Fatalf("Hold calls = %v, want one call for t-2 with the reason", c.holdCalls)
	}
}

func TestReleasePost(t *testing.T) {
	c := &actionClient{}
	rec := postAction(t, c, "/ui/queue/release", "id=held-9", "")
	wantRedirect303(t, rec, "/ui/queue")
	if len(c.releaseCalls) != 1 || c.releaseCalls[0] != "held-9" {
		t.Fatalf("Release calls = %v, want one call for held-9", c.releaseCalls)
	}
}

func TestClassPostRejectsBadClass(t *testing.T) {
	c := &actionClient{}
	rec := postAction(t, c, "/ui/queue/class", "id=t-1&class=superfast", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a class outside fix/build/background", rec.Code)
	}
	if len(c.classCalls) != 0 {
		t.Fatalf("SetClass was called for a bad class: %v", c.classCalls)
	}
}

func TestMoveUpSwaps(t *testing.T) {
	c := &actionClient{q: moveQueue}
	rec := postAction(t, c, "/ui/queue/move", "id=t-2&dir=up", "")
	wantRedirect303(t, rec, "/ui/queue")
	if !reflect.DeepEqual(c.orderCalls, [][]string{{"t-2", "t-1", "t-3"}}) {
		t.Fatalf("Order calls = %v, want the t-2/t-1 swap pinned as the full list", c.orderCalls)
	}
}

func TestMoveDownSwaps(t *testing.T) {
	c := &actionClient{q: moveQueue}
	rec := postAction(t, c, "/ui/queue/move", "id=t-2&dir=down", "")
	wantRedirect303(t, rec, "/ui/queue")
	if !reflect.DeepEqual(c.orderCalls, [][]string{{"t-1", "t-3", "t-2"}}) {
		t.Fatalf("Order calls = %v, want the t-2/t-3 swap pinned as the full list", c.orderCalls)
	}
}

func TestMoveAtEdgeNoOp(t *testing.T) {
	for _, form := range []string{"id=t-1&dir=up", "id=t-3&dir=down"} {
		c := &actionClient{q: moveQueue}
		rec := postAction(t, c, "/ui/queue/move", form, "")
		wantRedirect303(t, rec, "/ui/queue")
		if len(c.orderCalls) != 0 {
			t.Fatalf("POST %s: Order called at the end of the order: %v", form, c.orderCalls)
		}
	}
}

func TestActionAPIErrorBanner(t *testing.T) {
	msg := "loopd <gone>: bad write"
	// each action whose write fails redirects to /ui/queue?error=…
	cases := []struct {
		name   string
		target string
		form   string
		client *actionClient
	}{
		{"hold", "/ui/queue/hold", "id=t-1&reason=x", &actionClient{holdErr: errors.New(msg)}},
		{"release", "/ui/queue/release", "id=t-1", &actionClient{releaseErr: errors.New(msg)}},
		{"class", "/ui/queue/class", "id=t-1&class=fix", &actionClient{classErr: errors.New(msg)}},
		{"move", "/ui/queue/move", "id=t-1&dir=down", &actionClient{q: moveQueue, orderErr: errors.New(msg)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postAction(t, tc.client, tc.target, tc.form, "")
			wantRedirect303(t, rec, "/ui/queue?error="+url.QueryEscape(msg))
		})
	}
	// the page the redirect lands on renders the message in a banner, escaped
	req := httptest.NewRequest(http.MethodGet, "/ui/queue?error="+url.QueryEscape(msg), nil)
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(&actionClient{q: moveQueue}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/queue?error=…: status = %d, want 200 with a banner", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="action-error"`) {
		t.Error("page missing the action-error banner")
	}
	if strings.Contains(body, "loopd <gone>") || !strings.Contains(body, "loopd &lt;gone&gt;: bad write") {
		t.Errorf("the banner is not escaped: %q", body)
	}
}

func TestCrossOriginPost403(t *testing.T) {
	c := &actionClient{q: moveQueue}
	req := httptest.NewRequest(http.MethodPost, "/ui/queue/hold", strings.NewReader("id=t-1&reason=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://evil.example")
	req.Host = "127.0.0.1:8080"
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a cross-origin post", rec.Code)
	}
	if len(c.holdCalls) != 0 {
		t.Fatal("Hold was called for a cross-origin post")
	}
	// a post from the page's own origin is allowed through to the Client
	req2 := httptest.NewRequest(http.MethodPost, "/ui/queue/hold", strings.NewReader("id=t-1&reason=own"))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.Header.Set("Origin", "http://127.0.0.1:8080")
	req2.Host = "127.0.0.1:8080"
	req2.RemoteAddr = "127.0.0.1:44444"
	rec2 := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 for the page's own origin", rec2.Code)
	}
}

func TestPostNeedsLoopback(t *testing.T) {
	// Card m9-6m: a non-loopback post without a session is 302'd to the
	// login page by the guard before any action handler runs.
	req := httptest.NewRequest(http.MethodPost, "/ui/queue/hold", strings.NewReader("id=t-1&reason=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "10.0.0.5:55555"
	rec := httptest.NewRecorder()
	testShell(&actionClient{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 for a non-loopback post", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/login" {
		t.Fatalf("Location = %q, want /ui/login", loc)
	}
}
