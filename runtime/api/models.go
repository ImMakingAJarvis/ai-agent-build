// models.go is the model-suspend side of the API (card m6-2i): POST
// /v1/models/{id}/suspend — the HTTP write that suspends the model the
// loop drives. It calls the loop's Suspend (cards m6-2e, m6-2f) through
// the Suspender interface defined here, so this package must not import
// runtime/loop: cmd/loopd adapts loop.Loop to it (card m6-2k).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Suspender is the model a suspend request acts on (card m6-2i): the
// loop's Suspend, Resume and Suspended (cards m6-2e, m6-2g) behind an
// interface this package owns — cmd/loopd adapts loop.Loop to it
// (card m6-2k), and the api package never imports runtime/loop.
type Suspender interface {
	// ModelID is the model's id: the {id} of POST /v1/models/{id}/suspend.
	ModelID() string
	// Suspend stops the model (card m6-2e/f); grace is how long a
	// running tick may finish before it is preempted, and grace < 0
	// means the adapter's default (config.SuspendGraceMs). An error
	// whose text starts "loop: tick did not stop" means the tick did
	// not end in time: the model is already marked suspended and the
	// caller may retry.
	Suspend(ctx context.Context, grace time.Duration) (SuspendOut, error)
	// Resume undoes Suspend (card m6-2g).
	Resume(ctx context.Context) (ResumeOut, error)
	// Suspended reports the model's marker in the store.
	Suspended() bool
}

// SuspendOut is the body of a successful POST /v1/models/{id}/suspend
// (cards m6-2e, m6-2f): Parked the ready jobs moved to waiting on the
// model, Preempted the job whose running tick was cut ("" when no tick
// was cut), Snapshots the jobs whose warm cache was saved to a
// snapshot.
type SuspendOut struct {
	Parked    []string `json:"parked"`
	Preempted string   `json:"preempted"`
	Snapshots []string `json:"snapshots"`
}

// ResumeOut is what a resume released (card m6-2g): Released the
// waiting jobs set ready and submitted, StillWaiting the ones that stay
// waiting.
type ResumeOut struct {
	Released     []string `json:"released"`
	StillWaiting []string `json:"still_waiting"`
}

// handleSuspend serves POST /v1/models/{id}/suspend (card m6-2i): it
// suspends the model through Deps.Suspender. The body is optional,
// {"grace_ms": n} — how long a running tick may finish before it is
// preempted; an absent body (or absent grace_ms) uses the Suspender's
// default: the handler passes grace -1 and the adapter substitutes
// config.SuspendGraceMs. Errors: a server without a Suspender 503; a
// {id} that is not Suspender.ModelID() 404; a bad body or a negative
// grace_ms 400; a Suspend error whose text starts "loop: tick did not
// stop" 504 with the message (the marker stays set, the caller may
// retry); any other error 500. Success answers 200 with SuspendOut and
// publishes Event{Type:"model", Data:id} on the Broker when one is set.
func (s *Server) handleSuspend(w http.ResponseWriter, r *http.Request) {
	if s.deps.Suspender == nil {
		httpError(w, http.StatusServiceUnavailable, "suspend not wired")
		return
	}
	id := r.PathValue("id")
	if id != s.deps.Suspender.ModelID() {
		notFound(w)
		return
	}
	var body struct {
		GraceMs *int64 `json:"grace_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	// Absent body or absent grace_ms: the Suspender's default grace.
	grace := time.Duration(-1)
	if body.GraceMs != nil {
		if *body.GraceMs < 0 {
			httpError(w, http.StatusBadRequest, "grace_ms must not be negative")
			return
		}
		grace = time.Duration(*body.GraceMs) * time.Millisecond
	}
	out, err := s.deps.Suspender.Suspend(r.Context(), grace)
	if err != nil {
		if strings.HasPrefix(err.Error(), "loop: tick did not stop") {
			httpError(w, http.StatusGatewayTimeout, "%v", err)
			return
		}
		httpError(w, http.StatusInternalServerError, "suspend: %v", err)
		return
	}
	data, _ := json.Marshal(id)
	if s.deps.Broker != nil {
		s.deps.Broker.Publish(Event{Type: "model", Data: data})
	}
	s.writeJSON(w, out)
}
