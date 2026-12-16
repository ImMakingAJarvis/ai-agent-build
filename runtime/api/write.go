// Package api is loopd's HTTP layer (M4.1). This file (card ELR-95,
// M4.1c) adds the write side: create a task, cancel it, and add a user
// message to its conversation. The approval endpoints moved to
// approvals.go with card m4-3d (ELR-109).
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// TaskRequest is the body of POST /v1/tasks: one task for the runtime.
type TaskRequest struct {
	Title        string   `json:"title"`
	Instructions string   `json:"instructions"`
	Branch       string   `json:"branch"`
	Workspace    string   `json:"workspace"`
	Acceptance   []string `json:"acceptance"`
	DependsOn    []string `json:"depends_on"`
}

// ErrConflict is wrapped by a Submit implementation when the task cannot
// be created because it conflicts with the store's state (card m4-2d
// adds the submit checks that produce it); the API answers 409.
var ErrConflict = errors.New("api: conflict")

// defaultSubmit is the Deps.Submit default (M4.1c): the task is added to
// the agentjob store as a ready loop job, then handed to the Submitter —
// the loop's Submit, wired by cmd/loopd — so the runtime picks it up. A
// nil Submitter (a Server built without a loop) leaves the job ready in
// the store. If the Submitter fails after the Ingest, the job stays ready
// and the error is returned: the Ingest is idempotent, so a retry cannot
// create a duplicate.
func (d Deps) defaultSubmit(req TaskRequest) (string, error) {
	id, err := newTaskID()
	if err != nil {
		return "", err
	}
	if _, err := d.Store.Ingest(agentjob.Spec{
		ID:           id,
		Title:        req.Title,
		Instructions: req.Instructions,
		Branch:       req.Branch,
		Workspace:    req.Workspace,
		Acceptance:   req.Acceptance,
		DependsOn:    req.DependsOn,
		Driver:       "loop",
		Class:        agentjob.ClassBuild,
		Source:       "api",
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		return "", err
	}
	if d.Submitter != nil {
		if err := d.Submitter(id); err != nil {
			return "", err
		}
	}
	return id, nil
}

// newTaskID builds a task id: "task-" + unix seconds + 8 hex chars of
// crypto/rand, so two requests in the same second cannot collide.
func newTaskID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("api: task id: %w", err)
	}
	return fmt.Sprintf("task-%d-%s", time.Now().Unix(), hex.EncodeToString(b[:])), nil
}

// handleCreateTask serves POST /v1/tasks: it creates the task through
// Deps.Submit. 201 {"id":..} on success; 400 on bad JSON or empty
// instructions; 409 when Submit returns an error wrapping ErrConflict
// (card m4-2d adds those checks); 500 on any other Submit error.
func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var req TaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	if strings.TrimSpace(req.Instructions) == "" {
		httpError(w, http.StatusBadRequest, "instructions must not be empty")
		return
	}
	id, err := s.deps.Submit(req)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			httpError(w, http.StatusConflict, "conflict: %v", err)
			return
		}
		httpError(w, http.StatusInternalServerError, "submit: %v", err)
		return
	}
	// Card m9-2a: the task entered the runtime — publish it, with its
	// title, so a durable event feed can follow it.
	if s.deps.PublishEvent != nil {
		s.deps.PublishEvent("task.submitted", id, map[string]string{"title": req.Title})
	}
	b, err := s.redacted(map[string]any{"id": id})
	if err != nil {
		httpError(w, http.StatusInternalServerError, "encode: %v", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if _, err := w.Write(b); err != nil {
		// The client went away; there is nothing left to do.
	}
}

// handleCancel serves POST /v1/tasks/{id}/cancel: it cancels every
// running op of the job through the Runner, then takes the job to the
// then-state (card ELR-114) — and the same cancel cascades to the whole
// task tree: every descendant lands in the same then-state (card
// m8-4f). The optional body is
// {"then": "stop" | "pause" | "restart"}; an empty body is a plain
// cancel (stop). stop parks the job — the store's parked status (the
// plan's "stopped/parked"): out of the active queue, its ready
// dependents dep-blocked by the sweep — pause leaves it paused, restart
// re-queues it ready. The then-states go through the store's signal
// methods (Store.Stop/Pause/Restart); a job those methods do not reach
// — one that has not started yet (ready, claimed or waiting) — takes
// the target status directly, so a signal never misses. Unknown id is
// 404; a job that is already stopped or finished is a 200 no-op — a
// cancel that lands after a clean finish must not touch a done, failed
// or skipped job (Store.Stop's rule) — the same rule applies to every
// descendant in the cascade; an unknown then is 400.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.Get(id); err != nil {
		notFound(w)
		return
	}
	then := "stop"
	if r.Body != nil && r.Body != http.NoBody {
		var body struct {
			Then string `json:"then"`
		}
		if derr := json.NewDecoder(r.Body).Decode(&body); derr != nil {
			if !errors.Is(derr, io.EOF) {
				httpError(w, http.StatusBadRequest, "bad request body: %v", derr)
				return
			}
		} else if body.Then != "" {
			then = body.Then
		}
	}
	var target string
	switch then {
	case "stop":
		target = agentjob.Parked
	case "pause":
		target = agentjob.Paused
	case "restart":
		target = agentjob.Ready
	default:
		httpError(w, http.StatusBadRequest, "unknown then %q (want stop, pause or restart)", then)
		return
	}
	if err := s.cancelJob(id, target); err != nil {
		httpError(w, http.StatusInternalServerError, "cancel: %v", err)
		return
	}
	// The cancel cascades to the whole task tree (card m8-4f): walk the
	// descendants breadth-first and cancel each one with the same
	// target. cancelJob no-ops a job that is already stopped or
	// finished, so a cancel that lands after a clean finish touches
	// nothing; seen keeps a corrupt parent link from looping the walk.
	queue := []string{id}
	seen := map[string]bool{id: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		kids, err := s.deps.Store.Children(cur)
		if err != nil {
			httpError(w, http.StatusInternalServerError, "children: %v", err)
			return
		}
		for _, k := range kids {
			if seen[k.ID] {
				continue
			}
			seen[k.ID] = true
			queue = append(queue, k.ID)
			if err := s.cancelJob(k.ID, target); err != nil {
				httpError(w, http.StatusInternalServerError, "cancel: %v", err)
				return
			}
		}
	}
	job, err := s.deps.Store.Get(id)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "get: %v", err)
		return
	}
	s.writeJSON(w, map[string]any{"id": id, "status": job.Status})
}

