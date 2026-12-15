// The relay side of the transactional outbox (card pgq-17): job_outbox
// rows are inserted by the store's rules; this package is what turns them
// into AMQP doorbells. One pass publishes the pending rows in id order —
// each row's doorbell confirmed before the pass commits — and marks it
// published with a `dispatched` ledger event in the same transaction. A
// pass whose publish fails rolls the whole transaction back: the rows stay
// pending and the next pass retries them, so delivery is at-least-once and
// the message id ("jobq-<outbox_id>") is what lets a consumer dedupe the
// occasional duplicate.
//
// The AMQP side is the caller's: Relay takes a DoorbellSender (jobsd
// wires it to internal/queue's dispatch publisher) and remembers which
// routing keys it has already declared, once per process.
package jobdb

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// relayBatch is how many pending rows one pass takes. FOR UPDATE SKIP
// LOCKED makes overlapping relays (a restart, a second node) share the
// backlog instead of fighting over it.
const relayBatch = 100

// relayRetentionDays is how long published outbox rows and unseen worker
// rows stay for the housekeeping pass (card pgq-17: 7 days).
const relayRetentionDays = 7

// RelayActor is the ledger actor for rows the relay writes: the dispatch
// event says "jobsd sent this doorbell", not which worker queued the job.
const RelayActor = "jobsd"

// relayLag keeps the mirror cursor behind now(): a transaction stamps
// updated_at when its statements run, not when it commits, so a cursor at
// the very edge can skip a row whose transaction commits late. 15s is
// three times the store's own 5s transaction bound.
const relayLag = 15 * time.Second

// OutboxRow is one pending job_outbox row as the relay sees it: the
// doorbell's payload plus the job's pool and affinity (from the jobs row;
// empty when the job is already gone, and the routing key is parsed
// instead).
type OutboxRow struct {
	ID         int64
	JobID      string
	RoutingKey string
	Reason     string
	Pool       string
	Affinity   string
	CreatedAt  time.Time
}

// Doorbell is this package's view of one dispatch message — the same
// shape internal/queue.Doorbell carries. The relay builds one per row;
// jobsd's sender converts it to the AMQP publish. (Two names for one
// shape: jobdb stays the row-level package and queue the AMQP one, and
// neither imports the other's internals.)
type Doorbell = queue.Doorbell

// DoorbellSender publishes one doorbell for a routing key. Declare is
// called once per routing key per Relay (the broker-side queues are
// idempotent to re-declare, but the round trip is not free).
type DoorbellSender interface {
	Declare(ctx context.Context, routingKey string) error
	SendDoorbell(ctx context.Context, routingKey string, d Doorbell) error
}

// Relay publishes the outbox backlog. One per process: declared remembers
// which routing keys already have their dispatch queue, and mu keeps
// passes serial (the LISTEN wake and the tick may fire together; a pass
// inside a pass would only fight over the same rows).
type Relay struct {
	Pool     *pgxpool.Pool
	Sender   DoorbellSender
	declared map[string]bool

	mu sync.Mutex
}

// NewRelay builds a relay over a pool. The sender owns the AMQP side.
func NewRelay(pool *pgxpool.Pool, sender DoorbellSender) *Relay {
	return &Relay{Pool: pool, Sender: sender, declared: map[string]bool{}}
}

