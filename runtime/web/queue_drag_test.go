package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// postJSON POSTs a raw JSON body to target through the whole shell
// (LoopbackOnly and the page handlers) from a loopback address and returns
// the answer. origin, when non-empty, is sent as the Origin header — ""
// mimics curl, which sends none. The request's Host is fixed so the
// same-Origin rule can be exercised (own origin passes, another does not).
func postJSON(t *testing.T, c Client, target, body, origin string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Host = "127.0.0.1:9110"
	req.RemoteAddr = "127.0.0.1:44444"
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	return rec
}

func TestOrderPostCallsClient(t *testing.T) {
	c := &actionClient{}
	rec := postJSON(t, c, "/ui/queue/order", `{"ids":["t-2","t-1","t-3"]}`, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 for a pinned order", rec.Code)
	}
	if !reflect.DeepEqual(c.orderCalls, [][]string{{"t-2", "t-1", "t-3"}}) {
		t.Fatalf("Order calls = %v, want exactly the ids the page sent, in order", c.orderCalls)
	}
}

func TestOrderPostBadJSON400(t *testing.T) {
	c := &actionClient{}
	rec := postJSON(t, c, "/ui/queue/order", `{not json`, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a body that is not JSON", rec.Code)
	}
	if len(c.orderCalls) != 0 {
		t.Fatalf("Order was called for a bad body: %v", c.orderCalls)
	}
}

func TestOrderPostCrossOrigin403(t *testing.T) {
	c := &actionClient{}
	rec := postJSON(t, c, "/ui/queue/order", `{"ids":["t-1"]}`, "http://evil.example")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a cross-origin post", rec.Code)
	}
	if len(c.orderCalls) != 0 {
		t.Fatal("Order was called for a cross-origin post")
	}
	// a post from the page's own origin is allowed through to the Client
	rec2 := postJSON(t, c, "/ui/queue/order", `{"ids":["t-1"]}`, "http://127.0.0.1:9110")
	if rec2.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 for the page's own origin", rec2.Code)
	}
}

func TestOrderPostAPIError(t *testing.T) {
	msg := "loopd: elr-m5-7 is not ready"
	c := &actionClient{orderErr: errors.New(msg)}
	rec := postJSON(t, c, "/ui/queue/order", `{"ids":["elr-m5-7","t-1"]}`, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for a rejected order", rec.Code)
	}
	if got := rec.Body.String(); !strings.Contains(got, msg) {
		t.Fatalf("the answer missing the loopd message: %q", got)
	}
}

func TestUnpinCallsOrderNil(t *testing.T) {
	c := &actionClient{}
	rec := postJSON(t, c, "/ui/queue/unpin", "", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 for unpin all", rec.Code)
	}
	if len(c.orderCalls) != 1 || c.orderCalls[0] != nil {
		t.Fatalf("Order calls = %v, want one call with a nil ids", c.orderCalls)
	}
}

func TestPageHasDragScriptOnce(t *testing.T) {
	body := queueBody(t, queueClient{q: sampleQueue}, "/ui/queue")
	// the drag script is present exactly once — its POST target
	// '/ui/queue/order' is a string literal unique to it (comments are
	// erased in the rendered JS, so the marker has to be a literal), so a
	// second copy (a fragment swap that failed to strip scripts) is caught.
	if n := strings.Count(body, `'/ui/queue/order'`); n != 1 {
		t.Errorf("the drag script appears %d times, want exactly once", n)
	}
	// every ready row carries the qrow class the drag binds to; the held and
	// backlog rows (not draggable) do not.
	if n := strings.Count(body, `class="qrow"`); n != len(sampleQueue.Queue) {
		t.Errorf("%d rows carry the qrow class, want %d (the ready rows)", n, len(sampleQueue.Queue))
	}
}
