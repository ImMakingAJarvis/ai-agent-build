package jobdb_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// The relay (card jobdb-relay): the dispatch pass, its SKIP LOCKED sharing,
// the failure path that leaves rows pending, and the housekeeping that
// keeps the tables bounded. Every test runs against a fresh schema
// (jobdbtest) and skips without JARVIS_TEST_PG_DSN.

type publishedRow struct {
	key string
	id  int64
	job string
}

// recorder collects what publish() was called with, behind a mutex so a
// test can run two relays against it at once.
type recorder struct {
	mu    sync.Mutex
	rows  []publishedRow
	gate  chan struct{} // when non-nil, publish waits for it before answering
	delay time.Duration
}

func (r *recorder) fn() jobdb.Publisher {
	return func(key string, id int64, jobID string) error {
		if r.delay > 0 {
			time.Sleep(r.delay)
		}
		if r.gate != nil {
			<-r.gate
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.rows = append(r.rows, publishedRow{key, id, jobID})
		return nil
	}
}

func (r *recorder) snapshot() []publishedRow {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]publishedRow, len(r.rows))
	copy(out, r.rows)
	return out
}

// seedOutbox writes n pending rows, one per job, and returns the job ids.
func seedOutbox(t *testing.T, pool *pgxpool.Pool, n int) []string {
	t.Helper()
	ctx := context.Background()
	jobs := make([]string, 0, n)
	for i := 0; i < n; i++ {
		job := fmt.Sprintf("job-%02d", i)
		if err := jobdb.AddOutbox(ctx, pool, job, "brain.box", "seed"); err != nil {
			t.Fatalf("seed outbox %d: %v", i, err)
		}
		jobs = append(jobs, job)
	}
	return jobs
}

// pendingCount is how many outbox rows are still unpublished.
func pendingCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&n); err != nil {
		t.Fatalf("count pending: %v", err)
	}
	return n
}

func outboxCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM job_outbox`).Scan(&n); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	return n
}

// TestRelayPassPublishesAndMarksSent is the happy path: the rows go out
// through publish() and come back marked published, in id order.
func TestRelayPassPublishesAndMarksSent(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	seedOutbox(t, pool, 3)

	rec := &recorder{}
	n, err := jobdb.RelayPass(ctx, pool, jobdb.RelayOptions{}, rec.fn())
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if n != 3 {
		t.Errorf("published %d rows, want 3", n)
	}
	got := rec.snapshot()
	if len(got) != 3 {
		t.Fatalf("publish called %d times, want 3", len(got))
	}
	for i, p := range got {
		if p.key != "brain.box" {
			t.Errorf("row %d routing key = %q, want brain.box", i, p.key)
		}
		if p.job != fmt.Sprintf("job-%02d", i) {
			t.Errorf("row %d job = %q, want job-%02d", i, p.job, i)
		}
		if p.id <= 0 {
			t.Errorf("row %d id = %d, want a sequence value", i, p.id)
		}
	}
	// Ordered by id, oldest first — the queue's fairness order.
	for i := 1; i < len(got); i++ {
		if got[i].id <= got[i-1].id {
			t.Errorf("rows out of order: %d after %d", got[i].id, got[i-1].id)
		}
	}
	if left := pendingCount(t, pool); left != 0 {
		t.Errorf("%d rows still pending after a clean pass", left)
	}
	var published int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_outbox WHERE published_at IS NOT NULL`).Scan(&published); err != nil {
		t.Fatalf("count published: %v", err)
	}
	if published != 3 {
		t.Errorf("%d rows marked published, want 3", published)
	}

	// A second pass has nothing to do and publishes nothing twice.
	n, err = jobdb.RelayPass(ctx, pool, jobdb.RelayOptions{}, rec.fn())
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if n != 0 || len(rec.snapshot()) != 3 {
		t.Errorf("second pass published %d rows (total publishes %d), want 0 and 3", n, len(rec.snapshot()))
	}
}

