// queue_write_test.go covers the queue-order write endpoint (card
// m5-6i): the guard, the pin write (and that the store's NextLoop then
// shows the pinned order), the 400 and 413 paths, the 409 with the
// store's message (and nothing pinned), the "queue" event, a nil
// Broker, and DELETE clearing every pin.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lock"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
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
	_, ch, cancel := broker.Subscribe()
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
	_, ch, cancel := broker.Subscribe()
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

// --- card m5-6j: POST /v1/tasks/{id}/hold, /release and /priority ---

// storeQueue answers Deps.Queue from the store (the m5-6j tests): the
// ready loop jobs in List order — pin first, then the band order, then
// priority, age and id, the same order the backlog side lists its jobs
// by.
func storeQueue(store *agentjob.Store) func() ([]sched.Entry, error) {
	return func() ([]sched.Entry, error) {
		jobs, err := store.List()
		if err != nil {
			return nil, err
		}
		entries := []sched.Entry{}
		pos := 0
		for _, j := range jobs {
			if j.Status != agentjob.Ready || j.Driver != agentjob.DriverLoop {
				continue
			}
			pos++
			entries = append(entries, sched.Entry{
				ID:       j.ID,
				Position: pos,
				Class:    agentjob.EffectiveClass(j.Class, j.Source),
				Base:     j.Priority,
				Starts:   pos == 1,
				Reason:   "test order",
			})
		}
		return entries, nil
	}
}

// taskWriteServer builds a Server over a fresh temp store with the given
// Broker (nil allowed), the guard token and a Queue wired from the
// store's ready loop jobs, so GET /v1/queue reflects the store.
func taskWriteServer(t *testing.T, broker *Broker) (*Server, *agentjob.Store) {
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
		Queue:    storeQueue(store),
	}), store
}

