package jobdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier is the slice of a connection the row functions in this package
// use: both *pgxpool.Pool (no transaction) and pgx.Tx satisfy it, so every
// function here runs inside the caller's transaction or straight on the
// pool, whichever the card calls for.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// JobRow is one job's documents plus the routing columns the schema derives
// nothing from: the pool, the round-robin group and the affinity are the
// store's answers (agentjob.PoolFor, Spec.Group, AffinityFor) at write
// time, not recomputed here — this package is row level and must not import
// agentjob.
type JobRow struct {
	ID       string
	Spec     []byte // job.json, as the store wrote it
	State    []byte // state.json, as the store wrote it
	Pool     string
	Grp      string
	Affinity string
}

// UpsertJob writes one job's row: insert, or on conflict replace the
// documents and routing columns, bump version and updated_at. The generated
// columns (status, title, driver, ...) follow from spec/state; nothing here
// writes them.
func UpsertJob(ctx context.Context, q Querier, row JobRow) error {
	if row.ID == "" {
		return errors.New("jobdb: UpsertJob: empty job id")
	}
	if row.Affinity == "" {
		row.Affinity = "box"
	}
	_, err := q.Exec(ctx, `
		INSERT INTO jobs (id, spec, state, pool, grp, affinity)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO UPDATE SET
			spec       = EXCLUDED.spec,
			state      = EXCLUDED.state,
			pool       = EXCLUDED.pool,
			grp        = EXCLUDED.grp,
			affinity   = EXCLUDED.affinity,
			version    = jobs.version + 1,
			updated_at = now()`,
		row.ID, row.Spec, row.State, row.Pool, row.Grp, row.Affinity)
	if err != nil {
		return fmt.Errorf("jobdb: upsert job %s: %w", row.ID, err)
	}
	return nil
}

// InsertJobIfMissing writes the row only when the id is new; an existing
// job is a redelivered message and reports (false, nil) without touching
// it — the file store's "Mkdir said it exists" answer, in SQL.
func InsertJobIfMissing(ctx context.Context, q Querier, row JobRow) (bool, error) {
	if row.ID == "" {
		return false, errors.New("jobdb: InsertJobIfMissing: empty job id")
	}
	if row.Affinity == "" {
		row.Affinity = "box"
	}
	tag, err := q.Exec(ctx, `
		INSERT INTO jobs (id, spec, state, pool, grp, affinity)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO NOTHING`,
		row.ID, row.Spec, row.State, row.Pool, row.Grp, row.Affinity)
	if err != nil {
		return false, fmt.Errorf("jobdb: insert job %s: %w", row.ID, err)
	}
	return tag.RowsAffected() == 1, nil
}