// TestRelayPassFailureLeavesRowsPending is the contract the queue depends
// on: one bad publish rolls the whole pass back, so no row is lost and
// none is half-done. The rows stay pending for the next pass.
func TestRelayPassFailureLeavesRowsPending(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	seedOutbox(t, pool, 3)

	boom := errors.New("broker unreachable")
	calls := 0
	failOnThird := func(key string, id int64, jobID string) error {
		calls++
		if calls == 3 {
			return boom
		}
		return nil
	}

	if _, err := jobdb.RelayPass(ctx, pool, jobdb.RelayOptions{}, failOnThird); !errors.Is(err, boom) {
		t.Fatalf("pass error = %v, want it to wrap %v", err, boom)
	}
	// Rows 1 and 2 were published before the failure. If the pass had
	// committed them they would be gone here; the rollback puts them back.
	if left := pendingCount(t, pool); left != 3 {
		t.Errorf("%d rows pending after a failed pass, want 3 (the pass must roll back)", left)
	}
	var marked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_outbox WHERE published_at IS NOT NULL`).Scan(&marked); err != nil {
		t.Fatalf("count published: %v", err)
	}
	if marked != 0 {
		t.Errorf("%d rows marked published by a pass that failed", marked)
	}

	// The next pass retries all three, from the top.
	rec := &recorder{}
	n, err := jobdb.RelayPass(ctx, pool, jobdb.RelayOptions{}, rec.fn())
	if err != nil {
		t.Fatalf("retry pass: %v", err)
	}
	if n != 3 {
		t.Errorf("retry published %d rows, want 3", n)
	}
	if got := rec.snapshot(); len(got) != 3 {
		t.Errorf("retry published %d rows, want 3", len(got))
	}
	if left := pendingCount(t, pool); left != 0 {
		t.Errorf("%d rows still pending after the retry", left)
	}
}

// TestRelaySkipLockedTwoRelaysShareWork is the concurrency contract: two
// relays at once divide the pending rows between them and neither
// publishes a row the other already took. Batch is 3 so a single pass
// cannot drain the whole seed and the sharing is visible.
func TestRelaySkipLockedTwoRelaysShareWork(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	seedOutbox(t, pool, 6)

	rec := &recorder{delay: 60 * time.Millisecond}
	opts := jobdb.RelayOptions{Batch: 3}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = jobdb.RelayPass(ctx, pool, opts, rec.fn())
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("relay %d: %v", i, err)
		}
	}
	got := rec.snapshot()
	if len(got) != 6 {
		t.Fatalf("two relays published %d rows, want 6", len(got))
	}
	seen := map[int64]int{}
	for _, p := range got {
		seen[p.id]++
	}
	if len(seen) != len(got) {
		t.Errorf("SKIP LOCKED let a row be published twice: %v", seen)
	}
	if left := pendingCount(t, pool); left != 0 {
		t.Errorf("%d rows still pending after both relays", left)
	}
}

// TestRelaySkipLockedLeavesLockedRowsForTheNextPass is the same contract
// seen from one side: a row another session holds is skipped, not waited
// for, and not published.
func TestRelaySkipLockedLeavesLockedRowsForTheNextPass(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	jobs := seedOutbox(t, pool, 3)

	// A second session takes the oldest row and holds it open.
	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire holder: %v", err)
	}
	defer holder.Release()
	tx, err := holder.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var lockedID int64
	if err := tx.QueryRow(ctx, `
		SELECT id FROM job_outbox WHERE published_at IS NULL ORDER BY id LIMIT 1
		FOR UPDATE`).Scan(&lockedID); err != nil {
		t.Fatalf("holder lock: %v", err)
	}

	rec := &recorder{}
	n, err := jobdb.RelayPass(ctx, pool, jobdb.RelayOptions{}, rec.fn())
	if err != nil {
		t.Fatalf("pass while a row is locked: %v", err)
	}
	if n != 2 {
		t.Errorf("pass published %d rows, want 2 (the locked one must be skipped)", n)
	}
	for _, p := range rec.snapshot() {
		if p.id == lockedID {
			t.Errorf("published the row another session holds (%d)", lockedID)
		}
	}
	if pendingCount(t, pool) != 1 {
		t.Errorf("pending = %d, want the locked row only", pendingCount(t, pool))
	}

	// Let go, and the skipped row is picked up next pass.
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("holder commit: %v", err)
	}
	n, err = jobdb.RelayPass(ctx, pool, jobdb.RelayOptions{}, rec.fn())
	if err != nil {
		t.Fatalf("pass after release: %v", err)
	}
	if n != 1 {
		t.Errorf("pass after release published %d rows, want 1", n)
	}
	if pendingCount(t, pool) != 0 {
		t.Errorf("%d rows still pending", pendingCount(t, pool))
	}
	_ = jobs
}

// TestRelayReapRemovesOnlySentRowsPastRetention is the reaper's one rule:
// an old *published* row goes, everything else stays — including a row
// that is old and still pending, because pending is work not yet done.
func TestRelayReapRemovesOnlySentRowsPastRetention(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	// One row per state, aged by hand.
	mark := func(jobID string, publishedAgo time.Duration, pending bool) {
		t.Helper()
		if err := jobdb.AddOutbox(ctx, pool, jobID, "brain.box", "seed"); err != nil {
			t.Fatalf("add %s: %v", jobID, err)
		}
		var sql string
		if pending {
			sql = `UPDATE job_outbox SET created_at = now() - $1::interval WHERE job_id = $2`
		} else {
			sql = `UPDATE job_outbox SET created_at = now() - $1::interval,
			                                published_at = now() - $1::interval WHERE job_id = $2`
		}
		if _, err := pool.Exec(ctx, sql, publishedAgo.String(), jobID); err != nil {
			t.Fatalf("age %s: %v", jobID, err)
		}
	}
	mark("old-sent", 100*time.Hour, false)   // past the 72h retention
	mark("new-sent", 1*time.Hour, false)     // inside it
	mark("old-pending", 200*time.Hour, true) // old, but never published

	const retention = 72 * time.Hour
	msg, err := jobdb.ReapOutbox(ctx, pool, retention)
	if err != nil {
		t.Fatalf("reap: %v", err)
	}
	if msg == "" {
		t.Errorf("reap reported nothing, want a line about the row it deleted")
	}

	var oldSent, newSent, oldPending int
	for _, q := range []struct {
		job string
		out *int
	}{
		{"old-sent", &oldSent},
		{"new-sent", &newSent},
		{"old-pending", &oldPending},
	} {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_outbox WHERE job_id = $1`, q.job).Scan(q.out); err != nil {
			t.Fatalf("count %s: %v", q.job, err)
		}
	}
	if oldSent != 0 {
		t.Errorf("old sent row survived the reaper (%d)", oldSent)
	}
	if newSent != 1 {
		t.Errorf("recent sent row was reaped (%d), want 1", newSent)
	}
	if oldPending != 1 {
		t.Errorf("pending row was reaped (%d), want it kept", oldPending)
	}

	// Nothing left to reap: the second pass says nothing and deletes none.
	msg, err = jobdb.ReapOutbox(ctx, pool, retention)
	if err != nil {
		t.Fatalf("second reap: %v", err)
	}
	if msg != "" {
		t.Errorf("second reap reported %q, want silence", msg)
	}
}

