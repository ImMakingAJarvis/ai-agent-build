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

// agentRec is a record shaped like an agent round (run.go): Kind agent,
// source agent-run, a driver and the cost fields the ledger cares about.
func agentRec(id string, started time.Time) queue.JobRecord {
	return queue.JobRecord{
		ID:        id,
		Type:      queue.KindAgent,
		Source:    "agent-run",
		Kind:      queue.KindAgent,
		Queue:     queue.BackgroundQueue,
		Driver:    "local",
		Model:     "jarvis-brain",
		StartedAt: started.Format(time.RFC3339),
		Status:    "running",
	}
}

func TestRunSinkStartThenComplete(t *testing.T) {
	pool := jobdbtest.New(t)
	t.Setenv("JARVIS_WORKER_ID", "test-worker")
	t.Setenv("JARVIS_NODE", "")
	sink := jobdb.NewRunSink(pool)

	started := time.Now().UTC().Truncate(time.Second)
	rec := agentRec("run-sink-1", started)
	sink.Start(rec)

	// Finish as History.Complete would: status, finished_at, duration, costs.
	rec.Status = "completed"
	rec.FinishedAt = started.Add(90 * time.Second).Format(time.RFC3339)
	rec.Duration = "1m30s"
	rec.InputTokens = 1200
	rec.OutputTokens = 340
	rec.EstimatedCost = 0.01
	rec.ActualCost = 0.02
	rec.Kwh = 0.05
	rec.PowerCost = 0.0075
	sink.Finish(rec)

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
		inTok      int64
		outTok     int64
		cost       float64
		estCost    float64
		kwh        float64
		powerCost  float64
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
	if poolCol != queue.BackgroundQueue {
		t.Errorf("pool = %q, want %q (from the record's queue)", poolCol, queue.BackgroundQueue)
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
	if inTok != 1200 || outTok != 340 {
		t.Errorf("tokens = %d/%d, want 1200/340", inTok, outTok)
	}
	if cost != 0.02 || estCost != 0.01 {
		t.Errorf("costs = %v/%v, want 0.02/0.01", cost, estCost)
	}
	if kwh != 0.05 || powerCost != 0.0075 {
		t.Errorf("power = %v/%v, want 0.05/0.0075", kwh, powerCost)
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
		sink.Start(rec)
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

func TestRunSinkFinishFailedTruncatesError(t *testing.T) {
	pool := jobdbtest.New(t)
	sink := jobdb.NewRunSink(pool)

	started := time.Now().UTC().Truncate(time.Second)
	rec := agentRec("run-sink-3", started)
	sink.Start(rec)
	rec.Status = "failed"
	rec.FinishedAt = started.Add(time.Second).Format(time.RFC3339)
	rec.Error = strings.Repeat("x", 2500) + "é尾"
	sink.Finish(rec)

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

func TestRunSinkTextSourceAndPoolFallback(t *testing.T) {
	pool := jobdbtest.New(t)
	sink := jobdb.NewRunSink(pool)

	// A worker text job: no Kind, no queue — the driver names the pool.
	started := time.Now().UTC().Truncate(time.Second)
	rec := queue.JobRecord{
		ID:        "run-sink-4",
		Type:      "fix",
		Source:    "discord",
		Driver:    "igpu",
		StartedAt: started.Format(time.RFC3339),
		Status:    "running",
	}
	sink.Start(rec)

	var source, poolCol string
	err := pool.QueryRow(context.Background(),
		`SELECT source, pool FROM job_runs WHERE job_id = 'run-sink-4'`).Scan(&source, &poolCol)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if source != "text" {
		t.Errorf("source = %q, want text", source)
	}
	if poolCol != "igpu" {
		t.Errorf("pool = %q, want igpu (driver fallback)", poolCol)
	}
}

func TestRunSinkNoPoolIsLoggedNotFatal(t *testing.T) {
	// The lazy path (agentjob's store): a pool that cannot be resolved is
	// logged and dropped — Start/Finish must not panic or block.
	sink := jobdb.NewRunSinkFunc(func() (*pgxpool.Pool, error) {
		return nil, errors.New("postgres down")
	})
	rec := agentRec("run-sink-5", time.Now().UTC())
	sink.Start(rec) // returns without panic
	sink.Finish(rec)
}
