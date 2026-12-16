// Package jobdbtest gives a test its own corner of the test database.
//
// Every test gets a schema named t_<8 hex>, created before it runs and
// dropped after, with the pool's search_path pointing at it. That keeps
// tests parallel-safe and independent of what is in the live database,
// and it means a test never needs the live store: the database itself
// (jarvis_test) is throwaway.
//
// Set JARVIS_TEST_PG_DSN (scripts/test-pg does) or every test that uses
// this skips.
package jobdbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// DSNEnv names the environment variable holding the owner DSN of the test
// database. scripts/test-pg sets it; without it the tests skip.
const DSNEnv = "JARVIS_TEST_PG_DSN"

// New returns a pool on a fresh schema, migrated to the latest version.
// The schema is dropped when the test ends.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, _ := NewFor(t)
	return pool
}

// NewFor is New plus the DSN: it returns a pool on a fresh migrated schema
// and a DSN that opens connections on the same schema. Tests that drive a
// store which opens its own connection (agentjob's dual mode, through
// JARVIS_PG_DSN) need the DSN, not just the pool.
func NewFor(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv(DSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set — run the tests with scripts/test-pg", DSNEnv)
	}
	pool, schema := NewSchema(t)
	if err := jobdb.Migrate(context.Background(), pool); err != nil {
		t.Fatalf("jobdbtest: migrate: %v", err)
	}
	return pool, withSearchPath(dsn, schema)
}

// NewSchema returns a pool on a fresh, empty, UNMIGRATED schema and the
// schema's name. Use it when the test is about Migrate itself.
func NewSchema(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv(DSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set — run the tests with scripts/test-pg", DSNEnv)
	}
	ctx := context.Background()

	// admin is on the default search_path: it creates and drops schemas.
	admin, err := jobdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("jobdbtest: connect to the test database: %v", err)
	}
	t.Cleanup(admin.Close)

	schema := "t_" + randHex(4)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("jobdbtest: create schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := admin.Exec(dropCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("jobdbtest: drop schema %s: %v", schema, err)
		}
	})

	// The test pool carries search_path as a startup parameter, so every
	// connection it hands out — including the ones Migrate acquires — is
	// inside the schema.
	pool, err := jobdb.Open(ctx, withSearchPath(dsn, schema))
	if err != nil {
		t.Fatalf("jobdbtest: connect on schema %s: %v", schema, err)
	}
	t.Cleanup(pool.Close)
	return pool, schema
}

// NewDetached creates a fresh migrated schema and returns a pool on it
// plus a cleanup func that drops the schema — no *testing.T involved. The
// store code needs it (agentjob.Open in db mode, card pgq-13): a store
// opens its own pool inside a test binary and must drop its schema when
// the store closes, not when a test ends. The caller decides what an error
// means (a test binary usually fails the test; production code never gets
// here — it connects through infra.PostgresDSN instead).
func NewDetached(ctx context.Context, dsn string) (*pgxpool.Pool, func(), error) {
	admin, err := jobdb.Open(ctx, dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("jobdbtest: connect to the test database: %w", err)
	}
	schema := "t_" + randHex(4)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		return nil, nil, fmt.Errorf("jobdbtest: create schema %s: %w", schema, err)
	}
	pool, err := jobdb.Open(ctx, withSearchPath(dsn, schema))
	if err != nil {
		_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		admin.Close()
		return nil, nil, fmt.Errorf("jobdbtest: connect on schema %s: %w", schema, err)
	}
	if err := jobdb.Migrate(ctx, pool); err != nil {
		pool.Close()
		_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		admin.Close()
		return nil, nil, fmt.Errorf("jobdbtest: migrate schema %s: %w", schema, err)
	}
	cleanup := func() {
		pool.Close()
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, _ = admin.Exec(dropCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		admin.Close()
	}
	return pool, cleanup, nil
}

// dirHolders caches the detached schemas by store dir (Detached), so
// reopening the same dir inside one test binary reuses its schema — the
// persistence-across-reopen tests need the data to still be there — and
// the schema is dropped when the last store of that dir releases it.
var (
	dirMu      sync.Mutex
	dirHolders = map[string]*dirHolder{}
)

type dirHolder struct {
	pool *pgxpool.Pool
	clean func()
	refs int
}

// Detached is NewDetached with the cache: one schema per dir, ref-counted
// across the stores opened on it. The returned cleanup func releases this
// caller's reference; the pool and schema close when the last one does.
// Two stores on one dir share the pool (pgxpool is safe for concurrent
// use), which is what a reopened store is: the same database, a second
// connection.
func Detached(ctx context.Context, dsn, dir string) (*pgxpool.Pool, func(), error) {
	key, err := filepath.EvalSymlinks(dir)
	if err != nil {
		key = dir
	}
	dirMu.Lock()
	defer dirMu.Unlock()
	if h, ok := dirHolders[key]; ok {
		h.refs++
		return h.pool, func() { releaseDir(key) }, nil
	}
	pool, clean, err := NewDetached(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	dirHolders[key] = &dirHolder{pool: pool, clean: clean, refs: 1}
	return pool, func() { releaseDir(key) }, nil
}

// releaseDir drops one reference; the caller holds dirMu.
func releaseDir(key string) {
	dirMu.Lock()
	defer dirMu.Unlock()
	h, ok := dirHolders[key]
	if !ok {
		return
	}
	h.refs--
	if h.refs <= 0 {
		delete(dirHolders, key)
		h.clean()
	}
}

// withSearchPath appends search_path=<schema> to a DSN, in the form the
// DSN already uses (URL query string, or libpq key/value pairs).
func withSearchPath(dsn, schema string) string {
	if strings.Contains(dsn, "://") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		return dsn + sep + "search_path=" + url.QueryEscape(schema)
	}
	return dsn + " search_path=" + schema
}

// randHex returns n random bytes as 2*n lowercase hex chars — enough for
// a schema name that cannot collide between parallel tests.
func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("jobdbtest: rand: %v", err))
	}
	return hex.EncodeToString(b)
}
