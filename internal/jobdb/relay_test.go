package jobdb_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// The relay side (card pgq-17): rows published in id order and marked, a
// failed publish leaving them pending, the `dispatched` ledger event, the
// back-off timer's exactly-one-row-per-passed-not_before, housekeeping,
// the mirror cursor query and the lease count. Fresh schema per test
// (jobdbtest); skip without JARVIS_TEST_PG_DSN.

// fakeSender records what the relay asked the broker for. failOn makes
// SendDoorbell fail for exactly the listed outbox ids.
type fakeSender struct {
	declared []string
	sent     []jobdb.Doorbell
	keys     []string
	failOn   map[int64]bool
}

func (f *fakeSender) Declare(ctx context.Context, routingKey string) error {
	f.declared = append(f.declared, routingKey)
	return nil
}

func (f *fakeSender) SendDoorbell(ctx context.Context, routingKey string, d jobdb.Doorbell) error {
	f.keys = append(f.keys, routingKey)
	if f.failOn[d.OutboxID] {
		return fmt.Errorf("broker unreachable")
	}
	f.sent = append(f.sent, d)
	return nil
}

func seedOutbox(t *testing.T, ctx context.Context, q jobdb.Querier, jobID, key, reason string) int64 {
	t.Helper()
	var id int64
	if err := q.QueryRow(ctx,
		`INSERT INTO job_outbox (job_id, routing_key, reason) VALUES ($1, $2, $3) RETURNING id`,
		jobID, key, reason).Scan(&id); err != nil {
		t.Fatalf("seed outbox row: %v", err)
	}
	return id
}