// Pass publishes one batch of pending rows: select (FOR UPDATE SKIP
// LOCKED, id order), declare unseen keys, publish each doorbell with its
// confirm, mark the row and append its `dispatched` event — all in one
// transaction. It returns the number of rows published. Any publish or
// database error rolls the whole pass back and is returned: the rows stay
// pending, and a retry publishes them again (at-least-once).
func (r *Relay) Pass(ctx context.Context) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("jobdb: relay begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	rows, err := PendingOutbox(ctx, tx, relayBatch)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range rows {
		if !r.declared[row.RoutingKey] {
			if err := r.Sender.Declare(ctx, row.RoutingKey); err != nil {
				return n, fmt.Errorf("jobdb: relay declare %s: %w", row.RoutingKey, err)
			}
			r.declared[row.RoutingKey] = true
		}
		d := queue.Doorbell{
			JobID:    row.JobID,
			Pool:     row.Pool,
			Affinity: row.Affinity,
			Reason:   row.Reason,
			OutboxID: row.ID,
			At:       time.Now().UTC(),
		}
		if d.Pool == "" && d.Affinity == "" {
			// The job is gone (purged between the row and the read): the
			// routing key still says where the picker should look.
			d.Pool, d.Affinity, _ = strings.Cut(row.RoutingKey, ".")
		}
		if err := r.Sender.SendDoorbell(ctx, row.RoutingKey, d); err != nil {
			return n, fmt.Errorf("jobdb: relay send %s: %w", row.RoutingKey, err)
		}
		if err := MarkOutboxPublished(ctx, tx, row); err != nil {
			return n, err
		}
		n++
	}
	if err := tx.Commit(ctx); err != nil {
		return n, fmt.Errorf("jobdb: relay commit: %w", err)
	}
	committed = true
	return n, nil
}

// PendingOutbox selects up to limit unpublished rows in id order, locking
// them FOR UPDATE SKIP LOCKED so two relays never take the same row. The
// job's pool and affinity come along (LEFT JOIN: a purged job leaves the
// row's routing key as the only trace).
func PendingOutbox(ctx context.Context, tx pgx.Tx, limit int) ([]OutboxRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT o.id, o.job_id, o.routing_key, o.reason, o.created_at,
		       coalesce(j.pool, ''), coalesce(j.affinity, '')
		FROM job_outbox o
		LEFT JOIN jobs j ON j.id = o.job_id
		WHERE o.published_at IS NULL
		ORDER BY o.id
		FOR UPDATE OF o SKIP LOCKED
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("jobdb: pending outbox: %w", err)
	}
	defer rows.Close()

	var out []OutboxRow
	for rows.Next() {
		var r OutboxRow
		if err := rows.Scan(&r.ID, &r.JobID, &r.RoutingKey, &r.Reason,
			&r.CreatedAt, &r.Pool, &r.Affinity); err != nil {
			return nil, fmt.Errorf("jobdb: pending outbox scan: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobdb: pending outbox rows: %w", err)
	}
	return out, nil
}

// MarkOutboxPublished stamps the row's published_at and appends its
// `dispatched` event — the ledger says the doorbell went out, with the
// routing key, the outbox id and the reason that queued it. Both writes
// happen inside the relay's transaction, after the broker has confirmed
// the publish: committed means delivered, rolled back means pending.
func MarkOutboxPublished(ctx context.Context, tx pgx.Tx, row OutboxRow) error {
	if _, err := tx.Exec(ctx,
		`UPDATE job_outbox SET published_at = now() WHERE id = $1`, row.ID); err != nil {
		return fmt.Errorf("jobdb: mark outbox %d: %w", row.ID, err)
	}
	detail, err := json.Marshal(map[string]any{
		"routing_key": row.RoutingKey,
		"outbox_id":   row.ID,
		"reason":      row.Reason,
	})
	if err != nil {
		return fmt.Errorf("jobdb: dispatch detail %d: %w", row.ID, err)
	}
	if err := AppendEvent(ctx, tx, EventRow{
		JobID:  row.JobID,
		Event:  "dispatched",
		Actor:  RelayActor,
		Detail: detail,
	}); err != nil {
		return fmt.Errorf("jobdb: dispatch event %d: %w", row.ID, err)
	}
	return nil
}

// ExpireBackoffs is rule 5 of the outbox (the card's back-off timer): one
// doorbell row per ready job whose not_before fell in (since, until] and
// which has no pending row already. The window is half-open so consecutive
// ticks cover every instant exactly once; a job that became ready while
// its back-off was still running got rule 1's row, and the NOT EXISTS
// keeps the timer from ringing twice for it.
func ExpireBackoffs(ctx context.Context, q Querier, since, until time.Time) (int, error) {
	res, err := q.Exec(ctx, `
		INSERT INTO job_outbox (job_id, routing_key, reason)
		SELECT j.id, j.pool || '.' || j.affinity, 'backoff_over'
		FROM jobs j
		WHERE j.status = 'ready'
		  AND j.not_before IS NOT NULL
		  AND j.not_before > $1 AND j.not_before <= $2
		  AND NOT EXISTS (
			SELECT 1 FROM job_outbox o
			WHERE o.job_id = j.id AND o.published_at IS NULL)`,
		since, until)
	if err != nil {
		return 0, fmt.Errorf("jobdb: backoff timer: %w", err)
	}
	return int(res.RowsAffected()), nil
}

