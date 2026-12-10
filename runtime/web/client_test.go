package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestClientQueueDecodes: GET /v1/queue decodes the ready order and the
// backlog (card m5-6l) — the tags mirror the API's answer (m5-6g/m5-6h).
func TestClientQueueDecodes(t *testing.T) {
	const body = `{
		"queue":[
			{"id":"job-a","title":"Do it","class":"fix","reason":"fix priority 90; first in line; starts now","position":1,"base":90,"pin":0,"effective":90,"starts":true},
			{"id":"job-b","title":"","class":"build","reason":"build priority 60; behind job-a: higher priority; waits for a free slot","position":2,"base":60,"pin":0,"effective":61.5,"starts":false}
		],
		"backlog":[
			{"id":"job-c","title":"Old one","class":"background","kind":"held","reason":"held by you: wait for the swap","since":""}
		]
	}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/queue" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	defer ts.Close()

	q, err := NewHTTPClient(ts.URL, "t", nil).Queue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Queue) != 2 {
		t.Fatalf("queue = %+v, want 2 items", q.Queue)
	}
	a := q.Queue[0]
	if a.ID != "job-a" || a.Title != "Do it" || a.Class != "fix" || a.Position != 1 || a.Base != 90 || a.Pin != 0 || a.Effective != 90 || !a.Starts {
		t.Fatalf("queue[0] = %+v", a)
	}
	if a.Reason != "fix priority 90; first in line; starts now" {
		t.Fatalf("queue[0].Reason = %q", a.Reason)
	}
	b := q.Queue[1]
	if b.ID != "job-b" || b.Title != "" || b.Class != "build" || b.Position != 2 || b.Base != 60 || b.Effective != 61.5 || b.Starts {
		t.Fatalf("queue[1] = %+v", b)
	}
	if len(q.Backlog) != 1 {
		t.Fatalf("backlog = %+v, want 1 item", q.Backlog)
	}
	c := q.Backlog[0]
	if c.ID != "job-c" || c.Title != "Old one" || c.Class != "background" || c.Kind != "held" || c.Reason != "held by you: wait for the swap" || c.Since != "" {
		t.Fatalf("backlog[0] = %+v", c)
	}
}

// TestClientOrderBody: Order sends the exact POST /v1/queue/order body
// the API wants — {"ids":[...]} top to bottom (card m5-6i).
func TestClientOrderBody(t *testing.T) {
	var method, path, contentType string
	var body []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		contentType = r.Header.Get("Content-Type")
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	if err := NewHTTPClient(ts.URL, "t", nil).Order(context.Background(), []string{"a", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/v1/queue/order" {
		t.Fatalf("got %s %s, want POST /v1/queue/order", method, path)
	}
	if string(body) != `{"ids":["a","b","c"]}` {
		t.Fatalf("body = %s, want {\"ids\":[\"a\",\"b\",\"c\"]}", body)
	}
	if contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}
}

// TestClientOrderNilIsDelete: a nil ids is DELETE /v1/queue/order — the
// clear-every-pin write — with no body (card m5-6i).
func TestClientOrderNilIsDelete(t *testing.T) {
	var method, path string
	var body []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	if err := NewHTTPClient(ts.URL, "t", nil).Order(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/v1/queue/order" {
		t.Fatalf("got %s %s, want DELETE /v1/queue/order", method, path)
	}
	if len(body) != 0 {
		t.Fatalf("body = %s, want empty", body)
	}
}

// TestClientHoldReleaseSetClassPaths: the three task writes hit the
// API's paths with the API's bodies (card m5-6j).
func TestClientHoldReleaseSetClassPaths(t *testing.T) {
	type call struct {
		method, path, body string
	}
	var calls []call
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, string(b)})
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	c := NewHTTPClient(ts.URL, "t", nil)
	if err := c.Hold(context.Background(), "job-a", "wait for the swap"); err != nil {
		t.Fatal(err)
	}
	if err := c.Release(context.Background(), "job-a"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetClass(context.Background(), "job-a", "background"); err != nil {
		t.Fatal(err)
	}
	want := []call{
		{http.MethodPost, "/v1/tasks/job-a/hold", `{"reason":"wait for the swap"}`},
		{http.MethodPost, "/v1/tasks/job-a/release", ""},
		{http.MethodPost, "/v1/tasks/job-a/priority", `{"class":"background"}`},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %+v, want %d calls", calls, len(want))
	}
	for i, w := range want {
		if calls[i] != w {
			t.Fatalf("call %d = %+v, want %+v", i, calls[i], w)
		}
	}
}

// TestClientWriteErrorText: a non-2xx answer returns an error whose text
// is the API's {"error"} message (card m5-6l): 409 {"error":"x"} gives
// an error containing x — the message, not the raw JSON body.
func TestClientWriteErrorText(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"x"}`)
	}))
	defer ts.Close()

	c := NewHTTPClient(ts.URL, "t", nil)
	for name, err := range map[string]error{
		"order":    c.Order(context.Background(), []string{"a"}),
		"hold":     c.Hold(context.Background(), "a", ""),
		"release":  c.Release(context.Background(), "a"),
		"setclass": c.SetClass(context.Background(), "a", "fix"),
	} {
		if err == nil {
			t.Fatalf("%s: want error on 409", name)
		}
		if !strings.Contains(err.Error(), "x") {
			t.Fatalf("%s: error = %q, want it to contain the API's error message x", name, err)
		}
		if strings.Contains(err.Error(), `{"error":`) {
			t.Fatalf("%s: error = %q, want the error message, not the raw JSON body", name, err)
		}
	}
}
