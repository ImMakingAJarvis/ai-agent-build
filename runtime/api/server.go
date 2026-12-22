// Package api is loopd's HTTP layer (M4.1). Card ELR-93 (M4.1a) added the
// token loader and the bearer-token guard; card ELR-94 (M4.1b) adds the
// Server: the read side of the API — a job's spec, state and ops, its
// conversation log, and the runtime's state. Every string in a served
// message or log passes the Redactor before it is written to the response
// (edge case 2026-11-24): no endpoint returns raw text.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/secrets"
)

// Deps is what the Server needs to serve the read side (M4.1b) and the
// write side (M4.1c): the job store (specs, states, ops, messages), the
// op runner (which ops are live right now), the Redactor, the bearer
// token for the Guard, the version string the daemon was built with (a
// later card serves it), and Submit — the POST /v1/tasks creation path.
// Submitter is what the default Submit hands the new task id to (the
// loop's Submit, wired by cmd/loopd).
type Deps struct {
	Store    *agentjob.Store
	Runner   *ops.Runner
	Redactor *redact.Redactor
	Token    string
	Version  string
	// Submit creates a task from POST /v1/tasks (M4.1c). nil means the
	// default: Ingest the task as a ready loop job, then Submitter(id).
	// Card m4-2d wraps it with the submit checks.
	Submit func(TaskRequest) (string, error)
	// Submitter hands a new task id to the runtime (loop.Submit); nil
	// leaves the job ready in the store.
	Submitter func(jobID string) error
	// Broker is the event stream (M4.1d): GET /v1/events serves its
	// events as server-sent events. nil answers 503; card m4-1f builds
	// it and wires the loop's events into Publish.
	Broker *Broker
	// Drainer is the drain state (M4.1e): Draining() reads it and POST
	// /v1/drain calls its Begin. nil reports not draining and answers
	// 503 on /v1/drain; card m4-1f builds one and passes it in.
	Drainer *Drainer
	// OwnerDiscordID is the owner's Discord id (the loopd config's
	// owner_discord_id): a POST /v1/tasks/{id}/approvals decided_by of
	// the form discord:<id> must name it, or the decision is 403 (card
	// ELR-109, M4.3d). Empty accepts no discord id.
	OwnerDiscordID string
	// OnApprovalDecided acts on a recorded decision (card ELR-109): the
	// loop's HandleApprovalDecided, wired by cmd/loopd. nil records the
	// decision without acting on it.
	OnApprovalDecided func(jobID, approvalID string) error
	// OnUserMessage acts on a user message the API appended to a job's
	// conversation (card C1, chat-first): the loop's HandleUserMessage,
	// wired by cmd/loopd. It wakes a job waiting on the user; a nil hook
	// records the message without acting on it.
	OnUserMessage func(jobID string) error
	// Slots maps each engine slot to the job it is warm for (card ELR-125,
	// M4.8b): slot.Manager.Warm, wired by cmd/loopd. GET /v1/overview
	// serves it sorted by slot id; nil answers the empty list.
	Slots func() map[int]string
	// Models lists the models the engine serves (card ELR-125): cmd/loopd
	// wires it to GET <engine url>/v1/models. GET /v1/overview serves it;
	// nil answers the empty list.
	Models func(ctx context.Context) []ModelInfo
	// Alerts adds daemon-level alerts to GET /v1/overview (card ELR-125) —
	// e.g. the "engine unreachable" alert cmd/loopd raises when its
	// /v1/models fetch fails. nil adds none; the built-in alerts (draining,
	// a lost op, an approval past its remind time) are computed regardless.
	Alerts func() []Alert
	// Queue reads the ready order with a reason per task (card m5-6g):
	// GET /v1/queue serves it. cmd/loopd wires it to Loop.Queue (card
	// m5-6j); nil answers an empty queue.
	Queue func() ([]sched.Entry, error)
	// Chat answers POST /v1/chat (card m5-5g): one streamed chat turn,
	// mapped from the OpenAI chat-completions body (chat.go). cmd/loopd
	// wires it to Loop.Chat, mapping loop.ErrChatBusy onto ErrChatBusy
	// (card m5-5i). nil answers 503 {"error":"chat is not served"}.
	Chat func(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error
	// ChatMaxBytes caps the POST /v1/chat body (card m5-5g); 0 means
	// the default of 262144.
	ChatMaxBytes int64
	// Suspender is the model the loop drives (cards m6-2i, m6-2j): POST
	// /v1/models/{id}/suspend calls its Suspend, POST
	// /v1/models/{id}/resume its Resume, and GET
	// /v1/models/{id}/state reads its Suspended. The interface is this
	// package's (models.go) so the api package never imports
	// runtime/loop — cmd/loopd adapts loop.Loop to it (card m6-2k).
	// nil answers 503 on the suspend, resume and state routes.
	Suspender Suspender
	// History is the finished-jobs feed (card m9-6c): GET /v1/history
	// answers the most recent done and failed jobs, at most the requested
	// limit. cmd/loopd wires it to HistoryFromStore over the job store;
	// nil answers 503.
	History func(limit int) (History, error)
	// Conns is the topology feed (card m9-6d): GET /v1/connections
	// answers the hook's nodes and edges snapshot. cmd/loopd wires it
	// (card m9-6e); nil answers just the loopd node.
	Conns func() Conns
	// ConfigPath is the loopd config file the API serves and replaces
	// (card m9-6i): GET /v1/config answers its contents with a
	// parse-and-validate verdict, POST /v1/config replaces it once the
	// posted yaml parses and validates. cmd/loopd passes the path the
	// config was loaded from; empty answers 503 on both routes.
	ConfigPath string
	// PublishEvent emits a loop event for a task the API created or
	// touched (card m9-2a): handleCreateTask publishes
	// "task.submitted" with the task's title, handleAddMessage
	// publishes "user.message" with the message text. cmd/loopd wires
	// it to the same fan-out as the loop's Publish (SSE broker and,
	// when the broker is configured, the durable loop.events queue);
	// nil emits nothing.
	PublishEvent func(typ, jobID string, data map[string]string)

	// Secrets is loopd's secrets store (card m9-6l): the /v1/secrets
	// routes list, add and remove through it, and never return a value.
	// Nil means the store is not wired — the routes then answer 503.
	Secrets *secrets.Store
}

// Server is loopd's HTTP server: the read and write sides of the API
// behind the bearer-token Guard.
type Server struct {
	deps Deps
}

// New builds a Server from its dependencies, installing the default
// Submit (write.go) when none is given.
func New(d Deps) *Server {
	if d.Submit == nil {
		d.Submit = d.defaultSubmit
	}
	return &Server{deps: d}
}

// Version returns the version string the server was built with.
func (s *Server) Version() string { return s.deps.Version }

// Draining reports whether the server is draining: it accepts no new work
// and lets running work finish (M4.1e). It reads the Drainer from Deps;
// a server without one never drains.
func (s *Server) Draining() bool {
	if s.deps.Drainer == nil {
		return false
	}
	return s.deps.Drainer.Draining()
}

// Handler returns the server's root handler: a ServeMux with the read
// routes (M4.1b) and the write routes (M4.1c), wrapped in the
// bearer-token Guard (ELR-93) — /healthz passes without a token, every
// /v1 route requires one.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /v1/state", s.handleState)
	mux.HandleFunc("POST /v1/drain", s.handleDrain)
	mux.HandleFunc("GET /v1/events", s.handleEvents)
	mux.HandleFunc("GET /v1/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("GET /v1/tasks/{id}/messages", s.handleMessages)
	mux.HandleFunc("POST /v1/tasks", s.handleCreateTask)
	mux.HandleFunc("POST /v1/tasks/{id}/cancel", s.handleCancel)
	mux.HandleFunc("POST /v1/tasks/{id}/hold", s.handleTaskHold)
	mux.HandleFunc("POST /v1/tasks/{id}/release", s.handleTaskRelease)
	mux.HandleFunc("POST /v1/tasks/{id}/priority", s.handleTaskPriority)
	mux.HandleFunc("POST /v1/tasks/{id}/messages", s.handleAddMessage)
	mux.HandleFunc("POST /v1/tasks/{id}/approvals", s.handleApprovals)
	mux.HandleFunc("GET /v1/tasks/{id}/approvals", s.handleListApprovals)
	mux.HandleFunc("GET /v1/overview", s.handleOverview)
	mux.HandleFunc("GET /v1/waiting", s.handleWaiting)
	mux.HandleFunc("GET /v1/queue", s.handleQueue)
	mux.HandleFunc("GET /v1/history", s.handleHistory)
	mux.HandleFunc("GET /v1/connections", s.handleConnections)
	mux.HandleFunc("GET /v1/config", s.handleGetConfig)
	mux.HandleFunc("POST /v1/config", s.handlePostConfig)
	mux.HandleFunc("GET /v1/secrets", s.handleListSecrets)
	mux.HandleFunc("POST /v1/secrets", s.handleAddSecret)
	mux.HandleFunc("DELETE /v1/secrets/{name}", s.handleRemoveSecret)
	mux.HandleFunc("POST /v1/queue/order", s.handleQueueOrder)
	mux.HandleFunc("DELETE /v1/queue/order", s.handleQueueClear)
	mux.HandleFunc("POST /v1/chat", s.handleChat)
	mux.HandleFunc("POST /v1/models/{id}/suspend", s.handleSuspend)
	mux.HandleFunc("POST /v1/models/{id}/resume", s.handleResume)
	mux.HandleFunc("GET /v1/models/{id}/state", s.handleModelState)
	return Guard(s.deps.Token, mux)
}

// handleHealthz answers the probe: 200 and the text ok (specs/loopd.md).
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte("ok")); err != nil {
		// The client went away; there is nothing left to do.
	}
}

