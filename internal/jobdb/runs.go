package jobdb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// RunSink is the queue.RunSink implementation: the job lifecycle mirrored
// into the job_runs table (card pgq-11). Start inserts the attempt row
// when the round begins; Finish closes it by (job_id, started_at) with the
// outcome, duration, cost and (truncated) error.
//
// Errors are returned, never logged here: History owns sink error handling
// (logged once per message via noteSinkErr), and the jsonl stays the
// primary record either way — a failed mirror never fails the round.
//
// RunRecord carries what History projects from the jsonl record; columns
// it does not carry (token counts, estimated cost, power) stay NULL rather
// than guessing.
type RunSink struct {
	pool   *pgxpool.Pool // fixed pool (NewRunSink); nil when poolFn is used
	poolFn func() (*pgxpool.Pool, error)
	worker string
	node   string
}

// runSinkTimeout bounds one sink operation: Postgres that does not answer
// costs the write at most this long, never the queue.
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

// Start inserts the attempt row. Attempt is the record's own attempt
// number when History carries one, else 1 + the runs already recorded for
// the job id, so a requeued job gets attempt 2. (job_id, started_at) is
// unique; a redelivered Start within the same second is a no-op, not an
// error. The lane goes in the driver column (History's RunRecord projects
// driver-or-queue into Lane); pool stays empty — the record does not carry
// the dispatch pool.
func (s *RunSink) Start(rec queue.RunRecord) error {
	if rec.JobID == "" {
		return nil
	}
	pool, err := s.conn()
	if err != nil {
		return fmt.Errorf("runs start %s: %w", rec.JobID, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), runSinkTimeout)
	defer cancel()

	attempt := rec.Attempt
	if attempt == 0 {
		var existing int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM job_runs WHERE job_id = $1`, rec.JobID,
		).Scan(&existing); err != nil {
			return fmt.Errorf("runs start %s: count attempts: %w", rec.JobID, err)
		}
		attempt = existing + 1
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO job_runs
			(job_id, attempt, worker, node, pool, driver, model, source, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (job_id, started_at) DO NOTHING`,
		rec.JobID, attempt, s.worker, s.node, "", rec.Lane,
		rec.Model, "round", rec.StartedAt.UTC())
	if err != nil {
		return fmt.Errorf("runs start %s: insert: %w", rec.JobID, err)
	}
	return nil
}

// Finish closes the row Start opened: matched by (job_id, started_at),
// the pair that identifies one attempt. duration_ms is the record's own
// duration (History computes finished_at minus started_at), so a record
// written from a buffered or replayed event lands with the truth.
func (s *RunSink) Finish(rec queue.RunRecord) error {
	if rec.JobID == "" {
		return nil
	}
	pool, err := s.conn()
	if err != nil {
		return fmt.Errorf("runs finish %s: %w", rec.JobID, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), runSinkTimeout)
	defer cancel()

	outcome := rec.Outcome
	if outcome == "" {
		outcome = "completed"
	}
	_, err = pool.Exec(ctx, `
		UPDATE job_runs SET
			finished_at    = $3,
			outcome        = $4,
			duration_ms    = GREATEST($5, 0),
			cost_usd       = $6,
			error          = NULLIF($7, '')
		WHERE job_id = $1 AND started_at = $2`,
		rec.JobID, rec.StartedAt.UTC(), rec.FinishedAt.UTC(), outcome,
		rec.DurationMS, rec.CostUSD, truncateRunes(rec.Error, 2000))
	if err != nil {
		return fmt.Errorf("runs finish %s: update: %w", rec.JobID, err)
	}
	return nil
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