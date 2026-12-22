package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// leaseAnswer is the POST /lease reply every capture server sends: one
// granted lease with the given id.
func leaseAnswer(id string) string {
	return `{"status":"granted","lease":{"id":"` + id + `","holder":"` + chatLeaseHolder + `","device":"gpu","kind":"chat"}}`
}

// captureServer records the last request the client sent and answers a
// lease POST with a granted lease.
type captureServer struct {
	t      *testing.T
	srv    *httptest.Server
	method string
	path   string
	body   map[string]any
	posts  int
	gets   int
}

func newCaptureServer(t *testing.T, state string) *captureServer {
	c := &captureServer{t: t}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.method, c.path = r.Method, r.URL.Path
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/lease":
			c.posts++
			if err := json.NewDecoder(r.Body).Decode(&c.body); err != nil {
				t.Errorf("decode lease body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(leaseAnswer("l9")))
		case r.Method == http.MethodGet && r.URL.Path == "/state":
			c.gets++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(state))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// TestChatLeaseRequestCarriesKindChat is the acceptance test for the
// machines-view holder-jarvis-chat card: the outgoing lease request
// carries kind "chat", and link is absent when no URL is known.
func TestChatLeaseRequestCarriesKindChat(t *testing.T) {
	t.Setenv("JARVIS_CHAT_LINK", "") // no URL known
	c := newCaptureServer(t, `{"devices":[],"leases":[],"queued":[]}`)

	client := &chatLeaseClient{url: c.srv.URL}
	id, status, err := client.acquire(context.Background(), chatLeaseRequest())
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if id != "l9" || status != resources.Granted {
		t.Errorf("lease = %q %q, want l9 granted", id, status)
	}
	if c.method != http.MethodPost || c.path != "/lease" {
		t.Errorf("request = %s %s, want POST /lease", c.method, c.path)
	}
	if c.body["kind"] != "chat" {
		t.Errorf("kind = %v, want \"chat\"", c.body["kind"])
	}
	if _, ok := c.body["link"]; ok {
		t.Errorf("link = %v present, want the key absent when no URL is known", c.body["link"])
	}
	if c.body["holder"] != chatLeaseHolder {
		t.Errorf("holder = %v, want %q", c.body["holder"], chatLeaseHolder)
	}
	if c.body["device"] != resources.DeviceGPU {
		t.Errorf("device = %v, want %q", c.body["device"], resources.DeviceGPU)
	}
	if c.body["vram_mb"] != float64(0) {
		t.Errorf("vram_mb = %v, want 0 (a presence lease declares no VRAM)", c.body["vram_mb"])
	}
}

// TestChatLeaseLinkWhenKnown pins the other side: when the operator names
// a home for the bot, the link rides the request.
func TestChatLeaseLinkWhenKnown(t *testing.T) {
	t.Setenv("JARVIS_CHAT_LINK", "http://111.1.2.27:8080/machines")
	c := newCaptureServer(t, `{"devices":[],"leases":[],"queued":[]}`)

	client := &chatLeaseClient{url: c.srv.URL}
	if _, _, err := client.acquire(context.Background(), chatLeaseRequest()); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if c.body["link"] != "http://111.1.2.27:8080/machines" {
		t.Errorf("link = %v, want the JARVIS_CHAT_LINK value", c.body["link"])
	}
	if c.body["kind"] != "chat" {
		t.Errorf("kind = %v, want \"chat\"", c.body["kind"])
	}
}

// TestChatLeaseEnsureAdoptsExisting: a lease already held under the bot's
// name (a restarted container, or a resourced that never forgot) is
// adopted by id — ensure() reads /state and never POSTs a second one.
func TestChatLeaseEnsureAdoptsExisting(t *testing.T) {
	state := `{"devices":[],"leases":[{"id":"l4","holder":"jarvis-chat","device":"gpu","kind":"chat"}],"queued":[]}`
	c := newCaptureServer(t, state)

	k := &chatLeaseKeeper{client: &chatLeaseClient{url: c.srv.URL}, done: make(chan struct{})}
	k.ensure(context.Background())

	if c.posts != 0 {
		t.Errorf("ensure POSTed %d times though a chat lease already exists; want 0", c.posts)
	}
	if c.gets != 1 {
		t.Errorf("GET /state calls = %d, want 1", c.gets)
	}
	k.mu.Lock()
	id := k.id
	k.mu.Unlock()
	if id != "l4" {
		t.Errorf("held lease id = %q, want l4 (adopted)", id)
	}
}

// TestChatLeaseEnsureAdoptsQueued: the bot's request still waiting in the
// queue is its lease too — a tick must not queue another one behind it
// (2026-12-22: one more jarvis-chat row per minute while the GPU was
// over-committed). Once granted, the same id is kept.
func TestChatLeaseEnsureAdoptsQueued(t *testing.T) {
	const lease = `{"id":"l7","holder":"jarvis-chat","device":"gpu","kind":"chat"}`
	k := &chatLeaseKeeper{done: make(chan struct{})}
	for _, tt := range []struct {
		state string
		want  resources.Status
	}{
		{`{"devices":[],"leases":[],"queued":[` + lease + `]}`, resources.Queued},
		{`{"devices":[],"leases":[],"queued":[` + lease + `]}`, resources.Queued},
		{`{"devices":[],"leases":[` + lease + `],"queued":[]}`, resources.Granted},
	} {
		c := newCaptureServer(t, tt.state)
		k.client = &chatLeaseClient{url: c.srv.URL}
		k.ensure(context.Background())
		if c.posts != 0 {
			t.Errorf("%s: ensure POSTed %d times, want 0", tt.want, c.posts)
		}
		if k.id != "l7" || k.status != tt.want {
			t.Errorf("lease = %q %q, want l7 %s", k.id, k.status, tt.want)
		}
	}
}

// TestChatLeaseEnsureAcquiresWhenAbsent: with no chat lease in /state the
// keeper POSTs one and records its id.
func TestChatLeaseEnsureAcquiresWhenAbsent(t *testing.T) {
	c := newCaptureServer(t, `{"devices":[],"leases":[{"id":"l1","holder":"job:x","device":"brain-slot","kind":"job"}],"queued":[]}`)

	k := &chatLeaseKeeper{client: &chatLeaseClient{url: c.srv.URL}, done: make(chan struct{})}
	k.ensure(context.Background())

	if c.posts != 1 {
		t.Fatalf("POST /lease calls = %d, want 1", c.posts)
	}
	if c.body["kind"] != "chat" {
		t.Errorf("kind = %v, want \"chat\"", c.body["kind"])
	}
	k.mu.Lock()
	id := k.id
	k.mu.Unlock()
	if id != "l9" {
		t.Errorf("held lease id = %q, want l9", id)
	}
}

// TestChatLeaseReleaseGoneIsNotError: DELETE of an id resourced has forgot
// (restarted, or already released) is not an error — the bot is down
// either way.
func TestChatLeaseReleaseGoneIsNotError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", r.Method)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := &chatLeaseClient{url: srv.URL}
	if err := client.release(context.Background(), "l404"); err != nil {
		t.Errorf("release of a gone lease: %v, want nil", err)
	}
}
