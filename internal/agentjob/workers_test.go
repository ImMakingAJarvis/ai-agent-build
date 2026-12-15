// workers_test.go — the workers-table upsert (card agentjob-workers-upsert).
//
// Runs against a fresh schema per test (jobdbtest) and skips without
// JARVIS_TEST_PG_DSN: run them with scripts/test-pg or set the variable
// by hand.
//
// UpsertWorker swallows database errors, so the tests assert on the
// rows themselves, read straight back out of the table.
package agentjob

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// workerRow is one workers row as the test reads it back.
type workerRow struct {
	node     string
	pool     string
	state    string
	pid      string
	lastSeen time.Time
}

// readWorker returns the single row for id and fails the test when the
// count is not exactly one.
func readWorker(t *testing.T, ctx context.Context, db *pgxpool.Pool, id string) workerRow {
	t.Helper()
	var n int
	err := db.QueryRow(ctx, "SELECT count(*) FROM workers WHERE worker_id = $1", id).Scan(&n)
	if err != nil {
		t.Fatalf("count workers %s: %v", id, err)
	}
	if n != 1 {
		t.Fatalf("workers %s: got %d rows, want exactly 1", id, n)
	}
	var total int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM workers").Scan(&total); err != nil {
		t.Fatalf("count workers: %v", err)
	}
	if total != 1 {
		t.Fatalf("workers table: got %d rows total, want exactly 1 (repeat upserts must not add rows)", total)
	}
	var w workerRow
	err = db.QueryRow(ctx,
		"SELECT node, pool, COALESCE(info->>'state',''), COALESCE(info->>'pid',''), last_seen FROM workers WHERE worker_id = $1",
		id).Scan(&w.node, &w.pool, &w.state, &w.pid, &w.lastSeen)
	if err != nil {
		t.Fatalf("read worker %s: %v", id, err)
	}
	return w
}

func TestUpsertWorker(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	// 1. First upsert inserts the row: node, lane (the pool column),
	//    pid and the extras all land.
	if err := UpsertWorker(ctx, pool, "box1/local/1", "box1", "local", "4242",
		map[string]any{"state": "running", "version": "0.1"}); err != nil {
		t.Fatalf("first UpsertWorker: %v", err)
	}
	w := readWorker(t, ctx, pool, "box1/local/1")
	if w.node != "box1" || w.pool != "local" || w.state != "running" || w.pid != "4242" {
		t.Fatalf("first upsert row = %+v, want node=box1 pool=local state=running pid=4242", w)
	}
	first := w.lastSeen

	// 2. A repeat for the same id updates the single row and advances
	//    last_seen; the info merge keeps keys the new call does not
	//    send (state) and replaces the ones it does (version, pid).
	time.Sleep(20 * time.Millisecond)
	if err := UpsertWorker(ctx, pool, "box1/local/1", "box1", "local", "4343",
		map[string]any{"version": "0.2"}); err != nil {
		t.Fatalf("repeat UpsertWorker: %v", err)
	}
	w = readWorker(t, ctx, pool, "box1/local/1")
	if !w.lastSeen.After(first) {
		t.Fatalf("last_seen did not advance: %v -> %v", first, w.lastSeen)
	}
	if w.pid != "4343" {
		t.Fatalf("pid = %q after repeat, want 4343", w.pid)
	}
	if w.state != "running" {
		t.Fatalf("state = %q after repeat, want it kept from the first upsert (info merge)", w.state)
	}

	// 3. A different lane value overwrites the previous one — same row,
	//    pool column now the new lane.
	if err := UpsertWorker(ctx, pool, "box1/local/1", "box1", "cloud", "", nil); err != nil {
		t.Fatalf("lane-change UpsertWorker: %v", err)
	}
	w = readWorker(t, ctx, pool, "box1/local/1")
	if w.pool != "cloud" {
		t.Fatalf("pool = %q after lane change, want cloud (the new lane overwrites)", w.pool)
	}
	if w.pid != "4343" {
		t.Fatalf("pid = %q after lane change with empty pid, want it kept (4343)", w.pid)
	}
}

func TestListWorkers(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	if err := UpsertWorker(ctx, pool, "box1/local/1", "box1", "local", "1", map[string]any{"state": "running"}); err != nil {
		t.Fatalf("upsert box1: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := UpsertWorker(ctx, pool, "box2/local/2", "box2", "local", "2", nil); err != nil {
		t.Fatalf("upsert box2: %v", err)
	}

	ws, err := ListWorkers(ctx, pool)
	if err != nil {
		t.Fatalf("ListWorkers: %v", err)
	}
	if len(ws) != 2 {
		t.Fatalf("ListWorkers returned %d workers, want 2", len(ws))
	}
	// Ordered by last_seen descending: box2 checked in last.
	if ws[0].ID != "box2/local/2" || ws[1].ID != "box1/local/1" {
		t.Fatalf("ListWorkers order = %s, %s; want box2 first (last_seen DESC)", ws[0].ID, ws[1].ID)
	}
	if ws[1].State != "running" || ws[1].Node != "box1" || ws[1].Lane != "local" {
		t.Fatalf("ListWorkers row = %+v, want id=box1/local/1 node=box1 lane=local state=running", ws[1])
	}
	if ws[0].State != "" {
		t.Fatalf("ListWorkers state = %q, want \"\" for a worker that never reported one", ws[0].State)
	}
}

// TestUpsertWorkerSwallows covers the contract the heartbeat callers
// rely on: a worker id that cannot be written (empty here) does not
// fail the caller, and neither does a pool that is not there.
func TestUpsertWorkerSwallows(t *testing.T) {
	ctx := context.Background()
	if err := UpsertWorker(ctx, nil, "", "", "", "", nil); err != nil {
		t.Fatalf("UpsertWorker with no pool and empty id returned %v, want nil (swallowed)", err)
	}
	pool := jobdbtest.New(t)
	if err := UpsertWorker(ctx, pool, "", "box1", "local", "1", nil); err != nil {
		t.Fatalf("UpsertWorker with empty id returned %v, want nil (swallowed)", err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM workers").Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("workers table has %d rows after empty-id upserts, want 0", n)
	}
}
