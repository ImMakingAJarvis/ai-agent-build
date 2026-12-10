// Package plugin_test is the pin for the plugin contract
// (docs/plugin-contract.md, card M9.1e): a separate-process plugin talks
// to loopd only through the HTTP API and the event stream. These tests
// play a plugin against the real Server, Broker and Store: the
// bearer-token guard (only /healthz and /metrics are open), the SSE wire
// format (id/event/data, a global id counter starting at 1), redaction
// of every streamed string, the approval round trip, and at-most-once
// delivery for a slow subscriber (dropped events, no replay).
package plugin_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// token is the bearer token the fixture's Guard checks.
const token = "t"

// secret is the known value the fixture's Redactor replaces with
// "[redacted]" (8+ characters, or redact.New would ignore it).
const secret = "supersecret-value-123"

// fixture is the daemon side of the contract: a real Server over a real
// Store and Broker, served on a test HTTP server.
type fixture struct {
	ts    *httptest.Server
	b     *api.Broker
	store *agentjob.Store
	jobID string
}

// newFixture builds the fixture: a store in t.TempDir with one ingested
// job, a Broker with buffer 8, a Redactor for secret, and
// api.New(api.Deps{...}).Handler() on an httptest server.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := store.Ingest(agentjob.Spec{ID: "job-1", Title: "the job"}); err != nil {
		t.Fatalf("ingest job: %v", err)
	}
	b := api.NewBroker(8)
	s := api.New(api.Deps{
		Store:          store,
		Broker:         b,
		Redactor:       redact.New([]string{secret}),
		Token:          token,
		OwnerDiscordID: "owner1",
	})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return &fixture{ts: ts, b: b, store: store, jobID: "job-1"}
}

// get does GET path against the fixture's server; an empty tok sends no
// Authorization header.
func (f *fixture) get(t *testing.T, tok, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.ts.URL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}
	return resp
}

// post does POST path with body against the fixture's server with the
// bearer token.
func (f *fixture) post(t *testing.T, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}
	return resp
}

// openStream opens GET /v1/events with the bearer token and returns the
// 200 response whose body is the SSE stream (closed at test end).
func (f *fixture) openStream(t *testing.T) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.ts.URL+"/v1/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", resp.StatusCode)
	}
	return resp
}

// readFrame reads one SSE frame from the stream body: the id/event/data
// lines plus the trailing blank line.
func readFrame(t *testing.T, body io.Reader) string {
	t.Helper()
	sc := bufio.NewScanner(body)
	var lines []string
	for {
		if !sc.Scan() {
			t.Fatalf("stream ended before a full frame (%v)", sc.Err())
		}
		line := sc.Text()
		lines = append(lines, line)
		if line == "" {
			break
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// TestTokenGuard pins the guard: /v1/state is 401 without a token and
// 200 with Bearer t; /healthz is open.
func TestTokenGuard(t *testing.T) {
	f := newFixture(t)

	resp := f.get(t, "", "/v1/state")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/v1/state without token: status = %d, want 401", resp.StatusCode)
	}

	resp = f.get(t, token, "/v1/state")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/state with Bearer: status = %d, want 200", resp.StatusCode)
	}

	resp = f.get(t, "", "/healthz")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz without token: status = %d, want 200", resp.StatusCode)
	}
}

// TestStreamWireFormat pins the SSE frame: exactly
// `id: 1\nevent: <type>\ndata: <json>\n\n` for the first published
// event (the global id counter starts at 1).
func TestStreamWireFormat(t *testing.T) {
	f := newFixture(t)
	resp := f.openStream(t)
	f.b.Publish(api.Event{Type: "op.done", JobID: f.jobID, Data: json.RawMessage(`{"ok":true}`)})
	got := readFrame(t, resp.Body)
	want := "id: 1\nevent: op.done\ndata: {\"ok\":true}\n\n"
	if got != want {
		t.Fatalf("frame = %q, want %q", got, want)
	}
}