// handleGetTask serves GET /v1/tasks/{id}: the job's spec and state (Job
// embeds both, so one object carries both) plus its ops. An unknown id is
// 404 {"error":"not found"}.
func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.deps.Store.Get(id)
	if err != nil {
		notFound(w)
		return
	}
	jobOps, err := s.deps.Store.Ops(id)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "ops: %v", err)
		return
	}
	if jobOps == nil {
		jobOps = []agentjob.LoopOp{}
	}
	s.writeJSON(w, map[string]any{"job": job, "ops": jobOps})
}

// handleMessages serves GET /v1/tasks/{id}/messages: the job's
// conversation log (messages.jsonl) as a JSON array. A job with no log
// yet is an empty array; an unknown job is 404.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.Get(id); err != nil {
		notFound(w)
		return
	}
	msgs, err := s.deps.Store.Messages(id)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "messages: %v", err)
		return
	}
	out := make([]any, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m)
	}
	s.writeJSON(w, out)
}

// handleState serves GET /v1/state: the draining flag (the Drainer,
// M4.1e), the ops running now, and the job counts by status.
func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	jobs, err := s.deps.Store.List()
	if err != nil {
		httpError(w, http.StatusInternalServerError, "list jobs: %v", err)
		return
	}
	counts := make(map[string]int)
	for _, j := range jobs {
		counts[j.Status]++
	}
	running, err := s.runningOps()
	if err != nil {
		httpError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.writeJSON(w, map[string]any{
		"draining":    s.Draining(),
		"running_ops": running,
		"jobs":        counts,
	})
}

