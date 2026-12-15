package jobdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// RunSink is the job_runs ledger behind queue.RunSink: History mirrors each
// round's Start/Finish into a row per attempt (plan-jobs-db, pgq-6 follow-up).
//
// It imports queue for the record type — the interface lives in queue and
// queue never imports jobdb, so the dependency stays one-directional.
//
// Both operations are idempotent on (job_id, attempt): a replayed record
// cannot duplicate a row or a job_events entry. A per-job transactional
// advisory lock serialises concurrent writes to the same job, as the queue
// package requires of a shared sink. Errors are the caller's to log — the
// sink is a mirror, jobs.jsonl stays the ledger.
type RunSink struct {
	pool *pgxpool.Pool
}

// sinkTimeout bounds one ledger write. A slow database must not pin a
// caller for longer than this; the round itself is never held up by it.
const sinkTimeout = 10 * time.Second

// NewRunSink returns a sink writing to job_runs on pool. The pool stays the
// caller's: Close it, not the sink.
func NewRunSink(pool *pgxpool.Pool) *RunSink {
	return &RunSink{pool: pool}
}

// compile-time proof the sink satisfies the interface queue declares.
var _ queue.RunSink = (*RunSink)(nil)

// ctx returns a bounded context for one ledger operation.
func (s *RunSink) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), sinkTimeout)
}

// lockForJob serialises this job's writers for the life of the transaction.
// Hashtext collisions only over-serialise (a different job waits a moment);
// they never mix two jobs' state.
func lockForJob(tx pgx.Tx, jobID string) error {
	_, err := tx.Exec(context.Background(), `SELECT pg_advisory_xact_lock(hashtext($1))`, jobID)
	return err
}

// Start inserts the run row for a round that has begun. The attempt number
// is computed inside the transaction as count(*)+1 for the job, so attempts
// run 1, 2, 3 … per job however the queue numbered the delivery. A replayed
// record (same job, same started_at) collides on the table's
// UNIQUE (job_id, started_at) and inserts nothing.
func (s *RunSink) Start(rec queue.RunRecord) error {
	if rec.JobID == "" {
		return errors.New("jobdb: run sink start: empty job id")
	}
	ctx, cancel := s.ctx()
	defer cancel()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("jobdb: run sink start: begin: %w", err)
	}
	defer tx.Rollback(context.Background()) // no-op after Commit

	if err := lockForJob(tx, rec.JobID); err != nil {
		return fmt.Errorf("jobdb: run sink start: lock job %s: %w", rec.JobID, err)
	}

	var attempt int
	err = tx.QueryRow(ctx,
		`SELECT count(*) + 1 FROM job_runs WHERE job_id = $1`, rec.JobID).Scan(&attempt)
	if err != nil {
		return fmt.Errorf("jobdb: run sink start: count attempts for %s: %w", rec.JobID, err)
	}

	startedAt := rec.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	outcome := rec.Outcome
	if outcome == "" {
		outcome = "running"
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO job_runs
		    (job_id, attempt, driver, model, source, started_at, outcome, est_cost_usd)
		VALUES ($1, $2, $3, $4, 'round', $5, $6, $7)
		ON CONFLICT (job_id, started_at) DO NOTHING`,
		rec.JobID, attempt, rec.Lane, rec.Model, startedAt, outcome, rec.CostUSD)
	if err != nil {
		return fmt.Errorf("jobdb: run sink start: insert run for %s attempt %d: %w",
			rec.JobID, attempt, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("jobdb: run sink start: commit %s: %w", rec.JobID, err)
	}
	return nil
}

// Finish closes a run: outcome, finished_at, duration and cost land on the
// (job_id, attempt) row, and a `finished` (or `failed`) event is appended to
// job_events when that row exists.
//
// rec.Attempt selects the row. When the producer never numbered the delivery
// (Attempt 0 — queue.JobRecord says that is the zero value), the most recent
// still-running attempt of the job is closed instead, so a Finish is never
// silently dropped.
//
// Idempotent: a row already closed (outcome no longer 'running') is left
// exactly as it is — no second event, no rewritten values. An unknown
// (job_id, attempt) is not an error; there is nothing to close.
func (s *RunSink) Finish(rec queue.RunRecord) error {
	if rec.JobID == "" {
		return errors.New("jobdb: run sink finish: empty job id")
	}
	ctx, cancel := s.ctx()
	defer cancel()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("jobdb: run sink finish: begin: %w", err)
	}
	defer tx.Rollback(context.Background()) // no-op after Commit

	if err := lockForJob(tx, rec.JobID); err != nil {
		return fmt.Errorf("jobdb: run sink finish: lock job %s: %w", rec.JobID, err)
	}

	// The row to close, locked so a concurrent Finish of the same attempt
	// serialises behind this one.
	var (
		runID    int64
		attempt  int
		finished string
	)
	row := tx.QueryRow(ctx, `
		SELECT run_id, attempt, outcome FROM job_runs
		WHERE job_id = $1 AND (
		    ($2 > 0 AND attempt = $2)
		    OR ($2 <= 0 AND outcome = 'running')
		)
		ORDER BY attempt DESC
		LIMIT 1 FOR UPDATE`, rec.JobID, rec.Attempt)
	err = row.Scan(&runID, &attempt, &finished)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Unknown job id (or nothing left to close): not an error.
		return nil
	case err != nil:
		return fmt.Errorf("jobdb: run sink finish: select run for %s: %w", rec.JobID, err)
	}
	if finished != "running" {
		// Already closed by an earlier Finish — idempotent no-op.
		return nil
	}

	finishedAt := rec.FinishedAt
	if finishedAt.IsZero() {
		finishedAt = time.Now().UTC()
	}
	outcome := rec.Outcome
	if outcome == "" {
		outcome = "completed"
	}

	if _, err := tx.Exec(ctx, `
		UPDATE job_runs
		SET finished_at = $3, outcome = $4, duration_ms = $5, cost_usd = $6, error = $7
		WHERE run_id = $1 AND job_id = $2`,
		runID, rec.JobID, finishedAt, outcome, rec.DurationMS, rec.CostUSD, rec.Error); err != nil {
		return fmt.Errorf("jobdb: run sink finish: update run %d of %s: %w", runID, rec.JobID, err)
	}

	// The event ledger: failed rounds say so, everything else finished.
	event := "finished"
	if outcome == "failed" {
		event = "failed"
	}
	detail, err := json.Marshal(map[string]any{
		"attempt":     attempt,
		"outcome":     outcome,
		"duration_ms": rec.DurationMS,
		"error":       rec.Error,
	})
	if err != nil {
		return fmt.Errorf("jobdb: run sink finish: marshal event detail for %s: %w", rec.JobID, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO job_events (job_id, event, from_status, to_status, actor, detail)
		VALUES ($1, $2, 'running', $3, 'jobdb-runsink', $4::jsonb)`,
		rec.JobID, event, outcome, detail); err != nil {
		return fmt.Errorf("jobdb: run sink finish: append event for %s: %w", rec.JobID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("jobdb: run sink finish: commit %s: %w", rec.JobID, err)
	}
	return nil
}