// TestStreamRedacts pins that every streamed string passes the Redactor:
// a known secret in an event's data arrives as "[redacted]", never raw.
func TestStreamRedacts(t *testing.T) {
	f := newFixture(t)
	resp := f.openStream(t)
	data := fmt.Sprintf(`{"text":"the key is %s"}`, secret)
	f.b.Publish(api.Event{Type: "op.progress", Data: json.RawMessage(data)})
	got := readFrame(t, resp.Body)
	if strings.Contains(got, secret) {
		t.Fatalf("raw secret in the stream: %q", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("no [redacted] in the stream: %q", got)
	}
}

// TestApprovalRoundTrip pins the decision path a plugin (the Discord
// approver) drives: a parked pending approval, a POST that records the
// decision, the approval.decided event on the stream, the idempotent
// repeat, and the hash-mismatch and non-owner refusals.
func TestApprovalRoundTrip(t *testing.T) {
	f := newFixture(t)
	ap := agentjob.LoopApproval{
		ID:      "op-1",
		OpID:    "op-1",
		Hash:    "h1",
		Request: json.RawMessage(`{"tool":"shell"}`),
		Status:  agentjob.ApprovalPending,
	}
	if err := f.store.PutApproval(f.jobID, ap); err != nil {
		t.Fatalf("put approval: %v", err)
	}
	resp := f.openStream(t)
	// The stream handler subscribes just after it flushes its headers;
	// give it a moment so the decision's event is not published before
	// its subscription exists (there is no replay to fall back on).
	time.Sleep(100 * time.Millisecond)

	path := "/v1/tasks/" + f.jobID + "/approvals"
	body := `{"approval_id":"op-1","hash":"h1","decision":"approve","decided_by":"discord:owner1"}`

	resp1 := f.post(t, path, body)
	b1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("approve: status = %d, want 200 (body %s)", resp1.StatusCode, b1)
	}
	if string(b1) != `{"changed":true}` {
		t.Fatalf("approve body = %q, want %q", b1, `{"changed":true}`)
	}

	wantFrame := "id: 1\nevent: approval.decided\ndata: {\"status\":\"approved\"}\n\n"
	if got := readFrame(t, resp.Body); got != wantFrame {
		t.Fatalf("frame = %q, want %q", got, wantFrame)
	}

	resp2 := f.post(t, path, body)
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("repeat approve: status = %d, want 200 (body %s)", resp2.StatusCode, b2)
	}
	if string(b2) != `{"changed":false}` {
		t.Fatalf("repeat body = %q, want %q", b2, `{"changed":false}`)
	}

	wrong := `{"approval_id":"op-1","hash":"wrong","decision":"approve","decided_by":"discord:owner1"}`
	resp3 := f.post(t, path, wrong)
	io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong hash: status = %d, want 400", resp3.StatusCode)
	}

	other := `{"approval_id":"op-1","hash":"h1","decision":"approve","decided_by":"discord:other"}`
	resp4 := f.post(t, path, other)
	io.ReadAll(resp4.Body)
	resp4.Body.Close()
	if resp4.StatusCode != http.StatusForbidden {
		t.Fatalf("decided_by not the owner: status = %d, want 403", resp4.StatusCode)
	}
}

// TestSlowSubscriberDrops pins at-most-once delivery: with a buffer of
// 1, an unread second event fills the channel and the third is dropped
// — the ids a slow subscriber reads are not contiguous, and no replay
// ever fills the gap.
func TestSlowSubscriberDrops(t *testing.T) {
	b := api.NewBroker(1)
	_, ch, cancel := b.Subscribe()
	defer cancel()

	b.Publish(api.Event{Type: "e"}) // id 1
	first := <-ch
	b.Publish(api.Event{Type: "e"}) // id 2: buffered
	b.Publish(api.Event{Type: "e"}) // id 3: dropped, the buffer is full
	second := <-ch
	b.Publish(api.Event{Type: "e"}) // id 4
	third := <-ch

	if first.ID != 1 || second.ID != 2 || third.ID != 4 {
		t.Fatalf("ids = %d %d %d, want 1 2 4", first.ID, second.ID, third.ID)
	}
	if third.ID == second.ID+1 {
		t.Fatalf("ids %d and %d are contiguous: the gap was replayed", second.ID, third.ID)
	}
}