// handleDrain serves POST /v1/drain (M4.1e): it starts the drain and
// answers at once with the flag and the ops still running — it does not
// wait for them, that is what Drainer.Wait is for. A server without a
// Drainer answers 503.
func (s *Server) handleDrain(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Drainer == nil {
		httpError(w, http.StatusServiceUnavailable, "drain not wired")
		return
	}
	s.deps.Drainer.Begin()
	running, err := s.runningOps()
	if err != nil {
		httpError(w, http.StatusInternalServerError, "%v", err)
		return
	}
	s.writeJSON(w, map[string]any{"draining": true, "running_ops": running})
}

// runningOps joins the Runner's live ops to the store's running ops:
// one {"job": id, "op": id} per live running op, sorted by job then op.
func (s *Server) runningOps() ([]map[string]string, error) {
	jobs, err := s.deps.Store.List()
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	running := []map[string]string{}
	if s.deps.Runner != nil {
		// The Runner knows which ops are live but not which job they
		// belong to; the store is the join. An op id is not job-scoped
		// (accept-1 exists in every job with acceptance commands), so
		// the match needs the store's running status as well as the id.
		live := make(map[string]bool)
		for _, opID := range s.deps.Runner.Running() {
			live[opID] = true
		}
		for _, j := range jobs {
			jobOps, err := s.deps.Store.Ops(j.ID)
			if err != nil {
				return nil, fmt.Errorf("ops %s: %w", j.ID, err)
			}
			for _, op := range jobOps {
				if live[op.ID] && op.Status == agentjob.OpRunning {
					running = append(running, map[string]string{"job": j.ID, "op": op.ID})
				}
			}
		}
		sort.Slice(running, func(a, b int) bool {
			if running[a]["job"] != running[b]["job"] {
				return running[a]["job"] < running[b]["job"]
			}
			return running[a]["op"] < running[b]["op"]
		})
	}
	return running, nil
}

// writeJSON redacts v (every string through the Redactor) and writes it
// as a JSON response.
func (s *Server) writeJSON(w http.ResponseWriter, v any) {
	b, err := s.redacted(v)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "encode: %v", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(b); err != nil {
		// The client went away; there is nothing left to do.
	}
}

// redacted marshals v to JSON, applies the Redactor to every string in
// the value, and re-marshals it. The round trip through a generic value
// is what lets one walker cover structs, maps and nested content alike.
func (s *Server) redacted(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(b, &generic); err != nil {
		return nil, err
	}
	return json.Marshal(s.redactValue(generic))
}

// redactValue applies the Redactor to every string inside a decoded JSON
// value (the shapes encoding/json unmarshals into: map, slice, string,
// float64, bool, nil) and returns the value. A nil Redactor is a no-op
// (Apply on a nil *Redactor returns its input).
func (s *Server) redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = s.redactValue(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = s.redactValue(val)
		}
		return t
	case string:
		return s.deps.Redactor.Apply(t)
	default:
		return v
	}
}

// notFound answers 404 {"error":"not found"}.
func notFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	if _, err := io.WriteString(w, `{"error":"not found"}`); err != nil {
		// The client went away; there is nothing left to do.
	}
}

// httpError answers a JSON error body with code.
func httpError(w http.ResponseWriter, code int, format string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if _, err := fmt.Fprintf(w, `{"error":%q}`, fmt.Sprintf(format, args...)); err != nil {
		// The client went away; there is nothing left to do.
	}
}
