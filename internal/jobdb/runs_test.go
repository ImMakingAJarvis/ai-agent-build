package jobdb_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// agentRec is a round record shaped like what History projects for an
// agent round: the lane names the driver, the model the brain.
func agentRec(id string, started time.Time) queue.RunRecord {
	return queue.RunRecord{
		JobID:     id,
		Lane:      "local",
		Model:     "jarvis-brain",
		StartedAt: started,
		Outcome:   "running",
	}
}

func TestRunSinkStartThenComplete(t *testing.T) {
	pool := jobdbtest.New(t)
	t.Setenv("JARVIS_WORKER_ID", "test-worker")
	t.Setenv("JARVIS_NODE", "")
	sink := jobdb.NewRunSink(pool)

	started := time.Now().UTC().Truncate(time.Second)
	rec := agentRec("run-sink-1", started)
	if err := sink.Start(rec); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Finish as History.Complete would: the record's own outcome,
	// finished_at and duration; RunRecord carries no token or power
	// breakdown, so those columns stay NULL.
	rec.Outcome = "completed"
	rec.FinishedAt = started.Add(90 * time.Second)
	rec.DurationMS = 90_000
	rec.CostUSD = 0.02
	if err := sink.Finish(rec); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	var (
		n          int
		attempt    int
		worker     string
		node       string
		poolCol    string
		driver     string
		source     string
		outcome    string
		durMs      int64
		inTok      *int64
		outTok     *int64
		cost       *float64
		estCost    *float64
		kwh        *float64
		powerCost  *float64
		errText    *string
		finishedAt time.Time
	)
	err := pool.QueryRow(context.Background(), `
		SELECT count(*) OVER () AS n, attempt, worker, node, pool, driver, source,
		       outcome, duration_ms, input_tokens, output_tokens,
		       cost_usd, est_cost_usd, kwh, power_cost_usd, error, finished_at
		FROM job_runs WHERE job_id = 'run-sink-1'`).Scan(
		&n, &attempt, &worker, &node, &poolCol, &driver, &source,
		&outcome, &durMs, &inTok, &outTok,
		&cost, &estCost, &kwh, &powerCost, &errText, &finishedAt)
	if err != nil {
		t.Fatalf("query job_runs: %v", err)
	}
	if n != 1 {
		t.Fatalf("rows = %d, want exactly 1", n)
	}
	if attempt != 1 {
		t.Errorf("attempt = %d, want 1", attempt)
	}
	if worker != "test-worker" {
		t.Errorf("worker = %q, want test-worker", worker)
	}
	if node != "box" {
		t.Errorf("node = %q, want box (JARVIS_NODE unset)", node)
	}
	if poolCol != "" {
		t.Errorf("pool = %q, want empty (RunRecord carries no pool)", poolCol)
	}
	if driver != "local" || source != "round" {
		t.Errorf("driver/source = %q/%q, want local/round", driver, source)
	}
	if outcome != "completed" {
		t.Errorf("outcome = %q, want completed", outcome)
	}
	if durMs < 89_000 || durMs > 91_000 {
		t.Errorf("duration_ms = %d, want ~90000", durMs)
	}
	if cost == nil || *cost != 0.02 {
		t.Errorf("cost_usd = %v, want 0.02", cost)
	}
	if inTok != nil || outTok != nil || estCost != nil || kwh != nil || powerCost != nil {
		t.Errorf("token/power columns = %v/%v/%v/%v/%v, want all NULL (not on RunRecord)",
			inTok, outTok, estCost, kwh, powerCost)
	}
	if errText != nil {
		t.Errorf("error = %q, want NULL", *errText)
	}
	if finishedAt.IsZero() {
		t.Error("finished_at is NULL, want the record's")
	}
}

func TestRunSinkAttemptIncrements(t *testing.T) {
	pool := jobdbtest.New(t)
	sink := jobdb.NewRunSink(pool)

	base := time.Now().UTC().Truncate(time.Millisecond)
	for i := 0; i < 3; i++ {
		rec := agentRec("run-sink-2", base.Add(time.Duration(i)*time.Second))
		if err := sink.Start(rec); err != nil {
			t.Fatalf("Start %d: %v", i, err)
		}
	}
	var attempts []int
	rows, err := pool.Query(context.Background(),
		`SELECT attempt FROM job_runs WHERE job_id = 'run-sink-2' ORDER BY started_at`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a int
		if err := rows.Scan(&a); err != nil {
			t.Fatalf("scan: %v", err)
		}
		attempts = append(attempts, a)
	}
	if fmt.Sprint(attempts) != "[1 2 3]" {
		t.Errorf("attempts = %v, want [1 2 3]", attempts)
	}
}

func TestRunSinkExplicitAttemptAndNegativeDuration(t *testing.T) {
	pool := jobdbtest.New(t)
	sink := jobdb.NewRunSink(pool)

	// A record that carries its own attempt number wins over the count,
	// and a negative duration (clock skew) clamps to 0.
	started := time.Now().UTC().Truncate(time.Second)
	rec := agentRec("run-sink-6", started)
	rec.Attempt = 7
	if err := sink.Start(rec); err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec.Outcome = "failed"
	rec.FinishedAt = started.Add(time.Second)
	rec.DurationMS = -5
	if err := sink.Finish(rec); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	var attempt int
	var durMs int64
	err := pool.QueryRow(context.Background(),
		`SELECT attempt, duration_ms FROM job_runs WHERE job_id = 'run-sink-6'`).
		Scan(&attempt, &durMs)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if attempt != 7 {
		t.Errorf("attempt = %d, want 7 (the record's own)", attempt)
	}
	if durMs != 0 {
		t.Errorf("duration_ms = %d, want 0 (negative clamped)", durMs)
	}
}

func TestRunSinkFinishFailedTruncatesError(t *testing.T) {
	pool := jobdbtest.New(t)
	sink := jobdb.NewRunSink(pool)

	started := time.Now().UTC().Truncate(time.Second)
	rec := agentRec("run-sink-3", started)
	if err := sink.Start(rec); err != nil {
		t.Fatalf("Start: %v", err)
	}
	rec.Outcome = "failed"
	rec.FinishedAt = started.Add(time.Second)
	rec.Error = strings.Repeat("x", 2500) + "é尾"
	if err := sink.Finish(rec); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	var got string
	var outcome string
	err := pool.QueryRow(context.Background(),
		`SELECT outcome, error FROM job_runs WHERE job_id = 'run-sink-3'`).Scan(&outcome, &got)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if outcome != "failed" {
		t.Errorf("outcome = %q, want failed", outcome)
	}
	if n := len([]rune(got)); n != 2000 {
		t.Errorf("error length = %d runes, want 2000", n)
	}
}

func TestRunSinkNoPoolReturnsError(t *testing.T) {
	// The lazy path (agentjob's store): a pool that cannot be resolved
	// comes back as an error — History logs it once; the sink must not
	// panic or block, and the round is not failed by the mirror.
	sink := jobdb.NewRunSinkFunc(func() (*pgxpool.Pool, error) {
		return nil, errors.New("postgres down")
	})
	rec := agentRec("run-sink-5", time.Now().UTC())
	if err := sink.Start(rec); err == nil {
		t.Error("Start with a dead pool = nil error, want an error")
	}
	if err := sink.Finish(rec); err == nil {
		t.Error("Finish with a dead pool = nil error, want an error")
	}
}