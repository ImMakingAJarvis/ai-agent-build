package jobdb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The relay (card jobdb-relay) is the one loop that turns outbox rows into
// doorbells and keeps the tables from growing without bound. It owns:
//
//   - the dispatch pass: pending job_outbox rows -> publish() -> published_at
//   - LISTEN job_outbox, so a committed row wakes a pass immediately
//   - a 2s tick, the backstop for a NOTIFY that was missed
//   - the reaper (sent rows past retention), the backoff_over pass, the
//     mirror pass and the hourly job_events prune.
//
// The pass is at-least-once: the publish happens inside the transaction
// that marks the row sent, so a crash between publish and commit redelivers
// the row. Consumers are expected to be idempotent on the outbox id
// (queue.PublishDoorbell sets it as the AMQP message id).
const (
	// relayBatch is how many rows one pass takes. Bounded because the
	// transaction holds row locks for as long as the publishes take.
	relayBatch = 100
	// relayTick is the backstop period. A NOTIFY is the fast path; this
	// is what runs when the listener connection dropped or the notify
	// was lost.
	relayTick = 2 * time.Second
	// relayReapEvery is the retention sweep for sent outbox rows.
	relayReapEvery = 15 * time.Second
	// relayBackoffEvery is how often the backoff_over pass looks for
	// jobs whose not_before has come due.
	relayBackoffEvery = 15 * time.Second
	// relayMirrorEvery is how often the mirror pass re-reads moved jobs.
	relayMirrorEvery = 5 * time.Second
	// relayPruneEvery is the job_events prune period.
	relayPruneEvery = time.Hour
)

// Default retentions. Both are overridable through RelayOptions and
// through the environment (JARVIS_JOBDB_OUTBOX_RETENTION,
// JARVIS_JOBDB_EVENT_RETENTION, a Go duration each), so an owner can
// tighten them without a rebuild.
const (
	DefaultOutboxRetention = 72 * time.Hour
	DefaultEventRetention  = 30 * 24 * time.Hour
)

// mirrorCursorSetting is where the mirror pass keeps "how far up the
// updated_at axis have I read". One row, shared by every node, so a node
// that restarts picks up where the last one stopped.
const mirrorCursorSetting = "relay.mirror_cursor"

// Logger is the slice of a logger the relay uses. *log.Logger satisfies
// it; the relay never logs at a level it cannot print.
type Logger interface {
	Printf(format string, args ...any)
}

// RelayOptions tunes the loop. The zero value is the documented default
// and is what Relay uses.
type RelayOptions struct {
	// OutboxRetention is how long a sent outbox row is kept before the
	// reaper deletes it. <= 0 means DefaultOutboxRetention.
	OutboxRetention time.Duration
	// EventRetention is how far back job_events goes before the hourly
	// prune. <= 0 means DefaultEventRetention.
	EventRetention time.Duration
	// Tick, ReapEvery, BackoffEvery, MirrorEvery and PruneEvery override
	// the loop periods; <= 0 means the default for that period.
	Tick, ReapEvery, BackoffEvery, MirrorEvery, PruneEvery time.Duration
	// Batch is the row limit per pass; <= 0 means relayBatch.
	Batch int
	// Mirror writes one job's documents for this node. nil means the
	// default file mirror (see defaultMirror); a function that returns
	// nil is what a store with its own writer passes here.
	Mirror func(ctx context.Context, jobID string, spec, state []byte) error
	// MirrorDir is the directory the default file mirror writes into;
	// empty means MirrorDirEnv, falling back to
	// ~/.local/share/jarvis/jobs — the live file store's layout.
	MirrorDir string
	// OnPass, when set, is called once per pass with the pass duration,
	// the number of rows published and the pass error (nil on success).
	// The relay itself does not act on the result — it is the hook a
	// metrics collector (cmd/jobsd) hangs its histogram on.
	OnPass func(d time.Duration, published int, err error)
	// OnMirrorErr, when set, is called for every job whose mirror write
	// fails, before the pass aborts. Like OnPass it is observation only.
	OnMirrorErr func(err error)
}

