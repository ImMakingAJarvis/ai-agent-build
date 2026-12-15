package jobdb_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// newRunSink returns a sink on a fresh migrated test schema, plus the pool
// so the tests can read what the sink wrote. Skips (via jobdbtest) when no
// test database is configured.
func newRunSink(t *testing.T) (*jobdb.RunSink, *pgxpool.Pool) {
	t.Helper()
	pool := jobdbtest.New(t)
	return jobdb.NewRunSink(pool), pool
}

// runRow is the slice of a job_runs row the tests assert on.
type runRow struct {
	attempt    int
	outcome    string
	model      string
	driver     string
	finishedAt *time.Time
	durationMS *int64
	costUSD    *float64
	errText    *string
}

func getRun(t *testing.T, pool *pgxpool.Pool, jobID string, attempt int) runRow {
	t.Helper()
	var r runRow
	err := pool.QueryRow(context.Background(), `
		SELECT attempt, outcome, model, driver, finished_at, duration_ms, cost_usd, error
		FROM job_runs WHERE job_id = $1 AND attempt = $2`, jobID, attempt).
		Scan(&r.attempt, &r.outcome, &r.model, &r.driver, &r.finishedAt, &r.durationMS, &r.costUSD, &r.errText)
	if err != nil {
		t.Fatalf("read run %s/%d: %v", jobID, attempt, err)
	}
	return r
}

func countRuns(t *testing.T, pool *pgxpool.Pool, jobID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM job_runs WHERE job_id = $1`, jobID).Scan(&n); err != nil {
		t.Fatalf("count runs for %s: %v", jobID, err)
	}
	return n
}

// events returns the job_events rows for a job, oldest first.
func events(t *testing.T, pool *pgxpool.Pool, jobID string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT event || ':' || coalesce(to_status, '') FROM job_events
		 WHERE job_id = $1 ORDER BY seq`, jobID)
	if err != nil {
		t.Fatalf("read events for %s: %v", jobID, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, e)
	}
	return out
}

// TestRunSinkStartNumbersAttempts checks the two acceptance cases for
// Start: two Starts for one job are attempts 1 and 2, and a replayed record
// (same job, same started_at) inserts nothing.
func TestRunSinkStartNumbersAttempts(t *testing.T) {
	sink, pool := newRunSink(t)

	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	rec := queue.RunRecord{
		JobID:     "job-a",
		Lane:      "local",
		Model:     "jarvis-brain",
		StartedAt: base,
		Outcome:   "running",
	}

	if err := sink.Start(rec); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	// Replay of the very same record: must not duplicate the row.
	if err := sink.Start(rec); err != nil {
		t.Fatalf("replayed Start: %v", err)
	}
	// A second, genuinely new round of the same job.
	rec.StartedAt = base.Add(time.Hour)
	if err := sink.Start(rec); err != nil {
		t.Fatalf("second Start: %v", err)
	}

	if n := countRuns(t, pool, "job-a"); n != 2 {
		t.Fatalf("job-a runs = %d, want 2 (replay must not duplicate)", n)
	}
	r1 := getRun(t, pool, "job-a", 1)
	if r1.outcome != "running" || r1.model != "jarvis-brain" || r1.driver != "local" {
		t.Errorf("run 1 = %+v, want running/jarvis-brain/local", r1)
	}
	if r1.finishedAt != nil {
		t.Errorf("run 1 finished_at = %v, want NULL while running", r1.finishedAt)
	}
	if r2 := getRun(t, pool, "job-a", 2); r2.attempt != 2 || r2.outcome != "running" {
		t.Errorf("run 2 = %+v, want attempt 2 running", r2)
	}

	// Attempts are per job: another job starts again at 1.
	other := rec
	other.JobID = "job-b"
	other.StartedAt = base
	if err := sink.Start(other); err != nil {
		t.Fatalf("Start job-b: %v", err)
	}
	if rb := getRun(t, pool, "job-b", 1); rb.attempt != 1 {
		t.Errorf("job-b attempt = %d, want 1", rb.attempt)
	}
}

