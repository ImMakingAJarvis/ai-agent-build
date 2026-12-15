package queue

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// testHistory returns a History on a throwaway data dir.
func testHistory(t *testing.T) *History {
	t.Helper()
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	h, err := NewHistory()
	if err != nil {
		t.Fatalf("NewHistory: %v", err)
	}
	t.Cleanup(h.Close)
	return h
}

// recordingSink is a RunSink that keeps every record it was given.
type recordingSink struct {
	mu        sync.Mutex
	starts    []JobRecord
	finishes  []JobRecord
	panicOnFn func(op string)
}

func (s *recordingSink) Start(rec JobRecord) {
	if s.panicOnFn != nil {
		s.panicOnFn("start")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts = append(s.starts, rec)
}

func (s *recordingSink) Finish(rec JobRecord) {
	if s.panicOnFn != nil {
		s.panicOnFn("finish")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishes = append(s.finishes, rec)
}

func TestHistoryRunSinkStartComplete(t *testing.T) {
	h := testHistory(t)
	sink := &recordingSink{}
	h.SetRunSink(sink)

	rec := h.Start(Message{ID: "j1", Type: KindAgent, Source: "agent-run"}, "m", true, BackgroundQueue)
	h.Complete(rec)

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.starts) != 1 || len(sink.finishes) != 1 {
		t.Fatalf("sink calls: starts=%d finishes=%d, want 1/1", len(sink.starts), len(sink.finishes))
	}
	if sink.starts[0].ID != "j1" || sink.starts[0].Status != "running" {
		t.Errorf("start record = %+v, want j1/running", sink.starts[0])
	}
	f := sink.finishes[0]
	if f.Status != "completed" || f.FinishedAt == "" || f.Duration == "" {
		t.Errorf("finish record = %+v, want completed with FinishedAt/Duration", f)
	}

	// The jsonl still holds both lines: the sink is a mirror, not a move.
	data, err := os.ReadFile(h.Path())
	if err != nil {
		t.Fatalf("read jsonl: %v", err)
	}
	var lines []JobRecord
	for _, line := range splitLines(string(data)) {
		var r JobRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("jsonl line %q: %v", line, err)
		}
		lines = append(lines, r)
	}
	if len(lines) != 2 {
		t.Fatalf("jsonl lines = %d, want 2", len(lines))
	}
}

func TestHistoryRunSinkFailAndDenied(t *testing.T) {
	h := testHistory(t)
	sink := &recordingSink{}
	h.SetRunSink(sink)

	rec := h.Start(Message{ID: "j2", Type: "fix"}, "m", false, FixQueue)
	h.Fail(rec, errors.New("boom"))
	rec2 := h.Start(Message{ID: "j3", Type: "fix"}, "m", false, FixQueue)
	h.Denied(rec2, 0.5)

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.finishes) != 2 {
		t.Fatalf("finishes = %d, want 2", len(sink.finishes))
	}
	if sink.finishes[0].Status != "failed" || sink.finishes[0].Error != "boom" {
		t.Errorf("fail record = %+v", sink.finishes[0])
	}
	if sink.finishes[1].Status != "denied" || sink.finishes[1].EstimatedCost != 0.5 {
		t.Errorf("denied record = %+v", sink.finishes[1])
	}
}

func TestHistoryRunSinkPanicIsContained(t *testing.T) {
	h := testHistory(t)
	h.SetRunSink(&recordingSink{panicOnFn: func(string) { panic("sink down") }})

	// A panicking sink must not take the worker down, and the jsonl write
	// (which happens before the sink call) still lands.
	rec := h.Start(Message{ID: "j4", Type: "fix"}, "m", false, FixQueue)
	h.Fail(rec, errors.New("boom"))

	if _, err := os.Stat(h.Path()); err != nil {
		t.Fatalf("jsonl missing after sink panic: %v", err)
	}
}

func TestHistoryNoSinkIsFine(t *testing.T) {
	h := testHistory(t)
	rec := h.Start(Message{ID: "j5", Type: "fix"}, "m", false, FixQueue)
	h.Complete(rec)
	if _, err := os.Stat(filepath.Join(h.Dir(), "jobs.jsonl")); err != nil {
		t.Fatalf("jsonl: %v", err)
	}
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}
