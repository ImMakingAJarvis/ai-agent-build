// Package queue provides job history recording: start, finish, model, duration.
package queue

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// JobRecord is persisted to disk for every job the worker handles.
type JobRecord struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Source    string `json:"source"`
	Model     string `json:"model"`
	UseLocal bool   `json:"use_local"`
	Queue     string `json:"queue"`
	StartedAt string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Duration  string `json:"duration,omitempty"`
	Status    string `json:"status"` // running, completed, failed, denied
	Error     string `json:"error,omitempty"`
	// Cost fields (populated for API-dispatched jobs).
	EstimatedCost float64 `json:"estimated_cost,omitempty"` // $ estimated before dispatch
	ActualCost    float64 `json:"actual_cost,omitempty"`    // $ billed after dispatch
	// Power fields (populated for local agent jobs): energy sampled from
	// the GPU while the job ran, at the configured $/kWh rate.
	Kwh       float64 `json:"kwh,omitempty"`
	PowerCost float64 `json:"power_cost,omitempty"`
	InputTokens   int     `json:"input_tokens,omitempty"`     // estimated input tokens
	OutputTokens  int     `json:"output_tokens,omitempty"`    // estimated output tokens
	// Agent jobs and stored text output.
	Kind    string `json:"kind,omitempty"`
	Title   string `json:"title,omitempty"`
	Driver  string `json:"driver,omitempty"`
	PRURL   string `json:"pr_url,omitempty"`
	Summary string `json:"summary,omitempty"`
	// Owner is the user the agent job belonged to (mu-3); empty on records
	// written before the field existed — readers fall back to nathan.
	Owner string `json:"owner,omitempty"`
	// Attempt is the delivery attempt this round belongs to (queue.Message
	// .Attempt); 1 for a first delivery, 0 when the producer never set one.
	Attempt int `json:"attempt,omitempty"`
}

// RunRecord is one round's entry in a run ledger (the job_runs table). It
// carries the same values History writes to jobs.jsonl, in the shape a
// database wants: real timestamps instead of RFC3339 strings, and a numeric
// duration.
type RunRecord struct {
	JobID      string
	Attempt    int
	Lane       string
	Model      string
	StartedAt  time.Time
	FinishedAt time.Time
	Outcome    string // running, completed, failed, denied
	DurationMS int64
	CostUSD    float64
	Error      string
}

// RunSink receives round lifecycle records so they can be stored outside
// jobs.jsonl (e.g. a job_runs table). Start is called once when a round
// begins; Finish once when it completes, fails or is denied.
//
// The sink is a mirror, never the ledger: jobs.jsonl stays the primary
// record. A sink that errors is logged once and ignored — it must not fail
// or abort the round. A nil RunSink (the default) means no ledger.
//
// Calls are made outside History's lock (a slow sink must not stall the
// job loop), so an implementation shared by several lanes has to serialise
// its own writes.
type RunSink interface {
	Start(RunRecord) error
	Finish(RunRecord) error
}

// History records job lifecycle events to a JSONL file.
type History struct {
	mu   sync.Mutex
	file *os.File
	dir  string
	sink RunSink
	// sinkErrSeen holds sink error messages already logged, so a sink that
	// is down logs one line instead of one per job.
	sinkErrSeen map[string]bool
}

// NewHistory opens (or creates) a JSONL file for job records.
// The file is written to ~/.local/share/jarvis/jobs.jsonl by default.
func NewHistory() (*History, error) {
	dir := os.Getenv("JARVIS_DATA_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/home/agent"
		}
		dir = filepath.Join(home, ".local", "share", "jarvis")
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", dir, err)
	}

	path := filepath.Join(dir, "jobs.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("open jobs log %s: %w", path, err)
	}

	return &History{file: f, dir: dir}, nil
}

// Close flushes and closes the history file.
func (h *History) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.file != nil {
		h.file.Close()
	}
}

// Start records that a job has begun execution.
func (h *History) Start(msg Message, model string, useLocal bool, queue string) *JobRecord {
	rec := JobRecord{
		ID:        msg.ID,
		Type:      msg.Type,
		Source:    msg.Source,
		Model:     model,
		UseLocal:  useLocal,
		Queue:     queue,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Status:    "running",
		Attempt:   msg.Attempt,
	}
	h.write(rec)
	h.sinkStart(&rec)
	return &rec
}

// SetRunSink installs the run ledger the round lifecycle is mirrored to.
// A nil sink clears it: History then only writes jobs.jsonl, as before.
func (h *History) SetRunSink(s RunSink) {
	h.mu.Lock()
	h.sink = s
	h.mu.Unlock()
}

