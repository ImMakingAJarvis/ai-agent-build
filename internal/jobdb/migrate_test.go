package jobdb_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// TestMigrateFreshSchema walks the whole contract: an empty schema is at
// version 0, Require says so with the remedy in the message, Migrate
// brings it to the latest version, and a second Migrate changes nothing.
func TestMigrateFreshSchema(t *testing.T) {
	ctx := context.Background()
	pool, _ := jobdbtest.NewSchema(t)

	if v, err := jobdb.Version(ctx, pool); err != nil || v != 0 {
		t.Fatalf("Version on an unmigrated schema = (%d, %v); want (0, nil)", v, err)
	}

	err := jobdb.Require(ctx, pool, 1)
	if err == nil {
		t.Fatal("Require(1) on an unmigrated schema: want an error")
	}
	if !strings.Contains(err.Error(), "run jarvis-jobs db migrate") {
		t.Errorf("Require error does not name the remedy: %v", err)
	}

	if err := jobdb.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if v, _ := jobdb.Version(ctx, pool); v != 2 {
		t.Fatalf("Version after Migrate = %d; want 2", v)
	}
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		t.Fatalf("Require(1) after Migrate: %v", err)
	}

	// The second run is a no-op: no re-application, no error, same version.
	if err := jobdb.Migrate(ctx, pool); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if v, _ := jobdb.Version(ctx, pool); v != 2 {
		t.Fatalf("Version after a second Migrate = %d; want 2", v)
	}
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables
		  WHERE table_schema = current_schema() AND table_name = 'jobs'`).Scan(&n); err != nil {
		t.Fatalf("look for the jobs table: %v", err)
	}
	if n != 1 {
		t.Errorf("jobs table in the test schema: found %d; want 1 (migrations must land in search_path, not public)", n)
	}
}

// TestMigrateSerialises runs two Migrates at once on one schema. The
// advisory lock makes one of them wait; neither may fail and the version
// ends at 1 with a single row recorded.
func TestMigrateSerialises(t *testing.T) {
	ctx := context.Background()
	pool, _ := jobdbtest.NewSchema(t)

	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- jobdb.Migrate(ctx, pool) }()
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Migrate: %v", err)
		}
	}
	if v, _ := jobdb.Version(ctx, pool); v != 2 {
		t.Errorf("Version after concurrent Migrate = %d; want 2", v)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version = 1`).Scan(&rows); err != nil {
		t.Fatalf("count schema_migrations rows: %v", err)
	}
	if rows != 1 {
		t.Errorf("schema_migrations has %d rows for version 1; want 1", rows)
	}
}
