// workers.go — the workers table: the fleet's roll call, written here.
//
// One row per worker process (worker_id '<node>/<lane-or-pool>/<n>'),
// written by the lease keeper and by `next -wait` on start and on every
// heartbeat. The write path follows the package's rule for database
// writes in files and dual mode: a failure is never the caller's
// problem — the error is logged (once per distinct message, so a
// heartbeat against a dead database does not spam the log) and
// swallowed. A heartbeat that cannot reach the database must not take
// the round down with it.
//
// The lane parameter lands in the workers.pool column: the lane→pool
// rename (card jobs-lanes-and-next-wait) made the column's name pool,
// while the callers still speak of lanes.
package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// workerWriteTimeout caps one upsert when the caller's context carries
// no shorter deadline — a heartbeat must not hang on a wedged database.
const workerWriteTimeout = 5 * time.Second

// Worker is one row of the workers table, as ListWorkers returns it.
type Worker struct {
	ID       string    // worker_id, '<node>/<lane-or-pool>/<n>'
	Node     string    // the machine the worker runs on
	Lane     string    // the workers.pool column: the lane/pool it serves
	State    string    // info->>'state' — what the worker last reported, "" when unset
	LastSeen time.Time // last check-in (last_seen)
}

// UpsertWorker inserts or updates the row keyed by the worker id and
// sets last_seen = now(). The info jsonb is merged: the pid (when
// non-empty) and every entry of extra are laid over whatever the row
// already carried, so keys from earlier check-ins survive until they
// are replaced. node and pool (the lane) are overwritten — the newest
// report of a worker wins.
//
// It never fails the caller: a database error is logged (once per
// distinct message) and swallowed, and the error return is always nil.
// The return is kept for the signature's callers to branch on later if
// the contract ever changes; today it is nil on every path.
func UpsertWorker(ctx context.Context, pool *pgxpool.Pool, id, node, lane, pid string, extra map[string]any) error {
	if id == "" {
		logWorkerError("UpsertWorker: empty worker id — nothing written")
		return nil
	}
	if pool == nil {
		logWorkerError("UpsertWorker %s: no pool — heartbeat dropped", id)
		return nil
	}

	// The info document: the extras plus the pid.
	info := make(map[string]any, len(extra)+1)
	for k, v := range extra {
		info[k] = v
	}
	if pid != "" {
		info["pid"] = pid
	}
	body, err := json.Marshal(info)
	if err != nil {
		// map[string]any of JSON-safe values cannot fail here in
		// practice; a failure means the caller passed something odd.
		logWorkerError("UpsertWorker %s: marshal info: %v", id, err)
		return nil
	}

	wctx, cancel := context.WithTimeout(ctx, workerWriteTimeout)
	defer cancel()

	_, err = pool.Exec(wctx, `
		INSERT INTO workers (worker_id, node, pool, info)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (worker_id) DO UPDATE SET
			node      = EXCLUDED.node,
			pool      = EXCLUDED.pool,
			info      = workers.info || EXCLUDED.info,
			last_seen = now()`,
		id, node, lane, body)
	if err != nil {
		logWorkerError("UpsertWorker %s: %v", id, err)
		return nil // swallowed: a heartbeat must never fail the caller
	}
	return nil
}

// ListWorkers returns the fleet, newest check-in first. The State field
// is the worker's last reported info->>'state' ("" when it never
// reported one). Unlike UpsertWorker this is a read the caller may
// branch on: a database that cannot answer comes back as an error.
func ListWorkers(ctx context.Context, pool *pgxpool.Pool) ([]Worker, error) {
	if pool == nil {
		return nil, fmt.Errorf("agentjob: ListWorkers: no pool")
	}
	rows, err := pool.Query(ctx, `
		SELECT worker_id, node, pool, COALESCE(info->>'state', ''), last_seen
		  FROM workers
	 	 ORDER BY last_seen DESC`)
	if err != nil {
		return nil, fmt.Errorf("agentjob: list workers: %w", err)
	}
	defer rows.Close()
	var out []Worker
	for rows.Next() {
		var w Worker
		if err := rows.Scan(&w.ID, &w.Node, &w.Lane, &w.State, &w.LastSeen); err != nil {
			return nil, fmt.Errorf("agentjob: list workers: scan: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// logWorkerError prints one line per distinct message: a worker
// heartbeating against a database that is down would otherwise log the
// same failure every few seconds. The seen-set is capped so a stream of
// varying errors (ids, timestamps in the text) cannot grow it forever —
// past the cap it is cleared and logging starts again.
var (
	workerLogMu  sync.Mutex
	workerLogged = map[string]bool{}
	workerLogCap = 64
)

func logWorkerError(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	workerLogMu.Lock()
	defer workerLogMu.Unlock()
	if workerLogged[msg] {
		return
	}
	if len(workerLogged) >= workerLogCap {
		workerLogged = map[string]bool{}
	}
	workerLogged[msg] = true
	log.Printf("agentjob: %s", msg)
}