// runRecord maps a JobRecord onto the ledger shape. The outcome defaults to
// the record's own status; the caller may override it.
func runRecord(rec *JobRecord, outcome string) RunRecord {
	start, _ := time.Parse(time.RFC3339, rec.StartedAt)
	finish, _ := time.Parse(time.RFC3339, rec.FinishedAt)
	var ms int64
	if !start.IsZero() && !finish.IsZero() {
		ms = finish.Sub(start).Milliseconds()
	}
	lane := rec.Driver
	if lane == "" {
		lane = rec.Queue // no driver named: the queue is the only lane there is
	}
	cost := rec.ActualCost
	if cost == 0 {
		cost = rec.EstimatedCost // denied rounds are costed before dispatch
	}
	if outcome == "" {
		outcome = rec.Status
	}
	return RunRecord{
		JobID:      rec.ID,
		Attempt:    rec.Attempt,
		Lane:       lane,
		Model:      rec.Model,
		StartedAt:  start,
		FinishedAt: finish,
		Outcome:    outcome,
		DurationMS: ms,
		CostUSD:    cost,
		Error:      rec.Error,
	}
}

// sinkStart mirrors a round's opening record. Called with the record's own
// status ("running").
func (h *History) sinkStart(rec *JobRecord) {
	s := h.currentSink()
	if s == nil {
		return
	}
	if err := s.Start(runRecord(rec, rec.Status)); err != nil {
		h.noteSinkErr("start", err)
	}
}

// sinkFinish mirrors a finished round (completed, failed or denied).
func (h *History) sinkFinish(rec *JobRecord) {
	s := h.currentSink()
	if s == nil {
		return
	}
	if err := s.Finish(runRecord(rec, rec.Status)); err != nil {
		h.noteSinkErr("finish", err)
	}
}

func (h *History) currentSink() RunSink {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sink
}

// noteSinkErr logs a sink failure once per distinct message. The round is
// never failed over the ledger.
func (h *History) noteSinkErr(op string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sinkErrSeen == nil {
		h.sinkErrSeen = map[string]bool{}
	}
	if h.sinkErrSeen[err.Error()] {
		return
	}
	h.sinkErrSeen[err.Error()] = true
	log.Printf("history: run sink %s: %v (jobs.jsonl is still the ledger)", op, err)
}

// Complete records that a job finished successfully.
func (h *History) Complete(rec *JobRecord) {
	h.mu.Lock()
	rec.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	start, _ := time.Parse(time.RFC3339, rec.StartedAt)
	rec.Duration = time.Since(start).Round(time.Millisecond).String()
	rec.Status = "completed"
	h.mu.Unlock()
	h.write(*rec)
	h.sinkFinish(rec)
	log.Printf("history: job %s completed in %s (model=%s)", rec.ID, rec.Duration, rec.Model)
}

// Fail records that a job failed.
func (h *History) Fail(rec *JobRecord, err error) {
	h.mu.Lock()
	rec.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	start, _ := time.Parse(time.RFC3339, rec.StartedAt)
	rec.Duration = time.Since(start).Round(time.Millisecond).String()
	rec.Status = "failed"
	if err != nil {
		rec.Error = err.Error()
	}
	h.mu.Unlock()
	h.write(*rec)
	h.sinkFinish(rec)
	log.Printf("history: job %s failed after %s: %v", rec.ID, rec.Duration, err)
}

// Denied records that a job was blocked by the approval gate due to cost.
func (h *History) Denied(rec *JobRecord, estimatedCost float64) {
	h.mu.Lock()
	rec.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	start, _ := time.Parse(time.RFC3339, rec.StartedAt)
	rec.Duration = time.Since(start).Round(time.Millisecond).String()
	rec.Status = "denied"
	rec.EstimatedCost = estimatedCost
	rec.Error = "estimated cost exceeds threshold"
	h.mu.Unlock()
	h.write(*rec)
	h.sinkFinish(rec)
	log.Printf("history: job %s denied (estimated cost=$%.4f)", rec.ID, estimatedCost)
}

// Parked records that a job was put back on its queue without completing —
// typically because its engine is down (a swap window or a redeploy), so
// the failure is not the job's. The republished copy runs later; a Parked
// record is not a failure.
func (h *History) Parked(rec *JobRecord, err error, park int) {
	h.mu.Lock()
	rec.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	start, _ := time.Parse(time.RFC3339, rec.StartedAt)
	rec.Duration = time.Since(start).Round(time.Millisecond).String()
	rec.Status = "parked"
	rec.Error = fmt.Sprintf("parked (%d): %v", park, err)
	h.mu.Unlock()
	h.write(*rec)
	log.Printf("history: job %s parked after %s (park %d): %v", rec.ID, rec.Duration, park, err)
}

func (h *History) write(rec JobRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	data, err := json.Marshal(rec)
	if err != nil {
		log.Printf("history: marshal record %s: %v", rec.ID, err)
		return
	}
	_, err = h.file.Write(append(data, '\n'))
	if err != nil {
		log.Printf("history: write record %s: %v", rec.ID, err)
	}
}

// Path returns the path to the jobs JSONL file.
func (h *History) Path() string {
	return filepath.Join(h.dir, "jobs.jsonl")
}

// Dir returns the data directory (jobs.jsonl and the job store live here).
func (h *History) Dir() string { return h.dir }
