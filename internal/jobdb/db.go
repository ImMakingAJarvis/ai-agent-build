// Package jobdb is the PostgreSQL seam of the job store (plan-jobs-db,
// pgq-6): the pool, the migration runner and the schema-version contract.
//
// It is row level on purpose — it must not import internal/agentjob. The
// documents (job.json, state.json) travel as jsonb; the typed readers and
// writers belong to the store seam cards (pgq-7 and later).
//
// Nothing in here migrates on its own: a service opens a pool, calls
// Require at start, and tells the owner to run "jarvis-jobs db migrate"
// when the schema is behind.
package jobdb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// UnreachableError is the DSN-parsed-but-server-did-not-answer failure
// (card jobs-show-list-json): Open pings the pool it just built, and a
// ping that fails means no command may pretend the database answered.
// The CLI prints Error() — exactly one stable line, "jobdb: cannot reach
// postgres at <host:port>" — and exits 1, so a script never sees an
// empty list where an error belongs. The underlying dial error stays
// reachable through Unwrap for logs, but is not part of the printed line.
type UnreachableError struct {
	Addr string // the host:port that was dialled
	Err  error  // the ping/dial failure
}

func (e *UnreachableError) Error() string {
	return "jobdb: cannot reach postgres at " + e.Addr
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// sqlStateUndefinedTable is PostgreSQL's "relation does not exist".
const sqlStateUndefinedTable = "42P01"

// MaxConns is the pool ceiling every jobdb pool gets. The job store is
// one writer per node plus a few readers; 200 server connections are
// shared by the whole stack, so nothing here may take them by default.
const MaxConns int32 = 8

// Open parses dsn, builds a pool and pings it. The caller owns the pool
// (Close). A DSN that parses but does not connect is an error here, never
// a pool that fails later: every caller checks the schema at start.
func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("jobdb: parse dsn: %w", err)
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = MaxConns
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("jobdb: new pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		port := cfg.ConnConfig.Port
		if port == 0 {
			port = 5432
		}
		return nil, &UnreachableError{
			Addr: net.JoinHostPort(cfg.ConnConfig.Host, strconv.Itoa(int(port))),
			Err:  err,
		}
	}
	return pool, nil
}

// Version returns the highest migration version recorded in the current
// search_path, or 0 when the schema has not been migrated (the
// schema_migrations table does not exist yet).
func Version(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var v int
	err := pool.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&v)
	if err != nil {
		if isUndefinedTable(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("jobdb: schema version: %w", err)
	}
	return v, nil
}

// Require fails unless the schema is at least v. The message names the
// remedy, because the fix is always the same command run by the owner:
// services never migrate themselves.
func Require(ctx context.Context, pool *pgxpool.Pool, v int) error {
	got, err := Version(ctx, pool)
	if err != nil {
		return err
	}
	if got < v {
		return fmt.Errorf("jobdb: schema %d, need %d: run jarvis-jobs db migrate", got, v)
	}
	return nil
}

// pgErrCode returns the SQLSTATE of a server error, if err is one.
func pgErrCode(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code, true
	}
	return "", false
}

// isUndefinedTable reports err as PostgreSQL 42P01 (relation does not
// exist) — the "not migrated yet" case, not a failure.
func isUndefinedTable(err error) bool {
	code, ok := pgErrCode(err)
	return ok && code == sqlStateUndefinedTable
}
