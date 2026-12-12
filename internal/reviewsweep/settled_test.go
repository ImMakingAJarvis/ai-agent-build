package reviewsweep

import (
	"context"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// TestSweepSkipsSettled covers the merge settlement (Nathan, 2026-12-12:
// a merged PR counts as the review approval): a settled record gets no
// action from the five-minute check — no revival, no ask — while a live
// record beside it still does.
func TestSweepSkipsSettled(t *testing.T) {
	dir := t.TempDir()
	settled := reviewstate.Record{
		PR: 351, Branch: "phase-x", Head: "abc123",
		ReviewerModel: "sonnet", Token: "sonnet",
		SettledAt: "2026-12-10T05:00:00Z", SettledBy: "merge",
	}
	if err := reviewstate.Save(dir, settled); err != nil {
		t.Fatal(err)
	}
	live := reviewstate.Record{
		PR: 352, Branch: "phase-y", Head: "def456",
		ReviewerModel: "sonnet", Token: "sonnet",
	}
	if err := reviewstate.Save(dir, live); err != nil {
		t.Fatal(err)
	}

	published := 0
	enqueued := 0
	s := Sweep{
		Dir:  dir,
		Cfg:  testCfg(),
		Publish: func(ctx context.Context, m queue.Message, q string) error {
			published++
			if m.Payload["pr"] == "351" {
				t.Errorf("settled record PR 351 published to %s", q)
			}
			return nil
		},
		EnqueueAuthor: func(ctx context.Context, r reviewstate.Record) error {
			enqueued++
			return nil
		},
		Status: func(pr int) Status {
			if pr == 351 {
				t.Errorf("Status consulted for settled PR 351")
			}
			return Status{Waiting: time.Hour}
		},
		Now: func() time.Time { return time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC) },
	}
	if err := s.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if published != 1 {
		t.Errorf("published %d messages, want 1 (only the live record)", published)
	}
	if enqueued != 0 {
		t.Errorf("enqueued %d author jobs, want 0", enqueued)
	}

	// Next agrees: a settled record is never revived.
	act := Next(Input{Record: settled, Waiting: time.Hour})
	if act != ActionNone {
		t.Errorf("Next(settled) = %q, want none", act)
	}
}