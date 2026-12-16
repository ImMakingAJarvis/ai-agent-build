package queue

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

// fakeSink is an in-memory RunSink: it keeps every record it is handed.
type fakeSink struct {
	mu       sync.Mutex
	started  []RunRecord
	finished []RunRecord
	err      error // returned by both methods when set
}

func (s *fakeSink) Start(rec RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = append(s.started, rec)
	return s.err
}

func (s *fakeSink) Finish(rec RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = append(s.finished, rec)
	return s.err
}

// newTestHistory returns a History writing into a temp dir.
func newTestHistory(t *testing.T) *History {
	t.Helper()
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	h, err := NewHistory()
	if err != nil {
		t.Fatalf("NewHistory: %v", err)
	}
	t.Cleanup(h.Close)
	return h
}

// readRecords reads back the JSONL History wrote.
func readRecords(t *testing.T, h *History) []JobRecord {
	t.Helper()
	data, err := os.ReadFile(h.Path())
	if err != nil {
		t.Fatalf("read %s: %v", h.Path(), err)
	}
	var recs []JobRecord
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		var r JobRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("unmarshal %q: %v", line, err)
		}
		recs = append(recs, r)
	}
	return recs
}

// TestRunSink asserts one Start/Complete cycle reaches the sink as exactly
// one Start and one Finish carrying the same job id and attempt as the
// jobs.jsonl line.
func TestRunSink(t *testing.T) {
	h := newTestHistory(t)
	sink := &fakeSink{}
	h.SetRunSink(sink)

	msg := Message{ID: "job-1", Type: "fix", Source: "cli", Attempt: 2}
	rec := h.Start(msg, "jarvis-brain", false, "fix")
	h.Complete(rec)

	if len(sink.started) != 1 {
		t.Fatalf("sink got %d Start calls, want 1", len(sink.started))
	}
	if len(sink.finished) != 1 {
		t.Fatalf("sink got %d Finish calls, want 1", len(sink.finished))
	}

	got := sink.started[0]
	if got.JobID != rec.ID || got.JobID != "job-1" {
		t.Errorf("Start job id = %q, want %q", got.JobID, "job-1")
	}
	if got.Attempt != msg.Attempt {
		t.Errorf("Start attempt = %d, want %d", got.Attempt, msg.Attempt)
	}
	if got.Outcome != "running" {
		t.Errorf("Start outcome = %q, want running", got.Outcome)
	}
	if got.Model != "jarvis-brain" {
		t.Errorf("Start model = %q, want jarvis-brain", got.Model)
	}
	if got.StartedAt.IsZero() {
		t.Error("Start has a zero StartedAt")
	}

	fin := sink.finished[0]
	if fin.JobID != got.JobID || fin.Attempt != got.Attempt {
		t.Errorf("Finish job/attempt = %q/%d, want %q/%d", fin.JobID, fin.Attempt, got.JobID, got.Attempt)
	}
	if fin.Outcome != "completed" {
		t.Errorf("Finish outcome = %q, want completed", fin.Outcome)
	}
	if fin.StartedAt.IsZero() || fin.FinishedAt.IsZero() {
		t.Errorf("Finish timestamps not set: start=%v finish=%v", fin.StartedAt, fin.FinishedAt)
	}
	if fin.FinishedAt.Before(fin.StartedAt) {
		t.Errorf("Finish before Start: %v < %v", fin.FinishedAt, fin.StartedAt)
	}
	if fin.DurationMS < 0 {
		t.Errorf("Finish duration = %dms, want >= 0", fin.DurationMS)
	}

	// The ledger file still holds both lines, with the same fields.
	recs := readRecords(t, h)
	if len(recs) != 2 {
		t.Fatalf("jobs.jsonl has %d records, want 2", len(recs))
	}
	if recs[0].ID != got.JobID || recs[1].ID != got.JobID {
		t.Errorf("jobs.jsonl ids = %q,%q, want %q", recs[0].ID, recs[1].ID, got.JobID)
	}
	if recs[1].Attempt != msg.Attempt {
		t.Errorf("jobs.jsonl attempt = %d, want %d", recs[1].Attempt, msg.Attempt)
	}
	if recs[0].Status != "running" || recs[1].Status != "completed" {
		t.Errorf("jobs.jsonl statuses = %q,%q", recs[0].Status, recs[1].Status)
	}
}