// queueAnswerIDs parses GET /v1/queue: the ready ids in order and the
// backlog id -> kind map.
func queueAnswerIDs(t *testing.T, s *Server) (queue []string, backlog map[string]string) {
	t.Helper()
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/queue code = %d (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Queue []struct {
			ID string `json:"id"`
		} `json:"queue"`
		Backlog []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"backlog"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	queue = []string{}
	for _, q := range body.Queue {
		queue = append(queue, q.ID)
	}
	backlog = map[string]string{}
	for _, b := range body.Backlog {
		backlog[b.ID] = b.Kind
	}
	return queue, backlog
}

// waitTaskQueueEvent waits for a Type "queue" event naming jobID (2 s
// deadline).
func waitTaskQueueEvent(t *testing.T, ch <-chan Event, jobID string) {
	t.Helper()
	select {
	case e := <-ch:
		if e.Type != "queue" || e.JobID != jobID {
			t.Fatalf("event = %+v, want Type queue JobID %s", e, jobID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no queue event within 2s")
	}
}

// TestHoldReleaseHTTP: the hold takes the job out of the ready order
// (GET /v1/queue) and into the backlog as kind "held", with the
// owner's reason; the release puts it back in the ready order. The hold
// body is optional — the second hold carries none.
func TestHoldReleaseHTTP(t *testing.T) {
	s, store := taskWriteServer(t, nil)
	ingestLoopJob(t, store, "j1")
	ingestLoopJob(t, store, "j2")
	if q, b := queueAnswerIDs(t, s); !hasID(q, "j1") || !hasID(q, "j2") || len(b) != 0 {
		t.Fatalf("before: queue = %v, backlog = %v, want both ready and an empty backlog", q, b)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/hold", `{"reason":"wait for the review"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("hold code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	q, b := queueAnswerIDs(t, s)
	if hasID(q, "j1") {
		t.Fatalf("after hold: j1 still in the ready order %v", q)
	}
	if b["j1"] != "held" {
		t.Fatalf("after hold: backlog = %v, want j1 held", b)
	}
	j, err := store.Get("j1")
	if err != nil {
		t.Fatal(err)
	}
	if !j.Held || j.HeldReason != "wait for the review" {
		t.Fatalf("j1 Held = %v, reason %q, want held with the owner's reason", j.Held, j.HeldReason)
	}
	rec = postWithToken(t, s.Handler(), "/v1/tasks/j1/release", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("release code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	q, b = queueAnswerIDs(t, s)
	if !hasID(q, "j1") || len(b) != 0 {
		t.Fatalf("after release: queue = %v, backlog = %v, want j1 ready and an empty backlog", q, b)
	}
	// The body is optional: a hold without one parks with no reason.
	if rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/hold", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("hold without body: code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	if j, err := store.Get("j1"); err != nil || !j.Held || j.HeldReason != "" {
		t.Fatalf("j1 Held = %v, reason %q, %v, want held with an empty reason", j.Held, j.HeldReason, err)
	}
	if rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/release", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("second release: code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestHoldRunning409: only a ready job can be held — a running one is
// 409 with the store's message, and it stays running.
func TestHoldRunning409(t *testing.T) {
	s, store := taskWriteServer(t, nil)
	ingestLoopJob(t, store, "j1")
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/hold", `{}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "ready") {
		t.Fatalf("body = %q, want the store's message (only a ready job can be held)", body)
	}
	if j, err := store.Get("j1"); err != nil || j.Status != agentjob.Running || j.Held {
		t.Fatalf("j1 = %+v, %v, want still running and not held", j, err)
	}
}

// TestReleaseNotHeld409: a job that is not held — ready, or parked for
// another reason — is 409 with the store's message.
func TestReleaseNotHeld409(t *testing.T) {
	s, store := taskWriteServer(t, nil)
	ingestLoopJob(t, store, "j1")
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/release", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("ready: code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	rec = postWithToken(t, s.Handler(), "/v1/tasks/j1/release", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("parked: code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "not held") {
		t.Fatalf("body = %q, want the store's message (not held)", body)
	}
	if j, err := store.Get("j1"); err != nil || j.Status != agentjob.Parked || j.Held {
		t.Fatalf("j1 = %+v, %v, want still parked and not held", j, err)
	}
}

// TestHoldUnknown404: all three writes answer 404 for an unknown id,
// with the same not-found body the other task routes use.
func TestHoldUnknown404(t *testing.T) {
	s, _ := taskWriteServer(t, nil)
	for _, path := range []string{"/v1/tasks/nope/hold", "/v1/tasks/nope/release", "/v1/tasks/nope/priority"} {
		rec := postWithToken(t, s.Handler(), path, `{}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("POST %s code = %d, want 404 (body %s)", path, rec.Code, rec.Body.String())
		}
		if body := rec.Body.String(); body != `{"error":"not found"}` {
			t.Fatalf("POST %s body = %q, want the not-found body", path, body)
		}
	}
}

// TestPriorityChangesClass: build -> fix moves the job ahead in
// GET /v1/queue — the fix band runs before the build band — and the
// job's within-class Priority is kept.
func TestPriorityChangesClass(t *testing.T) {
	s, store := taskWriteServer(t, nil)
	// j1 and j2 are both build priority 5: j1 (the older) runs first.
	for _, id := range []string{"j1", "j2"} {
		if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t" + id, Driver: agentjob.DriverLoop,
			Class: agentjob.ClassBuild, Priority: 5}); err != nil {
			t.Fatal(err)
		}
	}
	if q, _ := queueAnswerIDs(t, s); q[0] != "j1" || q[1] != "j2" {
		t.Fatalf("before: order = %v, want j1 then j2", q)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j2/priority", `{"class":"fix"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	j, err := store.Get("j2")
	if err != nil {
		t.Fatal(err)
	}
	if j.Class != agentjob.ClassFix || j.Priority != 5 {
		t.Fatalf("j2 Class = %q, Priority = %d, want fix with its priority 5 kept", j.Class, j.Priority)
	}
	if q, _ := queueAnswerIDs(t, s); q[0] != "j2" || q[1] != "j1" {
		t.Fatalf("after: order = %v, want j2 (fix) ahead of j1 (build)", q)
	}
}

// TestPriorityBadClass400: voice and chat are not store classes — any
// class other than fix, build or background (and bad JSON) is 400, and
// nothing is written.
func TestPriorityBadClass400(t *testing.T) {
	s, store := taskWriteServer(t, nil)
	ingestLoopJob(t, store, "j1")
	for _, class := range []string{"voice", "chat", ""} {
		rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/priority", `{"class":"`+class+`"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("class %q: code = %d, want 400 (body %s)", class, rec.Code, rec.Body.String())
		}
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/priority", `not json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json: code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	if j, err := store.Get("j1"); err != nil || j.Class != "" {
		t.Fatalf("j1.Class = %q, %v, want unchanged", j.Class, err)
	}
}

// TestPriorityRunning409: only a ready or parked job may change its
// class — a running one is 409, and nothing is written.
func TestPriorityRunning409(t *testing.T) {
	s, store := taskWriteServer(t, nil)
	ingestLoopJob(t, store, "j1")
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/priority", `{"class":"fix"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	if j, err := store.Get("j1"); err != nil || j.Class != "" {
		t.Fatalf("j1.Class = %q, %v, want unchanged (a 409 writes nothing)", j.Class, err)
	}
}

// TestQueueEventsPublished: each successful write publishes a Type
// "queue" event naming the job it changed; a 409 publishes nothing.
func TestQueueEventsPublished(t *testing.T) {
	broker := NewBroker(4)
	_, ch, cancel := broker.Subscribe()
	defer cancel()
	s, store := taskWriteServer(t, broker)
	ingestLoopJob(t, store, "j1")
	ingestLoopJob(t, store, "j2")
	if rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/hold", `{"reason":"r"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("hold: code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	waitTaskQueueEvent(t, ch, "j1")
	if rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/release", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("release: code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	waitTaskQueueEvent(t, ch, "j1")
	if rec := postWithToken(t, s.Handler(), "/v1/tasks/j2/priority", `{"class":"fix"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("priority: code = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	waitTaskQueueEvent(t, ch, "j2")
	// A 409 (a release that finds no held job) publishes nothing.
	if rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/release", ""); rec.Code != http.StatusConflict {
		t.Fatalf("release again: code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	select {
	case e := <-ch:
		t.Fatalf("unexpected event %+v after the 409", e)
	case <-time.After(200 * time.Millisecond):
	}
}

// hasID reports whether ids contains id.
func hasID(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}
