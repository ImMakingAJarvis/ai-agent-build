package jobdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Workers (card pgq-18): the rows that say which pickers exist and what
// each one is doing right now. A `next` call upserts its own row, so an
// idle worker shows up beside a busy one — `jarvis-jobs nodes` is the
// answer to "is the cloud lane actually running", without sshing to the
// box or reading a pid file.
type WorkerRow struct {
	ID        string         // '<node>/<lane|pool|all>/<n>'
	Node      string         // JARVIS_NODE, else "box"
	Pool      string         // the pool this worker serves
	Info      map[string]any // version, pid, lane, model, ...
	JobID     string         // "" when idle
	StartedAt time.Time
	LastSeen  time.Time
}

// UpsertWorker writes one worker row and stamps last_seen. started_at is
// kept from the first sighting: a worker that restarts under the same id
// keeps its original start, so an uptime column means something.
func UpsertWorker(ctx context.Context, q Querier, w WorkerRow) error {
	if w.ID == "" {
		return errors.New("jobdb: UpsertWorker: worker id is required")
	}
	info := w.Info
	if info == nil {
		info = map[string]any{}
	}
	b, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("jobdb: marshal worker %s info: %w", w.ID, err)
	}
	if w.LastSeen.IsZero() {
		w.LastSeen = time.Now().UTC()
	}
	var jobID any
	if w.JobID != "" {
		jobID = w.JobID
	}
	_, err = q.Exec(ctx, `
		INSERT INTO workers (worker_id, node, pool, info, job_id, started_at, last_seen)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (worker_id) DO UPDATE SET
			node = EXCLUDED.node,
			pool = EXCLUDED.pool,
			info = EXCLUDED.info,
			job_id = EXCLUDED.job_id,
			last_seen = EXCLUDED.last_seen`,
		w.ID, w.Node, w.Pool, b, jobID, w.StartedAt, w.LastSeen)
	if err != nil {
		return fmt.Errorf("jobdb: upsert worker %s: %w", w.ID, err)
	}
	return nil
}

// ListWorkers returns every worker row, busiest id first.
func ListWorkers(ctx context.Context, q Querier) ([]WorkerRow, error) {
	rows, err := q.Query(ctx, `
		SELECT worker_id, node, pool, info, coalesce(job_id, ''), started_at, last_seen
		FROM workers ORDER BY worker_id`)
	if err != nil {
		return nil, fmt.Errorf("jobdb: list workers: %w", err)
	}
	defer rows.Close()
	var out []WorkerRow
	for rows.Next() {
		var w WorkerRow
		var info []byte
		if err := rows.Scan(&w.ID, &w.Node, &w.Pool, &info, &w.JobID, &w.StartedAt, &w.LastSeen); err != nil {
			return nil, fmt.Errorf("jobdb: scan worker: %w", err)
		}
		if len(info) > 0 {
			if err := json.Unmarshal(info, &w.Info); err != nil {
				// A row written by an older binary must not hide the
				// others: keep the row, drop the unreadable info.
				w.Info = nil
			}
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobdb: list workers: %w", err)
	}
	return out, nil
}

// RecomputeAffinity applies a new default affinity to every ready job whose
// affinity is not pinned by a node: tag or an "any" job. Called by
// `jarvis-jobs db default-affinity <box|any>` (card pgq-18): changing the
// default must move the queue, not only future jobs.
//
// A job pinned by a "node:<n>" tag or already tagged "anywhere" keeps its
// affinity — the default is what an unpinned job gets, and rewriting a
// pinned one would move work onto nodes that cannot run it. The spec JSON
// carries the tags, so the pin is read from there.
func RecomputeAffinity(ctx context.Context, q Querier, def string) (int64, error) {
	if def == "" {
		return 0, errors.New("jobdb: RecomputeAffinity: affinity is required")
	}
	tag, err := q.Exec(ctx, `
		UPDATE jobs SET affinity = $1, updated_at = now()
		WHERE status IN ('ready', 'waiting')
		  AND NOT (coalesce(spec->'tags', '[]'::jsonb) @> '["anywhere"]'::jsonb)
		  AND NOT EXISTS (
			SELECT 1 FROM jsonb_array_elements_text(coalesce(spec->'tags', '[]'::jsonb)) AS t(tag)
			WHERE t.tag LIKE 'node:%')`, def)
	if err != nil {
		return 0, fmt.Errorf("jobdb: recompute affinity: %w", err)
	}
	return tag.RowsAffected(), nil
}

// GetWorker reads one worker row ("" / false when it is not there).
func GetWorker(ctx context.Context, q Querier, id string) (WorkerRow, bool, error) {
	var w WorkerRow
	var info []byte
	err := q.QueryRow(ctx, `
		SELECT worker_id, node, pool, info, coalesce(job_id, ''), started_at, last_seen
		FROM workers WHERE worker_id = $1`, id).
		Scan(&w.ID, &w.Node, &w.Pool, &info, &w.JobID, &w.StartedAt, &w.LastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerRow{}, false, nil
	}
	if err != nil {
		return WorkerRow{}, false, fmt.Errorf("jobdb: get worker %s: %w", id, err)
	}
	if len(info) > 0 {
		_ = json.Unmarshal(info, &w.Info)
	}
	return w, true, nil
}