// cancelJob cancels one job of a cancel: it cancels every running op of
// the job through the Runner, then lands the job in the target status
// (card m8-4f). target is the then-state — Parked (stop), Paused (pause)
// or Ready (restart) — reached through the store's signal methods
// (Stop/Pause/Restart) with a direct SetStatus fallback, so a signal
// never misses a job the method does not reach. An unknown job is an
// error; a job that is already parked, done, failed or skipped is a
// no-op.
func (s *Server) cancelJob(id string, target string) error {
	job, err := s.deps.Store.Get(id)
	if err != nil {
		return err
	}
	if s.deps.Runner != nil {
		jobOps, err := s.deps.Store.Ops(id)
		if err != nil {
			return err
		}
		for _, op := range jobOps {
			if op.Status == agentjob.OpRunning {
				s.deps.Runner.Cancel(op.ID)
			}
		}
	}
	switch job.Status {
	case agentjob.Parked, agentjob.Done, agentjob.Failed, agentjob.Skipped:
		// Already stopped or finished: the cancel changes nothing.
		return nil
	default:
		// Lands the job in the target status: the store's signal method
		// first, then the real status is checked and a direct SetStatus
		// finishes the job at the target when the method did not reach
		// it — Stop/Pause refuse a job that is not running, and Restart
		// silently no-ops on one.
		switch target {
		case agentjob.Parked:
			_ = s.deps.Store.Stop(id)
		case agentjob.Paused:
			_ = s.deps.Store.Pause(id)
		case agentjob.Ready:
			_ = s.deps.Store.Restart(id)
		}
		cur, err := s.deps.Store.Get(id)
		if err != nil {
			return err
		}
		switch cur.Status {
		case target, agentjob.Parked, agentjob.Done, agentjob.Failed, agentjob.Skipped:
			// Already at the target — or finished while the signal was
			// in flight: leave it where it is.
			return nil
		}
		st := cur.State
		st.Status = target
		return s.deps.Store.SetStatus(id, st)
	}
}

// handleAddMessage serves POST /v1/tasks/{id}/messages: {"text":..} is
// appended to the job's conversation log (messages.jsonl) as a user
// message — the same shape loop.Submit records the instructions with.
// 200 with the message's seq; 400 on bad JSON or empty text; 404 for an
// unknown job (appending would create a phantom job directory).
func (s *Server) handleAddMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		httpError(w, http.StatusBadRequest, "text must not be empty")
		return
	}
	id := r.PathValue("id")
	if _, err := s.deps.Store.Get(id); err != nil {
		notFound(w)
		return
	}
	content, err := json.Marshal(body.Text)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "encode text: %v", err)
		return
	}
	msgs, err := s.deps.Store.AppendMessages(id, agentjob.LoopMessage{
		Role:    "user",
		Content: content,
	})
	if err != nil {
		httpError(w, http.StatusInternalServerError, "append message: %v", err)
		return
	}
	// Card m9-2a: the user message is part of the task's lifecycle feed.
	if s.deps.PublishEvent != nil {
		s.deps.PublishEvent("user.message", id, map[string]string{"text": body.Text})
	}
	// Card C1: the message may wake a job waiting on the user. The hook
	// only logs: the message is already stored and published, so a
	// failed wake must not fail the request.
	if s.deps.OnUserMessage != nil {
		if err := s.deps.OnUserMessage(id); err != nil {
			log.Printf("loopd: act on user message %s: %v", id, err)
		}
	}
	s.writeJSON(w, map[string]any{"seq": msgs[0].Seq})
}
