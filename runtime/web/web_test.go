package web

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeClient is a Client with no loopd behind it: enough for the shell
// page and the static files, which do not call it (card ELR-126, M4.8c).
type fakeClient struct{}

func (fakeClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (fakeClient) Waiting(context.Context) (Waiting, error) {
	return Waiting{}, nil
}
func (fakeClient) Events(context.Context) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}
func (fakeClient) Queue(context.Context) (Queue, error) { return Queue{}, nil }
func (fakeClient) Order(context.Context, []string) error {
	return nil
}
func (fakeClient) Hold(context.Context, string, string) error {
	return nil
}
func (fakeClient) Release(context.Context, string) error {
	return nil
}
func (fakeClient) SetClass(context.Context, string, string) error {
	return nil
}

func TestLoopbackOnlyAllows127(t *testing.T) {
	h := LoopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	for _, addr := range []string{"127.0.0.1:44444", "[::1]:44444"} {
		req := httptest.NewRequest(http.MethodGet, "/ui/", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("RemoteAddr %s: status = %d, want 200", addr, rec.Code)
		}
		if rec.Body.String() != "ok" {
			t.Fatalf("RemoteAddr %s: body = %q, want ok", addr, rec.Body.String())
		}
	}
}

func TestLoopbackOnlyRejectsLAN(t *testing.T) {
	h := LoopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	for _, addr := range []string{"111.1.2.27:44444", "192.168.1.5:44444"} {
		req := httptest.NewRequest(http.MethodGet, "/ui/", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("RemoteAddr %s: status = %d, want 403", addr, rec.Code)
		}
	}
}

func TestLoopbackOnlyRejectsForwardedFor(t *testing.T) {
	h := LoopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	req := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("X-Forwarded-For: status = %d, want 403", rec.Code)
	}
}

func TestHTTPClientSendsBearer(t *testing.T) {
	var overviewAuth, waitingAuth, eventsAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/overview":
			overviewAuth = r.Header.Get("Authorization")
			io.WriteString(w, `{}`)
		case "/v1/waiting":
			waitingAuth = r.Header.Get("Authorization")
			io.WriteString(w, `{"groups":[]}`)
		case "/v1/events":
			eventsAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: hi\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := NewHTTPClient(ts.URL, "sekrit", nil)
	if _, err := c.Overview(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Waiting(context.Background()); err != nil {
		t.Fatal(err)
	}
	body, err := c.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	body.Close()

	for name, got := range map[string]string{
		"overview": overviewAuth,
		"waiting":  waitingAuth,
		"events":   eventsAuth,
	} {
		if got != "Bearer sekrit" {
			t.Fatalf("%s: Authorization = %q, want %q", name, got, "Bearer sekrit")
		}
	}
}

func TestHTTPClientDecodesOverview(t *testing.T) {
	const body = `{
		"slots":[{"slot":0,"job":"chat-1"},{"slot":1,"job":""}],
		"waiting":{"operation":1,"approval":0,"model":2,"child":0,"user":3},
		"next":[{"id":"job-a","title":"Do it","priority":60}],
		"models":[{"name":"Qwen3.8-27B Q4_K_M","slot":0}],
		"alerts":[{"level":"error","text":"op lost","since":"2026-11-28T21:10:00Z"}]
	}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, body)
	}))
	defer ts.Close()

	ov, err := NewHTTPClient(ts.URL, "t", nil).Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Slots) != 2 || ov.Slots[0].Slot != 0 || ov.Slots[0].Job != "chat-1" || ov.Slots[1].Job != "" {
		t.Fatalf("slots = %+v", ov.Slots)
	}
	if ov.Waiting["operation"] != 1 || ov.Waiting["model"] != 2 || ov.Waiting["user"] != 3 || ov.Waiting["approval"] != 0 {
		t.Fatalf("waiting = %+v", ov.Waiting)
	}
	if len(ov.Next) != 1 || ov.Next[0].ID != "job-a" || ov.Next[0].Title != "Do it" || ov.Next[0].Priority != 60 {
		t.Fatalf("next = %+v", ov.Next)
	}
	if len(ov.Models) != 1 || ov.Models[0].Name != "Qwen3.8-27B Q4_K_M" || ov.Models[0].Slot != 0 {
		t.Fatalf("models = %+v", ov.Models)
	}
	if len(ov.Alerts) != 1 || ov.Alerts[0].Level != "error" || ov.Alerts[0].Text != "op lost" || ov.Alerts[0].Since != "2026-11-28T21:10:00Z" {
		t.Fatalf("alerts = %+v", ov.Alerts)
	}
}

// TestEventsProxyStreamsAndFlushes proves the per-chunk flush (card
// ELR-126): the upstream sends the second event only after the browser
// has received the first, so a proxy that buffered would deadlock the
// read (the client's timeout then fails the test).
func TestEventsProxyStreamsAndFlushes(t *testing.T) {
	first := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/events" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f := w.(http.Flusher)
		io.WriteString(w, "event: task\nid: 1\ndata: started\n\n")
		f.Flush()
		<-first
		io.WriteString(w, "event: task\nid: 2\ndata: done\n\n")
		f.Flush()
		<-r.Context().Done()
	}))
	defer ts.Close()

	c := NewHTTPClient(ts.URL, "t", &http.Client{Timeout: 10 * time.Second})
	sh := httptest.NewServer(testShell(c))
	defer sh.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sh.URL+"/ui/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	br := bufio.NewReader(resp.Body)
	var got strings.Builder
	want := []string{"started", "done"}
	for i, w := range want {
		for {
			line, rerr := br.ReadString('\n')
			got.WriteString(line)
			if strings.Contains(line, w) {
				break
			}
			if rerr != nil {
				t.Fatalf("reading event %d: %v (got %q)", i+1, rerr, got.String())
			}
		}
		if w == "started" {
			close(first)
		}
	}
}

// TestEventsProxyEndsWhenClientLeaves: the upstream blocks until its
// request's context is done; the proxy must propagate the browser's
// leaving to it (card ELR-126).
func TestEventsProxyEndsWhenClientLeaves(t *testing.T) {
	left := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(left)
	}))
	defer ts.Close()

	c := NewHTTPClient(ts.URL, "t", &http.Client{Timeout: 10 * time.Second})
	sh := httptest.NewServer(testShell(c))
	defer sh.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sh.URL+"/ui/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // let the proxy take the stream over
	cancel()
	resp.Body.Close()

	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Fatal("the upstream stream did not end when the client left")
	}
}

func TestLoopdDownGives502(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	ts.Close() // loopd down: the connection is refused
	c := NewHTTPClient(ts.URL, "t", &http.Client{Timeout: 2 * time.Second})
	sh := httptest.NewServer(testShell(c))
	defer sh.Close()

	resp, err := http.Get(sh.URL + "/ui/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "event stream") {
		t.Fatalf("body = %q, want the one-line event stream page", body)
	}
}

func TestStaticServedFromEmbed(t *testing.T) {
	h := testShell(fakeClient{})
	for path, want := range map[string]string{
		"/ui/static/ui.css":         "--bg:#0f1318",
		"/ui/static/moment.min.js": "moment",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:44444"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: body does not contain %q", path, want)
		}
	}
}

func TestNoExternalUrlsInTemplates(t *testing.T) {
	entries, err := fs.ReadDir(assets, "templates")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no templates in the embed")
	}
	for _, e := range entries {
		b, err := fs.ReadFile(assets, "templates/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"http://", "https://"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s contains %s: the shell ships its assets itself (no CDN)", e.Name(), bad)
			}
		}
	}
}
