// queue_write.go is the queue-order write endpoint (card m5-6i): POST
// /v1/queue/order is the write behind the drag — the owner re-ordered the
// ready list on the page, and this pins the order they dragged. DELETE
// /v1/queue/order clears every pin. The store side is SetPins (card
// m5-6c); each successful write publishes an Event{Type:"queue"} on the
// Broker so every other open page re-reads the order.
package api

import (
	"encoding/json"
	"io"
	"net/http"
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