// TestRunSinkFinishUpdatesRightRow checks Finish closes exactly the
// (job_id, attempt) row it names, appends one event, and leaves the other
// attempt of the same job untouched.
func TestRunSinkFinishUpdatesRightRow(t *testing.T) {
	sink, pool := newRunSink(t)
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	for i, when := range []time.Time{base, base.Add(time.Hour)} {
		err := sink.Start(queue.RunRecord{
			JobID: "job-a", Lane: "local", Model: "m", StartedAt: when, Outcome: "running",
		})
		if err != nil {
			t.Fatalf("Start attempt %d: %v", i+1, err)
		}
	}

	finish := queue.RunRecord{
		JobID:      "job-a",
		Attempt:    1,
		Outcome:    "completed",
		FinishedAt: base.Add(90 * time.Minute),
		DurationMS: 5400000,
		CostUSD:    0.0125,
	}
	if err := sink.Finish(finish); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	r1 := getRun(t, pool, "job-a", 1)
	if r1.outcome != "completed" {
		t.Errorf("run 1 outcome = %q, want completed", r1.outcome)
	}
	if r1.finishedAt == nil || !r1.finishedAt.Equal(finish.FinishedAt) {
		t.Errorf("run 1 finished_at = %v, want %v", r1.finishedAt, finish.FinishedAt)
	}
	if r1.durationMS == nil || *r1.durationMS != finish.DurationMS {
		t.Errorf("run 1 duration_ms = %v, want %d", r1.durationMS, finish.DurationMS)
	}
	if r1.costUSD == nil || math.Abs(*r1.costUSD-finish.CostUSD) > 1e-9 {
		t.Errorf("run 1 cost_usd = %v, want %v", r1.costUSD, finish.CostUSD)
	}

	// The other attempt must be untouched.
	r2 := getRun(t, pool, "job-a", 2)
	if r2.outcome != "running" || r2.finishedAt != nil || r2.durationMS != nil {
		t.Errorf("run 2 = %+v, want untouched running row", r2)
	}

	ev := events(t, pool, "job-a")
	if len(ev) != 1 || ev[0] != "finished:completed" {
		t.Errorf("events = %v, want [finished:completed]", ev)
	}
}

// TestRunSinkFinishIdempotent checks a repeated Finish does not duplicate
// the row, the event, or rewrite the values.
func TestRunSinkFinishIdempotent(t *testing.T) {
	sink, pool := newRunSink(t)
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if err := sink.Start(queue.RunRecord{
		JobID: "job-a", Lane: "local", Model: "m", StartedAt: base, Outcome: "running",
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	finish := queue.RunRecord{
		JobID: "job-a", Attempt: 1, Outcome: "failed", FinishedAt: base.Add(time.Minute),
		DurationMS: 60000, Error: "boom",
	}
	if err := sink.Finish(finish); err != nil {
		t.Fatalf("first Finish: %v", err)
	}
	// Replay with different payload values: the closed row must not move.
	replay := finish
	replay.DurationMS = 999999
	replay.Error = "different"
	replay.FinishedAt = base.Add(2 * time.Minute)
	if err := sink.Finish(replay); err != nil {
		t.Fatalf("replayed Finish: %v", err)
	}

	if n := countRuns(t, pool, "job-a"); n != 1 {
		t.Fatalf("runs = %d, want 1", n)
	}
	r := getRun(t, pool, "job-a", 1)
	if r.outcome != "failed" || *r.durationMS != 60000 || r.errText == nil || *r.errText != "boom" {
		t.Errorf("run after replay = %+v, want the first Finish's values", r)
	}
	if !r.finishedAt.Equal(base.Add(time.Minute)) {
		t.Errorf("finished_at = %v, want the first Finish's %v", r.finishedAt, base.Add(time.Minute))
	}
	ev := events(t, pool, "job-a")
	if len(ev) != 1 || ev[0] != "failed:failed" {
		t.Errorf("events = %v, want exactly one failed:failed", ev)
	}
}

// TestRunSinkFinishUnknownJob checks a Finish for a job that was never
// started is a no-op, not an error — the sink mirrors, it does not police.
func TestRunSinkFinishUnknownJob(t *testing.T) {
	sink, pool := newRunSink(t)

	err := sink.Finish(queue.RunRecord{
		JobID: "no-such-job", Attempt: 1, Outcome: "completed",
		FinishedAt: time.Now().UTC(), DurationMS: 5,
	})
	if err != nil {
		t.Fatalf("Finish for unknown job: %v", err)
	}
	if n := countRuns(t, pool, "no-such-job"); n != 0 {
		t.Errorf("runs = %d, want 0", n)
	}
	if ev := events(t, pool, "no-such-job"); len(ev) != 0 {
		t.Errorf("events = %v, want none", ev)
	}
}

// TestRunSinkFinishUnnumberedDelivery checks the Attempt=0 fallback: a
// record whose producer never numbered the delivery closes the job's most
// recent running attempt instead of being dropped.
func TestRunSinkFinishUnnumberedDelivery(t *testing.T) {
	sink, pool := newRunSink(t)
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if err := sink.Start(queue.RunRecord{
		JobID: "job-c", Lane: "local", Model: "m", StartedAt: base, Outcome: "running",
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	err := sink.Finish(queue.RunRecord{
		JobID: "job-c", Attempt: 0, Outcome: "completed",
		FinishedAt: base.Add(time.Minute), DurationMS: 60000,
	})
	if err != nil {
		t.Fatalf("Finish with Attempt 0: %v", err)
	}
	r := getRun(t, pool, "job-c", 1)
	if r.outcome != "completed" {
		t.Errorf("outcome = %q, want completed", r.outcome)
	}
	if ev := events(t, pool, "job-c"); len(ev) != 1 || ev[0] != "finished:completed" {
		t.Errorf("events = %v, want [finished:completed]", ev)
	}
}