// Housekeep deletes what the queue no longer needs: published outbox rows
// older than the retention (the doorbell went out days ago; the ledger
// event is the record) and worker rows not seen for the retention (the
// worker is gone; its jobs' leases are the reaper's business). It returns
// how many rows each delete removed.
func Housekeep(ctx context.Context, pool *pgxpool.Pool) (outbox, workers int64, err error) {
	res, err := pool.Exec(ctx, `
		DELETE FROM job_outbox
		WHERE published_at IS NOT NULL
		  AND published_at < now() - make_interval(days => $1)`,
		relayRetentionDays)
	if err != nil {
		return 0, 0, fmt.Errorf("jobdb: housekeep outbox: %w", err)
	}
	outbox = res.RowsAffected()

	res, err = pool.Exec(ctx, `
		DELETE FROM workers
		WHERE last_seen < now() - make_interval(days => $1)`,
		relayRetentionDays)
	if err != nil {
		return outbox, 0, fmt.Errorf("jobdb: housekeep workers: %w", err)
	}
	workers = res.RowsAffected()
	return outbox, workers, nil
}

// JobsTouchedSince lists the jobs whose row or coordination files changed
// after cursor, up to now minus the mirror lag, with the cursor the next
// pass should start from. jobsd's mirror pass (db mode) uses it to catch
// writes made by other nodes against the shared database; the store
// re-selects each listed job under its flock, so a job listed twice (row
// and file) or raced by a later write still converges on the latest
// committed row.
func JobsTouchedSince(ctx context.Context, pool *pgxpool.Pool, cursor time.Time) (ids []string, next time.Time, err error) {
	edge := time.Now().UTC().Add(-relayLag)
	rows, err := pool.Query(ctx, `
		SELECT job_id FROM (
			SELECT id AS job_id, updated_at FROM jobs
			WHERE updated_at > $1 AND updated_at <= $2
			UNION ALL
			SELECT job_id, updated_at FROM job_files
			WHERE updated_at > $1 AND updated_at <= $2
		) t
		GROUP BY job_id
		ORDER BY job_id`, cursor, edge)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("jobdb: touched jobs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, time.Time{}, fmt.Errorf("jobdb: touched jobs scan: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, fmt.Errorf("jobdb: touched jobs rows: %w", err)
	}
	return ids, edge, nil
}

// OutboxStats is the backlog's shape for the metrics: how many rows are
// pending, and how old the oldest one is in seconds (0 when the backlog is
// empty). jobsd refreshes both after every relay pass.
func OutboxStats(ctx context.Context, pool *pgxpool.Pool) (pending int, oldestSeconds float64, err error) {
	err = pool.QueryRow(ctx, `
		SELECT count(*),
		       coalesce(extract(epoch from now() - min(created_at)), 0)
		FROM job_outbox WHERE published_at IS NULL`).
		Scan(&pending, &oldestSeconds)
	if err != nil {
		return 0, 0, fmt.Errorf("jobdb: outbox stats: %w", err)
	}
	return pending, oldestSeconds, nil
}

// ExpiredLeaseCount counts the in-flight jobs whose lease has expired —
// the same predicate the store's reaper uses (status claimed/running/
// paused, a lease owner, lease_until past), grace included. jobsd counts
// before each Recover so jobsd_leases_expired_total says how many the
// reaper put back, not how many it saw.
func ExpiredLeaseCount(ctx context.Context, q Querier, leaseSeconds int) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT count(*) FROM jobs
		WHERE status IN ('claimed','running','paused')
		  AND lease_owner IS NOT NULL
		  AND lease_until < now()
		  AND now() - pg_postmaster_start_time() > make_interval(secs => $1)`,
		leaseSeconds).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("jobdb: expired lease count: %w", err)
	}
	return n, nil
}