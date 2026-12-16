package jobdb

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// migrateLockKey is the advisory-lock key every Migrate takes. One number
// for the whole store (not per schema): two nodes migrating the same
// database at once must not interleave, and the lock is database-scoped
// anyway. 7710001 is this package's — no other Jarvis code uses it.
const migrateLockKey int64 = 7710001

const ensureMigrationsTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version int PRIMARY KEY,
	name    text NOT NULL,
	applied_at timestamptz NOT NULL DEFAULT now()
)`

var migrationFileRe = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// migration is one embedded file: version from its NNNN_ prefix, name the
// rest, body the SQL.
type migration struct {
	version int
	name    string
	body    string
}

// Migrations returns the embedded migrations/*.sql in version order.
// A file whose name does not match NNNN_<slug>.sql, or two files sharing
// a version, is an error: a migration that cannot be ordered is a
// migration that must not run.
func Migrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("jobdb: read migrations: %w", err)
	}
	var out []migration
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationFileRe.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("jobdb: migration file %q is not NNNN_<slug>.sql", e.Name())
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, fmt.Errorf("jobdb: migration %q: %w", e.Name(), err)
		}
		if prev, dup := seen[v]; dup {
			return nil, fmt.Errorf("jobdb: migration version %d is used by both %q and %q", v, prev, e.Name())
		}
		seen[v] = e.Name()
		body, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("jobdb: read migration %q: %w", e.Name(), err)
		}
		out = append(out, migration{version: v, name: m[2], body: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// Migrate applies every embedded migration whose version is missing, in
// order. Each one runs in its own transaction together with its
// schema_migrations row, so a failure leaves the schema at the last good
// version and the next run picks up where it stopped. The whole run holds
// pg_advisory_lock(7710001), so two nodes (or two test schemas migrating
// the same database) serialise instead of racing.
//
// Migrate is idempotent: on a schema that is already current it does
// nothing and returns nil.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("jobdb: acquire connection: %w", err)
	}
	defer conn.Release()

	// The lock comes BEFORE the create table, not after (the plan lists it
	// the other way round): CREATE TABLE IF NOT EXISTS is not race-free —
	// two sessions creating the same missing table can collide in the type
	// namespace (23505) instead of one of them seeing it exist. Under the
	// lock there is only ever one creator, and the IF NOT EXISTS is then
	// just the idempotence it looks like.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return fmt.Errorf("jobdb: advisory lock %d: %w", migrateLockKey, err)
	}
	// The lock is session-scoped: it dies with the connection, and this
	// connection goes back to the pool. Unlock on every path — a leaked
	// lock would block every later migrate for the life of that session.
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrateLockKey); err != nil {
			// Nothing useful to return: the caller's error (if any) is
			// the one that matters, and the lock goes with the session.
			_ = err
		}
	}()

	if _, err := conn.Exec(ctx, ensureMigrationsTable); err != nil {
		return fmt.Errorf("jobdb: create schema_migrations: %w", err)
	}

	applied, err := appliedVersions(ctx, conn)
	if err != nil {
		return err
	}
	migrations, err := Migrations()
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		if err := applyMigration(ctx, conn, m); err != nil {
			return err
		}
		applied[m.version] = true
	}
	return nil
}

// applyMigration runs one migration file and records it, in one
// transaction.
func applyMigration(ctx context.Context, conn *pgxpool.Conn, m migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("jobdb: begin migration %04d_%s: %w", m.version, m.name, err)
	}
	defer tx.Rollback(ctx) // no-op once committed
	if _, err := tx.Exec(ctx, m.body); err != nil {
		return fmt.Errorf("jobdb: migration %04d_%s: %w", m.version, m.name, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, name) VALUES ($1, $2) ON CONFLICT (version) DO NOTHING`,
		m.version, m.name); err != nil {
		return fmt.Errorf("jobdb: record migration %04d_%s: %w", m.version, m.name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("jobdb: commit migration %04d_%s: %w", m.version, m.name, err)
	}
	return nil
}

// appliedVersions returns the versions already recorded, keyed by version.
func appliedVersions(ctx context.Context, conn *pgxpool.Conn) (map[int]bool, error) {
	rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("jobdb: list applied migrations: %w", err)
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("jobdb: scan migration version: %w", err)
		}
		out[v] = true
	}
	if err := rows.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return nil, fmt.Errorf("jobdb: list applied migrations: %w", err)
	}
	return out, nil
}