// TestRunSinkErrorIsNonFatal asserts a sink that fails never breaks History:
// the round still completes, jobs.jsonl still gets its lines, and the error
// is logged once.
func TestRunSinkErrorIsNonFatal(t *testing.T) {
	h := newTestHistory(t)
	sink := &fakeSink{err: errors.New("ledger down")}
	h.SetRunSink(sink)

	msg := Message{ID: "job-2", Type: "voice", Source: "discord", Attempt: 1}
	rec := h.Start(msg, "local", true, "voice")
	h.Complete(rec)

	if len(sink.started) != 1 || len(sink.finished) != 1 {
		t.Fatalf("sink saw %d Start / %d Finish, want 1/1", len(sink.started), len(sink.finished))
	}
	recs := readRecords(t, h)
	if len(recs) != 2 {
		t.Fatalf("jobs.jsonl has %d records, want 2", len(recs))
	}
	if recs[1].Status != "completed" {
		t.Errorf("jobs.jsonl status = %q, want completed", recs[1].Status)
	}

	// A failing round reaches the sink too.
	rec2 := h.Start(Message{ID: "job-3", Type: "fix"}, "local", true, "fix")
	h.Fail(rec2, errors.New("boom"))
	if len(sink.finished) != 2 {
		t.Fatalf("sink saw %d Finish calls, want 2", len(sink.finished))
	}
	if sink.finished[1].Outcome != "failed" || sink.finished[1].Error != "boom" {
		t.Errorf("Fail record = outcome %q error %q, want failed/boom",
			sink.finished[1].Outcome, sink.finished[1].Error)
	}

	// The same sink error is logged once, not once per job.
	h.mu.Lock()
	seen := len(h.sinkErrSeen)
	h.mu.Unlock()
	if seen != 1 {
		t.Errorf("sink error messages logged = %d distinct, want 1", seen)
	}
}

// TestRunSinkNilIsNoOp and the denied path round out the sink contract.
func TestRunSinkNilIsNoOp(t *testing.T) {
	h := newTestHistory(t)
	h.SetRunSink(nil) // explicit clear must not panic
	rec := h.Start(Message{ID: "job-4", Type: "fix"}, "local", true, "fix")
	h.Denied(rec, 1.25)

	recs := readRecords(t, h)
	if len(recs) != 2 {
		t.Fatalf("jobs.jsonl has %d records, want 2", len(recs))
	}
	if recs[1].Status != "denied" {
		t.Errorf("jobs.jsonl status = %q, want denied", recs[1].Status)
	}
}

// TestRunSinkDeniedCarriesEstimate checks the denied round mirrors its cost
// estimate (no actual spend happened) and lane falls back to the queue.
func TestRunSinkDeniedCarriesEstimate(t *testing.T) {
	h := newTestHistory(t)
	sink := &fakeSink{}
	h.SetRunSink(sink)

	rec := h.Start(Message{ID: "job-5", Type: "coding"}, "opus", true, "coding")
	rec.Driver = "sonnet" // set by the runner once the lane is known, as agentjob does
	h.Denied(rec, 2.5)

	if len(sink.started) != 1 || len(sink.finished) != 1 {
		t.Fatalf("sink saw %d Start / %d Finish, want 1/1", len(sink.started), len(sink.finished))
	}
	fin := sink.finished[0]
	if fin.Outcome != "denied" {
		t.Errorf("outcome = %q, want denied", fin.Outcome)
	}
	if fin.CostUSD != 2.5 {
		t.Errorf("CostUSD = %v, want 2.5", fin.CostUSD)
	}
	if fin.Lane != "sonnet" {
		t.Errorf("Lane = %q, want sonnet", fin.Lane)
	}

	rec2 := h.Start(Message{ID: "job-6", Type: "fix"}, "local", true, "fix")
	h.Complete(rec2)
	if sink.finished[1].Lane != "fix" {
		t.Errorf("Lane = %q, want the queue name when no driver is set", sink.finished[1].Lane)
	}
}
