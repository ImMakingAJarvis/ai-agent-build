// queue_write_test.go covers the queue-order write endpoint (card
// m5-6i): the guard, the pin write (and that the store's NextLoop then
// shows the pinned order), the 400 and 413 paths, the 409 with the
// store's message (and nothing pinned), the "queue" event, a nil
// Broker, and DELETE clearing every pin.
package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lock"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// orderServer builds a Server over a fresh temp store with the given
// Broker (nil allowed) and the guard token.
func orderServer(t *testing.T, broker *Broker) (*Server, *agentjob.Store) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return New(Deps{
		Store:    store,
		Redactor: redact.New(nil),
		Token:    testToken,
		Version:  "test",
		Broker:   broker,
	}), store
}

// ingestLoopJob adds a ready DriverLoop job — the shape NextLoop picks.
func ingestLoopJob(t *testing.T, store *agentjob.Store, id string) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t" + id, Driver: agentjob.DriverLoop}); err != nil {
		t.Fatal(err)
	}
}

// waitQueueEvent waits for a Type queue event on ch (2 s deadline).
func waitQueueEvent(t *testing.T, ch <-chan Event) {
	t.Helper()
	select {
	case e := <-ch:
		if e.Type != "queue" {
			t.Fatalf("event = %+v, want Type queue", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no queue event within 2s")
	}
}

// deleteWithToken sends DELETE path with the bearer token.
func deleteWithToken(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOrderRequiresToken(t *testing.T) {
	s, _ := orderServer(t, nil)
	rec := postNoToken(t, s.Handler(), "/v1/queue/order", `{"ids":["j1"]}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST code = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"unauthorized"}` {
		t.Fatalf("POST body = %q, want the guard's 401 body", body)
	}
	req := httptest.NewRequest(http.MethodDelete, "/v1/queue/order", nil)
	recDel := httptest.NewRecorder()
	s.Handler().ServeHTTP(recDel, req)
	if recDel.Code != http.StatusUnauthorized {
		t.Fatalf("DELETE code = %d, want 401 (body %s)", recDel.Code, recDel.Body.String())
	}
}

// TestOrderPins pins the owner's dragged order and shows the store's
// NextLoop following it: the pinned top runs first, then the rest in
// the dragged order. The loop lock is held so the test's own claims are
// judged alive and not recovered between NextLoop calls.
func TestOrderPins(t *testing.T) {
	s, store := orderServer(t, nil)
	for _, id := range []string{"j1", "j2", "j3"} {
		ingestLoopJob(t, store, id)
	}
	// Without pins the natural order is j1, j2, j3 (same class and
	// priority, so CreatedAt, then ID): the pin must override it.
	if j, err := store.NextLoop(); err != nil || j == nil || j.ID != "j1" {
		t.Fatalf("before: NextLoop = %v, %v, want j1 (natural order)", j, err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", `{"ids":["j3","j1","j2"]}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	lk, err := lock.Acquire(filepath.Join(store.Dir(), "loop.lock"))
	if err != nil {
		t.Fatalf("acquire loop lock: %v", err)
	}
	defer lk.Release()
	for _, want := range []string{"j3", "j1", "j2"} {
		j, err := store.NextLoop()
		if err != nil {
			t.Fatalf("NextLoop: %v", err)
		}
		if j == nil || j.ID != want {
			t.Fatalf("NextLoop = %v, want %s (pinned order)", j, want)
		}
		if _, err := store.ClaimLoop(want, "round-"+want); err != nil {
			t.Fatalf("claim %s: %v", want, err)
		}
	}
}

func TestOrderBadJSON400(t *testing.T) {
	s, _ := orderServer(t, nil)
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", `not json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.HasPrefix(body, `{"error":"`) {
		t.Fatalf("body = %q, want a JSON error", body)
	}
}

func TestOrderEmpty400(t *testing.T) {
	s, store := orderServer(t, nil)
	ingestLoopJob(t, store, "j1")
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", `{"ids":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "DELETE") {
		t.Fatalf("body = %q, want a pointer at DELETE to clear", body)
	}
}

// TestOrderNonReady409: SetPins rejected an id (not ready) — 409 with
// the store's message, and nothing pinned (validation happens before
// any write).
func TestOrderNonReady409(t *testing.T) {
	s, store := orderServer(t, nil)
	ingestLoopJob(t, store, "j1")
	ingestLoopJob(t, store, "j2")
	if _, err := store.ClaimLoop("j2", "round-x"); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", `{"ids":["j1","j2"]}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "j2") {
		t.Fatalf("body = %q, want the store's message naming j2", body)
	}
	// Nothing was written: j1's pin is untouched.
	j, err := store.Get("j1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Pin != 0 {
		t.Fatalf("j1.Pin = %d, want 0 (a rejected SetPins writes nothing)", j.Pin)
	}
}

func TestOrderPublishesEvent(t *testing.T) {
	broker := NewBroker(1)
	ch, cancel := broker.Subscribe()
	defer cancel()
	s, store := orderServer(t, broker)
	ingestLoopJob(t, store, "j1")
	ingestLoopJob(t, store, "j2")
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", `{"ids":["j2","j1"]}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	waitQueueEvent(t, ch)
}

// TestOrderNilBrokerOK: a server without a Broker answers 204 without
// publishing (and without panicking).
func TestOrderNilBrokerOK(t *testing.T) {
	s, store := orderServer(t, nil)
	ingestLoopJob(t, store, "j1")
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", `{"ids":["j1"]}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	j, err := store.Get("j1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Pin != 1 {
		t.Fatalf("j1.Pin = %d, want 1", j.Pin)
	}
}

// TestOrderClear: a pin write followed by DELETE clears every pin — the
// natural order is back, and the clear publishes the same event.
func TestOrderClear(t *testing.T) {
	broker := NewBroker(1)
	ch, cancel := broker.Subscribe()
	defer cancel()
	s, store := orderServer(t, broker)
	for _, id := range []string{"j1", "j2", "j3"} {
		ingestLoopJob(t, store, id)
	}
	if rec := postWithToken(t, s.Handler(), "/v1/queue/order", `{"ids":["j3","j1","j2"]}`); rec.Code != http.StatusNoContent {
		t.Fatalf("pin: code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	if j, err := store.Get("j3"); err != nil || j.Pin != 1 {
		t.Fatalf("j3.Pin = %d, %v, want 1 before the clear", j.Pin, err)
	}
	// Drain the pin write's event so the buffer (1) is free for the
	// DELETE's.
	waitQueueEvent(t, ch)
	rec := deleteWithToken(t, s.Handler(), "/v1/queue/order")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	for _, id := range []string{"j1", "j2", "j3"} {
		if j, err := store.Get(id); err != nil {
			t.Fatal(err)
		} else if j.Pin != 0 {
			t.Fatalf("%s.Pin = %d, want 0 after the clear", id, j.Pin)
		}
	}
	// The natural order is back: j1 runs first again.
	if j, err := store.NextLoop(); err != nil || j == nil || j.ID != "j1" {
		t.Fatalf("after clear: NextLoop = %v, %v, want j1 (natural order)", j, err)
	}
	waitQueueEvent(t, ch)
}

func TestOrderTooBig413(t *testing.T) {
	s, _ := orderServer(t, nil)
	// {"ids":["..."]} with a 65536-char id: 65551 bytes over the 64 KiB
	// cap, but still one short id list — the size alone must reject it.
	body := `{"ids":["` + strings.Repeat("a", 65536) + `"]}`
	rec := postWithToken(t, s.Handler(), "/v1/queue/order", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code = %d, want 413 (body %s)", rec.Code, rec.Body.String())
	}
}
