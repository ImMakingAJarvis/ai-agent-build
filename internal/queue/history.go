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
}

// RunSink mirrors the job lifecycle into a second store (the job_runs
// table, card pgq-11). History calls Start once when a job begins and
// Finish once when it ends (completed, failed or denied), each with the
// record as written to the jsonl. A sink never blocks the loop: its
// errors are its own to log — the interface returns nothing, and a
// panicking sink is recovered here so one bad row cannot kill a worker.
type RunSink interface {
	Start(rec JobRecord)
	Finish(rec JobRecord)
}

// History records job lifecycle events to a JSONL file.
type History struct {
	mu      sync.Mutex
	file    *os.File
	dir     string
	runSink RunSink
}

// SetRunSink installs the secondary sink (pgq-11). nil clears it; the
// jsonl stays the primary record either way.
func (h *History) SetRunSink(s RunSink) {
	h.mu.Lock()
	h.runSink = s
	h.mu.Unlock()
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
	}
	h.write(rec)
	h.callSink("start", func(s RunSink) { s.Start(rec) })
	return &rec
}

// Complete records that a job finished successfully.
func (h *History) Complete(rec *JobRecord) {
	h.mu.Lock()
	rec.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	start, _ := time.Parse(time.RFC3339, rec.StartedAt)
	rec.Duration = time.Since(start).Round(time.Millisecond).String()
	rec.Status = "completed"
	snap := *rec
	h.mu.Unlock()
	h.write(snap)
	log.Printf("history: job %s completed in %s (model=%s)", rec.ID, rec.Duration, rec.Model)
	h.callSink("finish", func(s RunSink) { s.Finish(snap) })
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
	snap := *rec
	h.mu.Unlock()
	h.write(snap)
	log.Printf("history: job %s failed after %s: %v", rec.ID, rec.Duration, err)
	h.callSink("finish", func(s RunSink) { s.Finish(snap) })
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
	snap := *rec
	h.mu.Unlock()
	h.write(snap)
	log.Printf("history: job %s denied (estimated cost=$%.4f)", rec.ID, estimatedCost)
	h.callSink("finish", func(s RunSink) { s.Finish(snap) })
}

// callSink runs the sink (if any) after the jsonl write. The sink errors
// are logged inside the sink itself; a panic here is recovered and logged
// so a broken secondary store can never take the worker down with it.
func (h *History) callSink(op string, fn func(RunSink)) {
	h.mu.Lock()
	sink := h.runSink
	h.mu.Unlock()
	if sink == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("history: run sink %s panicked: %v", op, r)
		}
	}()
	fn(sink)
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