// MirrorDirEnv names the environment variable holding the mirror
// directory. scripts/ and the service units set it; the default is the
// file store's own data directory so a db-mode node and a file-mode node
// write to the same place.
const MirrorDirEnv = "JARVIS_JOB_MIRROR_DIR"

func (o RelayOptions) outboxRetention() time.Duration {
	if o.OutboxRetention > 0 {
		return o.OutboxRetention
	}
	return envDuration("JARVIS_JOBDB_OUTBOX_RETENTION", DefaultOutboxRetention)
}

func (o RelayOptions) eventRetention() time.Duration {
	if o.EventRetention > 0 {
		return o.EventRetention
	}
	return envDuration("JARVIS_JOBDB_EVENT_RETENTION", DefaultEventRetention)
}

func (o RelayOptions) tick() time.Duration {
	if o.Tick > 0 {
		return o.Tick
	}
	return relayTick
}

func (o RelayOptions) batch() int {
	if o.Batch > 0 {
		return o.Batch
	}
	return relayBatch
}

func envDuration(name string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return def
	}
	return d
}

// Publisher is what the relay hands a pending row to. key is the row's
// routing key ("<pool>.<affinity>"), outboxID the row id (the same number
// the NOTIFY carried, so a consumer can deduplicate) and jobID the job
// behind it. A non-nil error fails the whole pass.
type Publisher = func(key string, outboxID int64, jobID string) error

// Relay runs the relay loop until ctx is done, with the default options,
// and returns ctx.Err(). Use RelayOptions to tune it; the loop is the
// only place the housekeeping runs, so there is exactly one of these per
// node.
func Relay(ctx context.Context, pool *pgxpool.Pool, publish Publisher, log Logger) error {
	return RelayLoop(ctx, pool, RelayOptions{}, publish, log)
}

// RelayLoop is Relay with options. It blocks until ctx is cancelled and
// then returns ctx.Err(); a pass or a housekeeping failure is logged and
// retried on the next tick, it does not end the loop — a relay that gives
// up on the first error would leave the queue silent.
func RelayLoop(ctx context.Context, pool *pgxpool.Pool, opts RelayOptions, publish Publisher, log Logger) error {
	if pool == nil {
		return errors.New("jobdb: Relay: nil pool")
	}
	if publish == nil {
		return errors.New("jobdb: Relay: nil publish")
	}
	if log == nil {
		log = discardLogger{}
	}

	// The listener needs a connection of its own: LISTEN is per-session,
	// and a pooled connection may be handed to someone else mid-loop.
	listener, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("jobdb: relay listener: %w", err)
	}
	defer listener.Release()
	if _, err := listener.Exec(ctx, "LISTEN job_outbox"); err != nil {
		return fmt.Errorf("jobdb: relay LISTEN: %w", err)
	}

	// notifications is buffered so a burst of NOTIFYs while a pass runs
	// costs one extra pass, not a blocked publisher.
	notifications := make(chan *pgconn.Notification, 16)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			n, err := listener.Conn().WaitForNotification(ctx)
			if err != nil {
				// Context done, or the session died: the tick covers
				// the rest until the loop itself ends.
				return
			}
			select {
			case notifications <- n:
			case <-ctx.Done():
				return
			}
		}
	}()
	defer wg.Wait()

	ticks := time.NewTicker(opts.tick())
	defer ticks.Stop()
	reap := time.NewTicker(period(opts.ReapEvery, relayReapEvery))
	defer reap.Stop()
	backoff := time.NewTicker(period(opts.BackoffEvery, relayBackoffEvery))
	defer backoff.Stop()
	mirror := time.NewTicker(period(opts.MirrorEvery, relayMirrorEvery))
	defer mirror.Stop()
	prune := time.NewTicker(period(opts.PruneEvery, relayPruneEvery))
	defer prune.Stop()

	// One pass at a time: a NOTIFY during a pass coalesces into the next
	// one instead of opening a second transaction over the same rows.
	var running sync.Mutex
	pass := func(why string) {
		if !running.TryLock() {
			return
		}
		defer running.Unlock()
		n, err := RelayPass(ctx, pool, opts, publish)
		if err != nil && ctx.Err() == nil {
			log.Printf("jobdb: relay pass (%s): %v", why, err)
			return
		}
		if n > 0 {
			log.Printf("jobdb: relay pass (%s): published %d", why, n)
		}
	}

	housekeep := func(name string, fn func(context.Context) (string, error)) {
		if ctx.Err() != nil {
			return
		}
		msg, err := fn(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("jobdb: relay %s: %v", name, err)
			return
		}
		if msg != "" {
			log.Printf("jobdb: relay %s: %s", name, msg)
		}
	}

	// First thing: drain whatever is already pending, then take stock.
	pass("startup")
	housekeep("backoff_over", func(ctx context.Context) (string, error) { return BackoffOver(ctx, pool) })
	housekeep("mirror", func(ctx context.Context) (string, error) { return MirrorPass(ctx, pool, opts) })
	housekeep("prune", func(ctx context.Context) (string, error) { return PruneEvents(ctx, pool, opts.eventRetention()) })

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-notifications:
			pass("notify")
		case <-ticks.C:
			pass("tick")
		case <-reap.C:
			housekeep("reaper", func(ctx context.Context) (string, error) {
				return ReapOutbox(ctx, pool, opts.outboxRetention())
			})
		case <-backoff.C:
			housekeep("backoff_over", func(ctx context.Context) (string, error) { return BackoffOver(ctx, pool) })
		case <-mirror.C:
			housekeep("mirror", func(ctx context.Context) (string, error) { return MirrorPass(ctx, pool, opts) })
		case <-prune.C:
			housekeep("prune", func(ctx context.Context) (string, error) { return PruneEvents(ctx, pool, opts.eventRetention()) })
		}
	}
}