func TestRelayPassPublishesInIDOrderAndMarks(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	// Two jobs, two outbox rows — inserted a-then-b so id order is the
	// insert order.
	for _, id := range []string{"job-a", "job-b"} {
		r := row(id)
		if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}
	idA := seedOutbox(t, ctx, pool, "job-a", "brain.box", "requeued")
	idB := seedOutbox(t, ctx, pool, "job-b", "brain.box", "dep_unblocked")

	sender := &fakeSender{}
	relay := jobdb.NewRelay(pool, sender)
	n, err := relay.Pass(ctx)
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if n != 2 {
		t.Errorf("published = %d, want 2", n)
	}
	// id order, one doorbell per row, pool/affinity from the job row.
	if len(sender.sent) != 2 {
		t.Fatalf("sent = %d doorbells, want 2", len(sender.sent))
	}
	if sender.sent[0].OutboxID != idA || sender.sent[1].OutboxID != idB {
		t.Errorf("doorbell order = [%d %d], want [%d %d]",
			sender.sent[0].OutboxID, sender.sent[1].OutboxID, idA, idB)
	}
	if sender.sent[0].JobID != "job-a" || sender.sent[0].Reason != "requeued" {
		t.Errorf("first doorbell = %+v, want job-a/requeued", sender.sent[0])
	}
	if sender.sent[0].Pool != "brain" || sender.sent[0].Affinity != "box" {
		t.Errorf("pool/affinity = %q/%q, want brain/box", sender.sent[0].Pool, sender.sent[0].Affinity)
	}
	if sender.sent[0].At.IsZero() {
		t.Error("doorbell At is zero")
	}
	// Each routing key declared once.
	if len(sender.declared) != 1 || sender.declared[0] != "brain.box" {
		t.Errorf("declared = %v, want [brain.box]", sender.declared)
	}

	// Both rows marked published.
	var pending int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&pending); err != nil {
		t.Fatalf("pending count: %v", err)
	}
	if pending != 0 {
		t.Errorf("pending after pass = %d, want 0", pending)
	}

	// A `dispatched` event per row, actor jobsd, detail naming the row.
	var evCount int
	var detail string
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_events WHERE event = 'dispatched'`).Scan(&evCount); err != nil {
		t.Fatalf("event count: %v", err)
	}
	if evCount != 2 {
		t.Errorf("dispatched events = %d, want 2", evCount)
	}
	if err := pool.QueryRow(ctx,
		`SELECT detail::text FROM job_events WHERE event = 'dispatched' AND job_id = 'job-a'`).
		Scan(&detail); err != nil {
		t.Fatalf("event detail: %v", err)
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(detail), &d); err != nil {
		t.Fatalf("detail json: %v", err)
	}
	if d["routing_key"] != "brain.box" || d["reason"] != "requeued" {
		t.Errorf("detail = %v, want routing_key brain.box, reason requeued", d)
	}
	if fmt.Sprint(d["outbox_id"]) != fmt.Sprint(idA) {
		t.Errorf("detail outbox_id = %v, want %d", d["outbox_id"], idA)
	}
	var actor string
	if err := pool.QueryRow(ctx,
		`SELECT actor FROM job_events WHERE event = 'dispatched' AND job_id = 'job-a'`).
		Scan(&actor); err != nil {
		t.Fatalf("event actor: %v", err)
	}
	if actor != jobdb.RelayActor {
		t.Errorf("actor = %q, want %q", actor, jobdb.RelayActor)
	}

	// A second pass finds nothing (and declares nothing new).
	n, err = relay.Pass(ctx)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if n != 0 || len(sender.sent) != 2 {
		t.Errorf("second pass: n=%d sent=%d, want 0/2", n, len(sender.sent))
	}
}

func TestRelayPassFailureLeavesRowsPending(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	for _, id := range []string{"job-a", "job-b"} {
		r := row(id)
		if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}
	idA := seedOutbox(t, ctx, pool, "job-a", "brain.box", "requeued")
	idB := seedOutbox(t, ctx, pool, "job-b", "brain.box", "requeued")

	// The second row's publish fails: the whole pass rolls back — even
	// the first row's mark and event.
	sender := &fakeSender{failOn: map[int64]bool{idB: true}}
	relay := jobdb.NewRelay(pool, sender)
	if _, err := relay.Pass(ctx); err == nil {
		t.Fatal("pass with a failing send must return an error")
	}
	var pending int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&pending); err != nil {
		t.Fatalf("pending count: %v", err)
	}
	if pending != 2 {
		t.Errorf("pending after failed pass = %d, want 2 (rollback)", pending)
	}
	var evCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_events WHERE event = 'dispatched'`).Scan(&evCount); err != nil {
		t.Fatalf("event count: %v", err)
	}
	if evCount != 0 {
		t.Errorf("dispatched events after rollback = %d, want 0", evCount)
	}

	// The broker recovers: the retry publishes both, in order, and marks
	// both — at-least-once, the first doorbell duplicated by the retry.
	sender.failOn = nil
	n, err := relay.Pass(ctx)
	if err != nil {
		t.Fatalf("retry pass: %v", err)
	}
	if n != 2 {
		t.Errorf("retry published = %d, want 2", n)
	}
	if len(sender.sent) != 3 {
		t.Errorf("total sends = %d, want 3 (one failed attempt is not recorded as sent)", len(sender.sent))
	}
	// The retry re-sends both, in id order: the first attempt's job-a
	// doorbell went to the broker before the rollback (at-least-once).
	if sender.sent[1].OutboxID != idA || sender.sent[2].OutboxID != idB {
		t.Errorf("retry order = [%d %d], want [%d %d]",
			sender.sent[1].OutboxID, sender.sent[2].OutboxID, idA, idB)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_outbox WHERE published_at IS NOT NULL`).Scan(&pending); err != nil {
		t.Fatalf("published count: %v", err)
	}
	if pending != 2 {
		t.Errorf("published rows = %d, want 2", pending)
	}
}

func TestRelayPassPurgedJobDoorbellParsesRoutingKey(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	// An outbox row whose job no longer exists (purged): the doorbell
	// still goes out, pool/affinity parsed from the routing key.
	id := seedOutbox(t, ctx, pool, "ghost-job", "brain.anywhere", "requeued")
	sender := &fakeSender{}
	relay := jobdb.NewRelay(pool, sender)
	if _, err := relay.Pass(ctx); err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(sender.sent) != 1 || sender.sent[0].OutboxID != id {
		t.Fatalf("sent = %+v, want one doorbell for %d", sender.sent, id)
	}
	if sender.sent[0].Pool != "brain" || sender.sent[0].Affinity != "anywhere" {
		t.Errorf("pool/affinity = %q/%q, want brain/anywhere", sender.sent[0].Pool, sender.sent[0].Affinity)
	}
}

func TestExpireBackoffsExactlyOneRowPerPassedNotBefore(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	// A ready job whose not_before passed one minute ago.
	passed := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	r := row("job-slept")
	r.State = []byte(`{"status":"ready","not_before":"` + passed + `"}`)
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// A ready job whose not_before is still in the future, a claimed job
	// past its not_before, and a ready job with no not_before: none of
	// these may get a row.
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	for id, state := range map[string]string{
		"job-future": `{"status":"ready","not_before":"` + future + `"}`,
		"job-hold":   `{"status":"claimed","not_before":"` + passed + `"}`,
		"job-nowait": `{"status":"ready"}`,
	} {
		r := row(id)
		r.State = []byte(state)
		if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}

	since := time.Now().UTC().Add(-time.Hour)
	until := time.Now().UTC()
	n, err := jobdb.ExpireBackoffs(ctx, pool, since, until)
	if err != nil {
		t.Fatalf("timer: %v", err)
	}
	if n != 1 {
		t.Errorf("rows added = %d, want exactly 1", n)
	}
	var jobID, key, reason string
	if err := pool.QueryRow(ctx,
		`SELECT job_id, routing_key, reason FROM job_outbox`).
		Scan(&jobID, &key, &reason); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if jobID != "job-slept" || key != "brain.box" || reason != "backoff_over" {
		t.Errorf("row = %s/%s/%s, want job-slept/brain.box/backoff_over", jobID, key, reason)
	}

	// The next tick's window (the row is now pending): exactly one row
	// for this job in total — NOT EXISTS holds the overlap.
	n, err = jobdb.ExpireBackoffs(ctx, pool, until, time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatalf("timer second window: %v", err)
	}
	if n != 0 {
		t.Errorf("rows added on overlap = %d, want 0", n)
	}
}

func TestExpireBackoffsSkipsJobWithPendingRow(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	passed := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	r := row("job-double")
	r.State = []byte(`{"status":"ready","not_before":"` + passed + `"}`)
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// Rule 1 already rang for it and the relay has not published that row.
	seedOutbox(t, ctx, pool, "job-double", "brain.box", "requeued")

	n, err := jobdb.ExpireBackoffs(ctx, pool,
		time.Now().UTC().Add(-time.Hour), time.Now().UTC())
	if err != nil {
		t.Fatalf("timer: %v", err)
	}
	if n != 0 {
		t.Errorf("rows added = %d, want 0 (a pending row already rings)", n)
	}
}

func TestHousekeepDeletesOldPublishedRowsAndUnseenWorkers(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	r := row("job-old")
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// Published eight days ago: gone. Published now: stays. Pending,
	// eight days old: stays (an unpublished row is a doorbell owed).
	_, err := pool.Exec(ctx, `
		INSERT INTO job_outbox (job_id, routing_key, reason, published_at)
		VALUES ('job-old', 'brain.box', 'requeued', now() - interval '8 days')`)
	if err != nil {
		t.Fatalf("seed old published: %v", err)
	}
	seedOutbox(t, ctx, pool, "job-old", "brain.box", "requeued")
	_, err = pool.Exec(ctx, `
		UPDATE job_outbox SET created_at = now() - interval '8 days'
		WHERE published_at IS NULL`)
	if err != nil {
		t.Fatalf("age pending row: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO workers (worker_id, node, pool, last_seen)
		VALUES ('box/brain/1', 'box', 'brain', now() - interval '8 days'),
		       ('box/brain/2', 'box', 'brain', now())`)
	if err != nil {
		t.Fatalf("seed workers: %v", err)
	}

	outbox, workers, err := jobdb.Housekeep(ctx, pool)
	if err != nil {
		t.Fatalf("housekeep: %v", err)
	}
	if outbox != 1 {
		t.Errorf("outbox rows deleted = %d, want 1", outbox)
	}
	if workers != 1 {
		t.Errorf("worker rows deleted = %d, want 1", workers)
	}
	var left int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&left); err != nil {
		t.Fatalf("pending left: %v", err)
	}
	if left != 1 {
		t.Errorf("pending rows left = %d, want 1", left)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM workers WHERE worker_id = 'box/brain/2'`).Scan(&left); err != nil {
		t.Fatalf("fresh worker left: %v", err)
	}
	if left != 1 {
		t.Errorf("fresh workers left = %d, want 1", left)
	}
}

func TestJobsTouchedSinceListsRowsAndFilesOnce(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	r := row("job-mirror")
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// Backdate past the mirror lag: a job touched in the last 15s is
	// still inside the lag window and must not be listed yet.
	if _, err := pool.Exec(ctx,
		`UPDATE jobs SET updated_at = now() - interval '1 minute' WHERE id = 'job-mirror'`); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	if err := jobdb.PutFile(ctx, pool, "job-mirror", "continuation.md", []byte("hi")); err != nil {
		t.Fatalf("putfile: %v", err)
	}

	ids, next, err := jobdb.JobsTouchedSince(ctx, pool, time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatalf("touched: %v", err)
	}
	if len(ids) != 1 || ids[0] != "job-mirror" {
		t.Errorf("ids = %v, want [job-mirror] (row and file listed once)", ids)
	}
	if next.IsZero() || time.Since(next) < 14*time.Second {
		t.Errorf("next cursor = %v, want about now-minus-lag", next)
	}

	// A job touched inside the lag window is not listed.
	r2 := row("job-fresh")
	r2.State = []byte(`{"status":"ready"}`)
	if err := jobdb.UpsertJob(ctx, pool, r2); err != nil {
		t.Fatalf("upsert fresh: %v", err)
	}
	ids, _, err = jobdb.JobsTouchedSince(ctx, pool, time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatalf("touched: %v", err)
	}
	for _, id := range ids {
		if id == "job-fresh" {
			t.Error("job-fresh listed inside the mirror lag window")
		}
	}
}

func TestOutboxStatsAndExpiredLeaseCount(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	r := row("job-stats")
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	seedOutbox(t, ctx, pool, "job-stats", "brain.box", "requeued")
	if _, err := pool.Exec(ctx, `
		UPDATE job_outbox SET created_at = now() - interval '1 hour'`); err != nil {
		t.Fatalf("age row: %v", err)
	}
	pending, oldest, err := jobdb.OutboxStats(ctx, pool)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if pending != 1 {
		t.Errorf("pending = %d, want 1", pending)
	}
	if oldest < 3500 || oldest > 3700 {
		t.Errorf("oldest = %.0fs, want about 3600", oldest)
	}

	// A claimed job with an expired lease counts; a job back to ready
	// (however stale its lease columns) does not. status is generated
	// from the state document, so drive it through UpsertJob.
	claimed := row("job-stats")
	claimed.State = []byte(`{"status":"claimed"}`)
	if err := jobdb.UpsertJob(ctx, pool, claimed); err != nil {
		t.Fatalf("upsert claimed: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE jobs SET lease_owner = 'box/brain/1', lease_until = now() - interval '1 minute'
		WHERE id = 'job-stats'`); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	n, err := jobdb.ExpiredLeaseCount(ctx, pool, 180)
	if err != nil {
		t.Fatalf("lease count: %v", err)
	}
	if n != 1 {
		t.Errorf("expired = %d, want 1", n)
	}
	ready := row("job-stats")
	if err := jobdb.UpsertJob(ctx, pool, ready); err != nil {
		t.Fatalf("upsert ready: %v", err)
	}
	n, err = jobdb.ExpiredLeaseCount(ctx, pool, 180)
	if err != nil {
		t.Fatalf("lease count: %v", err)
	}
	if n != 0 {
		t.Errorf("expired after recovery = %d, want 0", n)
	}
}
