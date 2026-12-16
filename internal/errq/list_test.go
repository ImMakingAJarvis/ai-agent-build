package errq

import (
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// A fix that ended with no source parked on it (the deploy-apply case)
// leaves no outcome: the page must show the fix job's end time as the
// resolution time, not the report's creation time.
func TestListResolvedAtUsesFixEndWhenNoOutcomes(t *testing.T) {
	s := setup(t, "src-1", "fix-src-1-1")
	fin := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := writeRecord(s, Record{
		FixID: "fix-src-1-1", Fingerprint: "abc123", CreatedAt: fin.Add(-30 * time.Minute),
		Sources: []string{"src-1"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("fix-src-1-1", agentjob.State{
		Status: agentjob.Done, FinishedAt: fin.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	open, done, err := List(s, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 || len(done) != 1 {
		t.Fatalf("open=%d done=%d", len(open), len(done))
	}
	if done[0].FixStatus != agentjob.Done {
		t.Fatalf("FixStatus=%q", done[0].FixStatus)
	}
	if !done[0].ResolvedAt.Equal(fin) {
		t.Fatalf("ResolvedAt=%v want %v (the fix job's end)", done[0].ResolvedAt, fin)
	}
}

// A fix job that is gone has no end time: the report's creation stays the
// only timestamp.
func TestListResolvedAtFirstSeenWhenFixGone(t *testing.T) {
	s := setup(t)
	seen := time.Now().UTC().Add(-2 * time.Hour)
	if err := writeRecord(s, Record{
		FixID: "fix-gone-1-1", Fingerprint: "def456", CreatedAt: seen,
		Sources: []string{"src-2"},
	}); err != nil {
		t.Fatal(err)
	}
	open, done, err := List(s, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 || len(done) != 1 {
		t.Fatalf("open=%d done=%d", len(open), len(done))
	}
	if !done[0].ResolvedAt.Equal(seen) {
		t.Fatalf("ResolvedAt=%v want %v (first seen)", done[0].ResolvedAt, seen)
	}
}