func period(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// RelayPass runs one dispatch pass and returns how many rows it published.
//
// The rows are locked with FOR UPDATE SKIP LOCKED, so two relays on
// different nodes (or two passes of the same node) take disjoint sets and
// never publish the same row twice. Each row is marked published only
// after publish() has answered for it, and one publish error rolls the
// whole pass back: the rows stay pending and the next pass retries them.
// That is deliberate — a partial pass would publish the tail of a batch
// while the head that failed sits unpublished and unlogged.
func RelayPass(ctx context.Context, pool *pgxpool.Pool, opts RelayOptions, publish Publisher) (int, error) {
	start := time.Now()
	n, err := relayPass(ctx, pool, opts, publish)
	if opts.OnPass != nil {
		opts.OnPass(time.Since(start), n, err)
	}
	return n, err
}

func relayPass(ctx context.Context, pool *pgxpool.Pool, opts RelayOptions, publish Publisher) (int, error) {
	if pool == nil {
		return 0, errors.New("jobdb: RelayPass: nil pool")
	}
	if publish == nil {
		return 0, errors.New("jobdb: RelayPass: nil publish")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("jobdb: relay pass: acquire: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("jobdb: relay pass: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed

	rows, err := tx.Query(ctx, `
		SELECT id, routing_key, job_id
		FROM job_outbox
		WHERE published_at IS NULL
		ORDER BY id
		FOR UPDATE SKIP LOCKED
		LIMIT $1`, opts.batch())
	if err != nil {
		return 0, fmt.Errorf("jobdb: relay pass: select pending: %w", err)
	}

	type pending struct {
		id   int64
		key  string
		job  string
		sent bool
	}
	var batch []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.key, &p.job); err != nil {
			rows.Close()
			return 0, fmt.Errorf("jobdb: relay pass: scan: %w", err)
		}
		batch = append(batch, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("jobdb: relay pass: rows: %w", err)
	}
	rows.Close()

	for _, p := range batch {
		if err := publish(p.key, p.id, p.job); err != nil {
			// Roll back: nothing in this pass is marked sent, so every
			// row — including the ones already published — is pending
			// again and the next pass redelivers all of them.
			return 0, fmt.Errorf("jobdb: relay pass: publish outbox %d (job %s): %w", p.id, p.job, err)
		}
		p.sent = true
		if _, err := tx.Exec(ctx, `
			UPDATE job_outbox SET published_at = now() WHERE id = $1`, p.id); err != nil {
			return 0, fmt.Errorf("jobdb: relay pass: mark outbox %d sent: %w", p.id, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("jobdb: relay pass: commit: %w", err)
	}
	return len(batch), nil
}

// ReapOutbox deletes outbox rows that are already published and older
// than retention. Pending rows are never touched — an unpublished row is
// work that has not been done, however old it looks. Returns what it
// deleted as a one-line summary for the log.
func ReapOutbox(ctx context.Context, pool *pgxpool.Pool, retention time.Duration) (string, error) {
	if retention <= 0 {
		retention = DefaultOutboxRetention
	}
	tag, err := pool.Exec(ctx, `
		DELETE FROM job_outbox
		WHERE published_at IS NOT NULL
		  AND published_at < now() - $1::interval`,
		retention.String())
	if err != nil {
		return "", fmt.Errorf("jobdb: reap outbox: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", nil
	}
	return fmt.Sprintf("reaped %d sent rows older than %s", tag.RowsAffected(), retention), nil
}

// BackoffOver fires a doorbell for every ready job whose not_before has
// come due and that has no pending outbox row yet.
//
// The schema keeps not_before on jobs (state->>'not_before'), not on the
// outbox — a row is either pending or published, it has no schedule of its
// own — so "the rows whose not_before has passed" are the jobs behind
// them. Without this pass a job that waited out its backoff would sit
// ready with nobody ringing the doorbell: the store wrote the row before
// the delay and the delay is what expired. reason is "backoff_over" so the
// consumer can tell a wake from a schedule.
func BackoffOver(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	tag, err := pool.Exec(ctx, `
		INSERT INTO job_outbox (job_id, routing_key, reason)
		SELECT j.id, j.pool || '.' || j.affinity, 'backoff_over'
		FROM jobs j
		WHERE j.status = 'ready'
		  AND j.not_before IS NOT NULL
		  AND j.not_before <= now()
		  AND NOT EXISTS (
			SELECT 1 FROM job_outbox o
			WHERE o.job_id = j.id AND o.published_at IS NULL)`)
	if err != nil {
		return "", fmt.Errorf("jobdb: backoff_over: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", nil
	}
	return fmt.Sprintf("fired backoff_over for %d jobs", tag.RowsAffected()), nil
}

// MirrorPass re-reads the jobs whose updated_at moved since the last
// cursor and writes their documents for this node, then advances the
// cursor. The cursor is a store setting, so a node that restarts carries
// on from where the last one left off rather than re-mirroring the world.
//
// The writer is opts.Mirror (defaultMirror when unset); a node whose store
// owns the mirror passes its own.
func MirrorPass(ctx context.Context, pool *pgxpool.Pool, opts RelayOptions) (string, error) {
	write := opts.Mirror
	if write == nil {
		var err error
		write, err = defaultMirror(opts.mirrorDir())
		if err != nil {
			return "", err
		}
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return "", fmt.Errorf("jobdb: mirror: acquire: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("jobdb: mirror: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	cursor, err := mirrorCursor(ctx, tx)
	if err != nil {
		return "", err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, spec, state, updated_at
		FROM jobs
		WHERE updated_at > $1
		ORDER BY updated_at, id
		LIMIT 500`, cursor)
	if err != nil {
		return "", fmt.Errorf("jobdb: mirror: select moved jobs: %w", err)
	}
	var (
		moved []struct {
			id          string
			spec, state []byte
		}
		watermark = cursor
	)
	for rows.Next() {
		var (
			id        string
			spec, st  []byte
			updatedAt time.Time
		)
		if err := rows.Scan(&id, &spec, &st, &updatedAt); err != nil {
			rows.Close()
			return "", fmt.Errorf("jobdb: mirror: scan: %w", err)
		}
		moved = append(moved, struct {
			id          string
			spec, state []byte
		}{id, spec, st})
		if updatedAt.After(watermark) {
			watermark = updatedAt
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", fmt.Errorf("jobdb: mirror: rows: %w", err)
	}
	rows.Close()

	for _, m := range moved {
		if err := write(ctx, m.id, m.spec, m.state); err != nil {
			// Nothing is committed: the cursor stays put and the next
			// pass re-reads the same jobs.
			err = fmt.Errorf("jobdb: mirror: write job %s: %w", m.id, err)
			if opts.OnMirrorErr != nil {
				opts.OnMirrorErr(err)
			}
			return "", err
		}
	}

	if len(moved) > 0 && watermark.After(cursor) {
		if err := PutSetting(ctx, tx, mirrorCursorSetting, watermark.UTC().Format(time.RFC3339Nano)); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("jobdb: mirror: commit: %w", err)
	}
	if len(moved) == 0 {
		return "", nil
	}
	return fmt.Sprintf("mirrored %d jobs up to %s", len(moved), watermark.UTC().Format(time.RFC3339)), nil
}

func mirrorCursor(ctx context.Context, q Querier) (time.Time, error) {
	value, err := GetSetting(ctx, q, mirrorCursorSetting)
	if err != nil {
		return time.Time{}, err
	}
	if value == "" {
		// First pass on a fresh store: everything is "moved".
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		// A corrupt cursor is worse than a full re-mirror, but not a
		// reason to stop: start over from the beginning.
		return time.Time{}, nil
	}
	return t, nil
}

func (o RelayOptions) mirrorDir() string {
	if o.MirrorDir != "" {
		return o.MirrorDir
	}
	return defaultMirrorDir()
}

// defaultMirrorDir is the file store's own directory: the db-mode mirror
// writes the same job.json/state.json a file-mode node would, so the two
// backends are interchangeable on disk.
func defaultMirrorDir() string {
	if dir := strings.TrimSpace(os.Getenv(MirrorDirEnv)); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "jarvis", "jobs")
}

// defaultMirror writes one job's documents into <dir>/<jobID>/ as
// job.json and state.json, each through a temporary file and a rename so
// a reader never sees half a document.
func defaultMirror(dir string) (func(context.Context, string, []byte, []byte) error, error) {
	if dir == "" {
		return nil, errors.New("jobdb: mirror: no directory (set " + MirrorDirEnv + ")")
	}
	return func(_ context.Context, jobID string, spec, state []byte) error {
		sub := filepath.Join(dir, jobID)
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return err
		}
		for name, body := range map[string][]byte{"job.json": spec, "state.json": state} {
			if err := writeFileAtomic(sub, name, body); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func writeFileAtomic(dir, name string, body []byte) error {
	tmp, err := os.CreateTemp(dir, name+".tmp*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, name))
}

// PruneEvents deletes ledger rows older than retention.
//
// job_events is append-only by trigger, so the prune has to lift the
// trigger for the duration of the delete and put it back — inside one
// transaction, so a failure leaves the table as it was. That needs table
// ownership: a role that is not the owner gets a permission error back,
// which is returned rather than swallowed, because the ledger growing
// without bound is the owner's problem to see.
func PruneEvents(ctx context.Context, pool *pgxpool.Pool, retention time.Duration) (string, error) {
	if retention <= 0 {
		retention = DefaultEventRetention
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return "", fmt.Errorf("jobdb: prune events: acquire: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("jobdb: prune events: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, `ALTER TABLE job_events DISABLE TRIGGER job_events_append_only`); err != nil {
		return "", fmt.Errorf("jobdb: prune events: lift append-only trigger: %w", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM job_events WHERE at < now() - $1::interval`, retention.String())
	if err != nil {
		return "", fmt.Errorf("jobdb: prune events: delete: %w", err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE job_events ENABLE TRIGGER job_events_append_only`); err != nil {
		return "", fmt.Errorf("jobdb: prune events: restore append-only trigger: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("jobdb: prune events: commit: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", nil
	}
	return fmt.Sprintf("pruned %d events older than %s", tag.RowsAffected(), retention), nil
}

// discardLogger is the Logger used when the caller passes nil.
type discardLogger struct{}

func (discardLogger) Printf(string, ...any) {}
