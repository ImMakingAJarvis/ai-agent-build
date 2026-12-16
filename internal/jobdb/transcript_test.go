package jobdb_test

import (
	"context"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// TestSetTranscriptRef: the round-end path lands in jobs.transcript_ref
// (migration 0002), an empty ref clears it back to NULL, and a missing job
// row is an error the caller logs — never a panic. Skips without a test DSN.
func TestSetTranscriptRef(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	spec, state := jobPair(t)
	insertJob(t, pool, "tref-1", spec, state)

	// NULL to start (the column is nullable with no default).
	var before *string
	if err := pool.QueryRow(ctx, `SELECT transcript_ref FROM jobs WHERE id = $1`, "tref-1").Scan(&before); err != nil {
		t.Fatalf("select: %v", err)
	}
	if before != nil {
		t.Fatalf("transcript_ref starts as %q, want NULL", *before)
	}

	ref := "/var/lib/jarvis/transcripts/tref-1-1795601655-1.jsonl.zst"
	if err := jobdb.SetTranscriptRef(ctx, pool, "tref-1", ref); err != nil {
		t.Fatalf("SetTranscriptRef: %v", err)
	}
	var got *string
	if err := pool.QueryRow(ctx, `SELECT transcript_ref FROM jobs WHERE id = $1`, "tref-1").Scan(&got); err != nil {
		t.Fatalf("select: %v", err)
	}
	if got == nil || *got != ref {
		t.Errorf("transcript_ref = %v, want %q", got, ref)
	}

	// An empty ref clears the column.
	if err := jobdb.SetTranscriptRef(ctx, pool, "tref-1", ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT transcript_ref FROM jobs WHERE id = $1`, "tref-1").Scan(&got); err != nil {
		t.Fatalf("select: %v", err)
	}
	if got != nil {
		t.Errorf("transcript_ref = %q after clearing, want NULL", *got)
	}

	// A missing job row is an error, not a silent no-op.
	if err := jobdb.SetTranscriptRef(ctx, pool, "no-such-job", ref); err == nil {
		t.Error("SetTranscriptRef on a missing job returned nil, want an error")
	}
	if err := jobdb.SetTranscriptRef(ctx, pool, "", ref); err == nil {
		t.Error("SetTranscriptRef with an empty job id returned nil, want an error")
	}
}