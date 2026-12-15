package jobdb_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// jobPair returns the real job.json/state.json pair in testdata (a bench
// job copied off the live store), as the strings the INSERT takes.
func jobPair(t *testing.T) (string, string) {
	t.Helper()
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatalf("read testdata/%s: %v", name, err)
		}
		return string(b)
	}
	return read("job.json"), read("state.json")
}

func insertJob(t *testing.T, pool *pgxpool.Pool, id, spec, state string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO jobs (id, spec, state, pool, grp) VALUES ($1, $2::jsonb, $3::jsonb, 'test', 'test')`,
		id, spec, state); err != nil {
		t.Fatalf("insert job %s: %v", id, err)
	}
}

// withSpecField rewrites one field of the spec document, so the NULL cases
// use the real pair rather than a hand-made fixture.
func withSpecField(t *testing.T, spec, field, value string) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(spec), &doc); err != nil {
		t.Fatalf("parse the test spec: %v", err)
	}
	doc[field] = value
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("re-marshal the test spec: %v", err)
	}
	return string(out)
}

// TestGeneratedColumns checks that the documents alone fill the derived
// columns — the whole point of migration 0001 is that nothing else has to
// keep them in step.
func TestGeneratedColumns(t *testing.T) {
	ctx := context.Background()
	pool := jobdbtest.New(t)
	spec, state := jobPair(t)
	insertJob(t, pool, "bench-1795601039-244899-docs", spec, state)

	var (
		status, title, driver, class, owner string
		priority                            int
		created, claimed, started, finished *time.Time
	)
	err := pool.QueryRow(ctx, `
		SELECT status, title, driver, class, owner, priority,
		       created_at, claimed_at, started_at, finished_at
		  FROM jobs WHERE id = $1`, "bench-1795601039-244899-docs").
		Scan(&status, &title, &driver, &class, &owner, &priority,
			&created, &claimed, &started, &finished)
	if err != nil {
		t.Fatalf("read the generated columns: %v", err)
	}

	if status != "done" {
		t.Errorf("status = %q; want done", status)
	}
	if title != "bench docs (S1)" {
		t.Errorf("title = %q; want the spec title", title)
	}
	if driver != "local" {
		t.Errorf("driver = %q; want local", driver)
	}
	if class != "build" {
		t.Errorf("class = %q; want build", class)
	}
	if owner == "" {
		t.Error("owner is empty; the column coalesces to nathan, never NULL")
	}
	if priority != 50 {
		t.Errorf("priority = %d; want 50", priority)
	}
	if created == nil {
		t.Fatal("created_at is NULL; want the spec's created_at")
	}
	// timestamptz keeps microseconds, so the job's nanosecond created_at
	// lands truncated — compare at the precision the column has.
	want := time.Date(2026, 11, 25, 10, 13, 56, 259164000, time.UTC)
	if !created.Equal(want) {
		t.Errorf("created_at = %s; want %s", created.UTC(), want)
	}
	for _, c := range []struct {
		name string
		at   *time.Time
	}{{"claimed_at", claimed}, {"started_at", started}, {"finished_at", finished}} {
		if c.at == nil {
			t.Errorf("%s is NULL; want the state's timestamp", c.name)
		}
	}
}

// TestGeneratedColumnsBadTimestamps: a time the store cannot mean — the
// Go zero time, or a string that is not a time at all — is NULL, not an
// error and not 0001-01-01. A row must still land.
func TestGeneratedColumnsBadTimestamps(t *testing.T) {
	ctx := context.Background()
	pool := jobdbtest.New(t)
	spec, state := jobPair(t)

	cases := []struct{ created, id string }{
		{"0001-01-01T00:00:00Z", "zero-time"},
		{"garbage", "garbage"},
		{"", "empty"},
	}
	for i, c := range cases {
		insertJob(t, pool, c.id, withSpecField(t, spec, "created_at", c.created), state)
		var at *time.Time
		if err := pool.QueryRow(ctx, `SELECT created_at FROM jobs WHERE id = $1`, c.id).Scan(&at); err != nil {
			t.Fatalf("case %d (%s): %v", i, c.id, err)
		}
		if at != nil {
			t.Errorf("created_at for %q = %s; want NULL", c.created, at)
		}
	}
}

// TestJobEventsAppendOnly: the ledger is write-once. UPDATE and DELETE are
// refused by the trigger, and the rows survive.
func TestJobEventsAppendOnly(t *testing.T) {
	ctx := context.Background()
	pool := jobdbtest.New(t)

	if _, err := pool.Exec(ctx,
		`INSERT INTO job_events (job_id, event, actor) VALUES ('j1', 'created', 'test')`); err != nil {
		t.Fatalf("insert the event: %v", err)
	}

	_, err := pool.Exec(ctx, `UPDATE job_events SET actor = 'someone-else' WHERE job_id = 'j1'`)
	if err == nil {
		t.Fatal("UPDATE on job_events succeeded; want the append-only trigger to refuse it")
	}
	if !strings.Contains(err.Error(), "append-only") {
		t.Errorf("UPDATE error does not say why: %v", err)
	}

	_, err = pool.Exec(ctx, `DELETE FROM job_events WHERE job_id = 'j1'`)
	if err == nil {
		t.Fatal("DELETE on job_events succeeded; want the append-only trigger to refuse it")
	}
	if !strings.Contains(err.Error(), "append-only") {
		t.Errorf("DELETE error does not say why: %v", err)
	}

	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_events WHERE job_id = 'j1'`).Scan(&rows); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if rows != 1 {
		t.Errorf("job_events has %d rows for j1; want 1", rows)
	}
}

// TestTableRights pins the two halves of the rights model: the reader
// group cannot write, the app role cannot rewrite the ledger.
func TestTableRights(t *testing.T) {
	ctx := context.Background()
	pool := jobdbtest.New(t)

	cases := []struct {
		role, table, priv string
		want              bool
	}{
		{"jarvis_read", "jobs", "INSERT", false},
		{"jarvis_app", "job_events", "UPDATE", false},
		{"jarvis_app", "jobs", "SELECT", true},
		{"jarvis_app", "jobs", "UPDATE", true},
		{"jarvis_worker", "job_events", "INSERT", true},
		{"jarvis_owner", "jobs", "SELECT", true},
		// pgq-20: services read the schema version (jobdb.Require) but
		// never write it — migration 0002.
		{"jarvis_app", "schema_migrations", "SELECT", true},
		{"jarvis_worker", "schema_migrations", "SELECT", true},
		{"jarvis_read", "schema_migrations", "SELECT", true},
		{"jarvis_app", "schema_migrations", "INSERT", false},
		{"jarvis_worker", "schema_migrations", "UPDATE", false},
	}
	for _, c := range cases {
		var got bool
		err := pool.QueryRow(ctx,
			`SELECT has_table_privilege($1, $2, $3)`, c.role, c.table, c.priv).Scan(&got)
		if err != nil {
			t.Fatalf("has_table_privilege(%s, %s, %s): %v", c.role, c.table, c.priv, err)
		}
		if got != c.want {
			t.Errorf("%s on %s.%s = %v; want %v", c.role, c.table, c.priv, got, c.want)
		}
	}
}
