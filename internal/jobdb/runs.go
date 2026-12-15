package jobdb

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// RunSink is the queue.RunSink implementation: the job lifecycle mirrored
// into the job_runs table (card pgq-11). Start inserts the attempt row
// when the job begins; Finish closes it by (job_id, started_at) with the
// outcome, duration, tokens, costs and (truncated) error.
//
// Nothing here returns an error to the caller — History calls the sink
// after the jsonl write and a failed mirror must never fail the job.
// Every error is logged with the job id and dropped.
type RunSink struct {
	pool   *pgxpool.Pool // fixed pool (NewRunSink); nil when poolFn is used
	poolFn func() (*pgxpool.Pool, error)
	worker string
	node   string
}

// runSinkTimeout bounds one sink operation: Postgres that does not answer
// costs the job at most this long, never the queue.
const runSinkTimeout = 5 * time.Second

// NewRunSink returns a sink on a fixed pool. worker and node come from
// JARVIS_WORKER_ID and JARVIS_NODE (default "box") at construction — the
// identity of the process recording the runs, not of the job.
func NewRunSink(pool *pgxpool.Pool) *RunSink {
	return &RunSink{
		pool:   pool,
		worker: os.Getenv("JARVIS_WORKER_ID"),
		node:   envOr("JARVIS_NODE", "box"),
	}
}

// NewRunSinkFunc returns a sink that resolves its pool per operation —
// the lazy path: agentjob's store connects on the first mirrored write
// and a failed connect is not cached, so the sink retries on the next
// job instead of needing a restart.
func NewRunSinkFunc(poolFn func() (*pgxpool.Pool, error)) *RunSink {
	return &RunSink{
		poolFn: poolFn,
		worker: os.Getenv("JARVIS_WORKER_ID"),
		node:   envOr("JARVIS_NODE", "box"),
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Start inserts the attempt row: attempt = 1 + the runs already recorded
// for the job, so a requeued job gets attempt 2. (job_id, started_at) is
// unique; a redelivered Start within the same second is a no-op, not an
// error.
func (s *RunSink) Start(rec queue.JobRecord) {
	if rec.ID == "" {
		return
	}
	pool, err := s.conn()
	if err != nil {
		log.Printf("jobdb: runs start %s: %v", rec.ID, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), runSinkTimeout)
	defer cancel()

	var existing int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_runs WHERE job_id = $1`, rec.ID,
	).Scan(&existing); err != nil {
		log.Printf("jobdb: runs start %s: count attempts: %v", rec.ID, err)
		return
	}
	startedAt, err := parseRunTime(rec.StartedAt)
	if err != nil {
		log.Printf("jobdb: runs start %s: started_at: %v", rec.ID, err)
		return
	}
	source := "text"
	if rec.Kind == queue.KindAgent || rec.Source == "agent-run" {
		source = "round"
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO job_runs
			(job_id, attempt, worker, node, pool, driver, model, source, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (job_id, started_at) DO NOTHING`,
		rec.ID, existing+1, s.worker, s.node, runPool(rec), rec.Driver,
		rec.Model, source, startedAt)
	if err != nil {
		log.Printf("jobdb: runs start %s: insert: %v", rec.ID, err)
	}
}

// Finish closes the row Start opened: matched by (job_id, started_at),
// the pair that identifies one attempt. duration_ms is finished_at minus
// the record's own started_at (not wall clock here), so a record written
// from a buffered or replayed event lands with the truth.
func (s *RunSink) Finish(rec queue.JobRecord) {
	if rec.ID == "" {
		return
	}
	pool, err := s.conn()
	if err != nil {
		log.Printf("jobdb: runs finish %s: %v", rec.ID, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), runSinkTimeout)
	defer cancel()

	startedAt, err := parseRunTime(rec.StartedAt)
	if err != nil {
		log.Printf("jobdb: runs finish %s: started_at: %v", rec.ID, err)
		return
	}
	finishedAt, err := parseRunTime(rec.FinishedAt)
	if err != nil {
		log.Printf("jobdb: runs finish %s: finished_at: %v", rec.ID, err)
		return
	}
	outcome := rec.Status
	if outcome == "" {
		outcome = "completed"
	}
	_, err = pool.Exec(ctx, `
		UPDATE job_runs SET
			finished_at    = $3,
			outcome        = $4,
			duration_ms    = GREATEST(EXTRACT(EPOCH FROM ($3 - started_at)) * 1000, 0)::bigint,
			input_tokens   = $5,
			output_tokens  = $6,
			est_cost_usd   = $7,
			cost_usd       = $8,
			kwh            = $9,
			power_cost_usd = $10,
			error          = NULLIF($11, '')
		WHERE job_id = $1 AND started_at = $2`,
		rec.ID, startedAt, finishedAt, outcome,
		rec.InputTokens, rec.OutputTokens,
		rec.EstimatedCost, rec.ActualCost, rec.Kwh, rec.PowerCost,
		truncateRunes(rec.Error, 2000))
	if err != nil {
		log.Printf("jobdb: runs finish %s: update: %v", rec.ID, err)
	}
}

// conn resolves the pool: the fixed one, or the lazy function's answer.
func (s *RunSink) conn() (*pgxpool.Pool, error) {
	if s.pool != nil {
		return s.pool, nil
	}
	if s.poolFn == nil {
		return nil, errors.New("jobdb: runs: no pool")
	}
	return s.poolFn()
}

// runPool picks the pool column from the record: the queue it ran on, or
// the driver when the record carries none (the worker's text jobs have
// the message type in Queue; agent rounds have the dispatch lane).
func runPool(rec queue.JobRecord) string {
	if rec.Queue != "" {
		return rec.Queue
	}
	return rec.Driver
}

func parseRunTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse %q: %w", s, err)
	}
	return t.UTC(), nil
}

// truncateRunes caps s at n runes without splitting a rune (the error
// column is text; the cap keeps one pathological failure from carrying a
// whole transcript).
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

var _ queue.RunSink = (*RunSink)(nil)
