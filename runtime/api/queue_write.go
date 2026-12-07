// queue_write.go is the queue-order write endpoint (card m5-6i): POST
// /v1/queue/order is the write behind the drag — the owner re-ordered the
// ready list on the page, and this pins the order they dragged. DELETE
// /v1/queue/order clears every pin. The store side is SetPins (card
// m5-6c); each successful write publishes an Event{Type:"queue"} on the
// Broker so every other open page re-reads the order.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// queueOrderMaxBytes caps the POST /v1/queue/order body (64 KiB): the
// ids list of every ready task, nothing more.
const queueOrderMaxBytes int64 = 65536

// queueOrderRequest is the POST /v1/queue/order body: the full
// top-to-bottom order of the ready tasks as the page showed it — ids[0]
// is the top task.
type queueOrderRequest struct {
	IDs []string `json:"ids"`
}

// handleQueueOrder serves POST /v1/queue/order (card m5-6i). The body is
// {"ids":["a","b","c"]}, the full top-to-bottom order of the ready tasks
// as the page showed it. It calls Store.SetPins(ids) (card m5-6c),
// answers 204, and publishes an Event{Type:"queue"} on the Broker when
// one is set (a nil Broker is fine). Errors (JSON {"error":...}): 400
// invalid JSON or an empty ids list (use DELETE to clear); 409 with the
// store's message when SetPins rejected an id (not ready, unknown,
// duplicate); 413 a body over 64 KiB.
func (s *Server) handleQueueOrder(w http.ResponseWriter, r *http.Request) {
	// Read up to one byte past the cap: more than the cap is 413 (the
	// handleChat pattern — net/http has no sentinel for a too-large
	// body, so the limit is enforced here).
	body, err := io.ReadAll(io.LimitReader(r.Body, queueOrderMaxBytes+1))
	if err != nil {
		httpError(w, http.StatusBadRequest, "read body: %v", err)
		return
	}
	if int64(len(body)) > queueOrderMaxBytes {
		httpError(w, http.StatusRequestEntityTooLarge, "body too large")
		return
	}
	var in queueOrderRequest
	if err := json.Unmarshal(body, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	if len(in.IDs) == 0 {
		httpError(w, http.StatusBadRequest, "ids must not be empty; use DELETE to clear")
		return
	}
	if err := s.deps.Store.SetPins(in.IDs); err != nil {
		httpError(w, http.StatusConflict, "%v", err)
		return
	}
	s.publishQueueEvent()
	w.WriteHeader(http.StatusNoContent)
}

// handleQueueClear serves DELETE /v1/queue/order (card m5-6i): it
// clears every pin (Store.SetPins(nil)), answers 204, and publishes the
// same "queue" event. A store error answers 409 with the store's
// message (SetPins(nil) cannot reject an id, so in practice it only
// fails on a store fault).
func (s *Server) handleQueueClear(w http.ResponseWriter, _ *http.Request) {
	if err := s.deps.Store.SetPins(nil); err != nil {
		httpError(w, http.StatusConflict, "%v", err)
		return
	}
	s.publishQueueEvent()
	w.WriteHeader(http.StatusNoContent)
}

// publishQueueEvent publishes the event that tells the other pages the
// ready order changed (card m5-6i). A nil Broker is fine.
func (s *Server) publishQueueEvent() {
	if s.deps.Broker != nil {
		s.deps.Broker.Publish(Event{Type: "queue"})
	}
}

// handleTaskHold serves POST /v1/tasks/{id}/hold (card m5-6j): the write
// behind the hold button — it takes the job out of the active queue and
// parks it held (Store.Hold, card m5-6d). The body is optional:
// {"reason":"..."} carries the owner's reason (the store trims it). 204
// on success, and it publishes Event{Type:"queue", JobID:id} when the
// Broker is set. Errors: unknown id 404 (the store's not-found, as the
// other task routes); 409 with the store's message when the job is not
// ready (parked, in flight or finished); 400 a body that is not JSON.
func (s *Server) handleTaskHold(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.Get(id); err != nil {
		notFound(w)
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	if err := s.deps.Store.Hold(id, in.Reason); err != nil {
		httpError(w, http.StatusConflict, "%v", err)
		return
	}
	s.publishTaskQueueEvent(id)
	w.WriteHeader(http.StatusNoContent)
}

// handleTaskRelease serves POST /v1/tasks/{id}/release (card m5-6j): the
// write behind the release button — it puts a held job back to ready
// (Store.Release, card m5-6d). 204 on success, and it publishes
// Event{Type:"queue", JobID:id} when the Broker is set. Unknown id 404; a
// job that is not held — ready, running, finished, or parked for another
// reason — is 409 with the store's message.
func (s *Server) handleTaskRelease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.Get(id); err != nil {
		notFound(w)
		return
	}
	if err := s.deps.Store.Release(id); err != nil {
		httpError(w, http.StatusConflict, "%v", err)
		return
	}
	s.publishTaskQueueEvent(id)
	w.WriteHeader(http.StatusNoContent)
}

// handleTaskPriority serves POST /v1/tasks/{id}/priority (card m5-6j):
// the write behind the change-priority buttons — it reclassifies the job
// through Store.SetOrder, keeping the job's current within-class
// Priority. The body is {"class":"fix"|"build"|"background"}: voice and
// chat are not store classes, so any other class (and bad JSON) is 400.
// Only a ready or parked job may change — a running, claimed or finished
// job's place is decided by its state, not by the owner's drag (409).
// 204 on success, and it publishes Event{Type:"queue", JobID:id} when the
// Broker is set. Unknown id 404.
func (s *Server) handleTaskPriority(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.deps.Store.Get(id)
	if err != nil {
		notFound(w)
		return
	}
	var in struct {
		Class string `json:"class"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	switch in.Class {
	case agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
	default:
		httpError(w, http.StatusBadRequest, "unknown class %q (want fix, build or background)", in.Class)
		return
	}
	if job.Status != agentjob.Ready && job.Status != agentjob.Parked {
		httpError(w, http.StatusConflict, "job %s is %s, only a ready or parked job may change priority", id, job.Status)
		return
	}
	if err := s.deps.Store.SetOrder(id, in.Class, job.Priority); err != nil {
		httpError(w, http.StatusInternalServerError, "set order: %v", err)
		return
	}
	s.publishTaskQueueEvent(id)
	w.WriteHeader(http.StatusNoContent)
}

// publishTaskQueueEvent publishes the queue event that names the job
// whose place changed (card m5-6j), so the other pages re-read the
// order. A nil Broker is fine.
func (s *Server) publishTaskQueueEvent(jobID string) {
	if s.deps.Broker != nil {
		s.deps.Broker.Publish(Event{Type: "queue", JobID: jobID})
	}
}