// TestRelayBackoffOverFiresDueJobs covers the backoff pass: a ready job
// whose not_before has come due gets a doorbell, one still waiting does
// not, and a job that already has a pending row is not rung twice.
func TestRelayBackoffOverFiresDueJobs(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	put := func(id, state string) {
		t.Helper()
		if err := jobdb.UpsertJob(ctx, pool, jobdb.JobRow{
			ID: id, Spec: []byte(`{"id":"` + id + `"}`), State: []byte(state),
			Pool: "brain", Grp: "g", Affinity: "box",
		}); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}
	put("due", `{"status":"ready","not_before":"`+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)+`"}`)
	put("waiting", `{"status":"ready","not_before":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	put("no-schedule", `{"status":"ready"}`)
	put("not-ready", `{"status":"parked","not_before":"`+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)+`"}`)
	// A due job that already has a pending row: no second doorbell.
	put("already-queued", `{"status":"ready","not_before":"`+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)+`"}`)
	if err := jobdb.AddOutbox(ctx, pool, "already-queued", "brain.box", "ready"); err != nil {
		t.Fatalf("add outbox: %v", err)
	}

	msg, err := jobdb.BackoffOver(ctx, pool)
	if err != nil {
		t.Fatalf("backoff_over: %v", err)
	}
	if msg == "" {
		t.Fatalf("backoff_over reported nothing, want a line")
	}

	fired := map[string]string{}
	rows, err := pool.Query(ctx, `SELECT job_id, reason FROM job_outbox`)
	if err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	for rows.Next() {
		var job, reason string
		if err := rows.Scan(&job, &reason); err != nil {
			rows.Close()
			t.Fatalf("scan: %v", err)
		}
		fired[job+":"+reason] = reason
	}
	rows.Close()

	if _, ok := fired["due:backoff_over"]; !ok {
		t.Errorf("the due job got no backoff_over doorbell (got %v)", keys(fired))
	}
	for _, job := range []string{"waiting", "no-schedule", "not-ready"} {
		for k := range fired {
			if len(k) > len(job) && k[:len(job)] == job {
				t.Errorf("%s should not have been fired (%s)", job, k)
			}
		}
	}
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_outbox WHERE job_id = 'already-queued'`).Scan(&queued); err != nil {
		t.Fatalf("count: %v", err)
	}
	if queued != 1 {
		t.Errorf("already-queued has %d outbox rows, want 1 (no duplicate doorbell)", queued)
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestRelayMirrorPassWritesMovedJobs covers the mirror pass: it writes the
// jobs that moved since the cursor, moves the cursor, and on the next pass
// writes nothing until a job moves again.
func TestRelayMirrorPassWritesMovedJobs(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	var (
		mu    sync.Mutex
		wrote []string
	)
	write := func(_ context.Context, jobID string, spec, state []byte) error {
		mu.Lock()
		defer mu.Unlock()
		wrote = append(wrote, jobID)
		if len(spec) == 0 || len(state) == 0 {
			return errors.New("empty documents")
		}
		return nil
	}
	opts := jobdb.RelayOptions{Mirror: write}

	if msg, err := jobdb.MirrorPass(ctx, pool, opts); err != nil || msg != "" {
		t.Fatalf("first pass on an empty store: msg %q err %v", msg, err)
	}

	for _, id := range []string{"m-1", "m-2"} {
		if err := jobdb.UpsertJob(ctx, pool, jobdb.JobRow{
			ID: id, Spec: []byte(`{"id":"` + id + `","title":"t"}`), State: []byte(`{"status":"ready"}`),
			Pool: "brain", Grp: "g", Affinity: "box",
		}); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}

	msg, err := jobdb.MirrorPass(ctx, pool, opts)
	if err != nil {
		t.Fatalf("mirror pass: %v", err)
	}
	if msg == "" {
		t.Errorf("mirror pass reported nothing after two jobs moved")
	}
	mu.Lock()
	got := append([]string(nil), wrote...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("mirrored %v, want both jobs", got)
	}

	// Nothing moved: the next pass is silent and writes nothing.
	mu.Lock()
	wrote = nil
	mu.Unlock()
	if msg, err := jobdb.MirrorPass(ctx, pool, opts); err != nil || msg != "" {
		t.Errorf("idle pass: msg %q err %v, want both empty", msg, err)
	}
	if len(wrote) != 0 {
		t.Errorf("idle pass rewrote %v", wrote)
	}

	// One job moves again: only it is mirrored.
	if err := jobdb.UpsertJob(ctx, pool, jobdb.JobRow{
		ID: "m-2", Spec: []byte(`{"id":"m-2","title":"t2"}`), State: []byte(`{"status":"done"}`),
		Pool: "brain", Grp: "g", Affinity: "box",
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := jobdb.MirrorPass(ctx, pool, opts); err != nil {
		t.Fatalf("mirror pass after update: %v", err)
	}
	mu.Lock()
	got = append([]string(nil), wrote...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "m-2" {
		t.Errorf("mirrored %v after one update, want [m-2]", got)
	}
}

// TestRelayMirrorPassDefaultWriterWritesDocuments checks the default
// mirror: job.json and state.json on disk, in the job's directory, and a
// second pass leaves them alone.
func TestRelayMirrorPassDefaultWriterWritesDocuments(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	dir := t.TempDir()

	if err := jobdb.UpsertJob(ctx, pool, jobdb.JobRow{
		ID: "disk-job", Spec: []byte(`{"id":"disk-job","title":"t"}`), State: []byte(`{"status":"ready"}`),
		Pool: "brain", Grp: "g", Affinity: "box",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	opts := jobdb.RelayOptions{MirrorDir: dir}
	if _, err := jobdb.MirrorPass(ctx, pool, opts); err != nil {
		t.Fatalf("mirror pass: %v", err)
	}
	// The columns are jsonb, so what comes back is the database's
	// rendering of the documents, not the bytes that went in: compare
	// parsed JSON, not text.
	for name, want := range map[string]map[string]any{
		"job.json":   {"id": "disk-job", "title": "t"},
		"state.json": {"status": "ready"},
	} {
		body, err := os.ReadFile(filepath.Join(dir, "disk-job", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		var gotDoc map[string]any
		if err := json.Unmarshal(body, &gotDoc); err != nil {
			t.Fatalf("%s is not json (%q): %v", name, body, err)
		}
		if !reflect.DeepEqual(gotDoc, want) {
			t.Errorf("%s = %s, want %v", name, body, want)
		}
	}

	// A second pass has no cursor to catch up on: the documents are left
	// exactly as they are.
	before, err := os.ReadFile(filepath.Join(dir, "disk-job", "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	if _, err := jobdb.MirrorPass(ctx, pool, opts); err != nil {
		t.Fatalf("second mirror pass: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "disk-job", "state.json"))
	if err != nil {
		t.Fatalf("reread state.json: %v", err)
	}
	if !bytes.Equal(got, before) {
		t.Errorf("state.json changed under an idle pass: %q", got)
	}
}

// TestRelayPruneEventsRemovesOnlyOldEvents is the hourly prune: rows past
// retention go, recent ones stay, and the ledger is still append-only
// afterwards — the trigger comes back with the delete.
func TestRelayPruneEventsRemovesOnlyOldEvents(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	add := func(jobID string, age time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO job_events (job_id, event, actor, at)
			VALUES ($1, 'finished', 'test', now() - $2::interval)`, jobID, age.String()); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}
	add("old", 40*24*time.Hour)
	add("fresh", 1*time.Hour)

	const retention = 30 * 24 * time.Hour
	msg, err := jobdb.PruneEvents(ctx, pool, retention)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if msg == "" {
		t.Errorf("prune reported nothing, want a line")
	}

	var old, fresh int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_events WHERE job_id = 'old'`).Scan(&old); err != nil {
		t.Fatalf("count old: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_events WHERE job_id = 'fresh'`).Scan(&fresh); err != nil {
		t.Fatalf("count fresh: %v", err)
	}
	if old != 0 {
		t.Errorf("%d old events survived the prune", old)
	}
	if fresh != 1 {
		t.Errorf("%d fresh events, want 1", fresh)
	}

	// The trigger is back: appending still works and deleting still does
	// not. A prune that left the table writable would be a bug.
	if err := jobdb.AppendEvent(ctx, pool, jobdb.EventRow{JobID: "fresh", Event: "started", Actor: "test"}); err != nil {
		t.Errorf("append after prune: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM job_events WHERE job_id = 'fresh'`); err == nil {
		t.Errorf("delete succeeded after the prune: the append-only trigger was not restored")
	}
}

// TestRelayLoopPublishesOnNotify runs the whole loop: a row inserted while
// it is running is published through the LISTEN path (the NOTIFY fires in
// the same transaction as the insert), and the loop stops when its context
// is cancelled.
func TestRelayLoopPublishesOnNotify(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rec := &recorder{}
	logs := &lineCollector{}
	opts := jobdb.RelayOptions{
		Tick:        250 * time.Millisecond,
		MirrorEvery: time.Hour, // the loop must not touch the file store
		PruneEvery:  time.Hour,
		Mirror:      func(context.Context, string, []byte, []byte) error { return nil },
	}

	done := make(chan error, 1)
	go func() { done <- jobdb.RelayLoop(ctx, pool, opts, rec.fn(), logs) }()

	// Give the loop a moment to be listening, then add a row.
	time.Sleep(500 * time.Millisecond)
	if err := jobdb.AddOutbox(ctx, pool, "loop-job", "brain.box", "ready"); err != nil {
		t.Fatalf("add outbox: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(rec.snapshot()) >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := rec.snapshot()
	if len(got) != 1 || got[0].job != "loop-job" {
		t.Fatalf("loop published %v, want loop-job", got)
	}
	if pending := pendingCount(t, pool); pending != 0 {
		t.Errorf("%d rows still pending after the loop published them", pending)
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("RelayLoop returned %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("RelayLoop did not stop after its context was cancelled")
	}
	if len(logs.snapshot()) == 0 {
		t.Errorf("the loop logged nothing at all")
	}
}

// lineCollector is a Logger that keeps its lines.
type lineCollector struct {
	mu    sync.Mutex
	lines []string
}

func (c *lineCollector) Printf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, fmt.Sprintf(format, args...))
}

func (c *lineCollector) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.lines))
	copy(out, c.lines)
	return out
}
