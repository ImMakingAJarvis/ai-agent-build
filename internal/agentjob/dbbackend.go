// dbbackend.go — the database read path of the job store (card
// agentjob-db-read-path).
//
// In the database modes (dual, db, dbonly) Postgres answers the reads:
// each jobs row's spec and state jsonb are rebuilt into the same Job
// values the files mode returns — same fields, same owner fallback, same
// queue order — so callers cannot tell which backend answered. The
// generated columns (status, created_at, ...) carry the routing and
// filtering decisions that would otherwise be a Go walk over every
// document; the documents themselves are the source of the values.
//
// Files mode never touches the database: every function here takes its
// pool from PoolFor, which is only reached in the database modes, and
// PoolFor itself is lazy — a files-mode store never opens a connection.
// The dispatch (Store.Get and friends choosing this path by mode) lands
// with the read-wiring card; this card is the database side of the seam.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// dbReadTimeout bounds one read-path query. A read that cannot answer in
// time fails the caller — the same contract a file read under load has.
const dbReadTimeout = 5 * time.Second

// readsDB reports whether the store's reads answer from the database:
// every mode except files. Callers gate on it so files mode never reaches
// PoolFor (and never opens a connection).
func (s *Store) readsDB() bool { return s.Mode() != ModeFiles }

// scanJob rebuilds a Job from the two jsonb documents of one jobs row.
// It is the database twin of the files mode's Get: the same unmarshal of
// job.json into Spec and state.json into State, and the same mu-3 owner
// fallback (a job written before Spec.Owner existed reads as
// DefaultOwner), so the two backends are indistinguishable to callers.
func scanJob(specB, stateB []byte) (Job, error) {
	var j Job
	if err := json.Unmarshal(specB, &j.Spec); err != nil {
		return j, fmt.Errorf("agentjob: db read: spec: %w", err)
	}
	if j.Owner == "" {
		j.Owner = DefaultOwner
	}
	if err := json.Unmarshal(stateB, &j.State); err != nil {
		return j, fmt.Errorf("agentjob: db read: state: %w", err)
	}
	return j, nil
}

// dbGet loads one job's FULL row — Get is the one read that always
// carries the instructions, because the caller is about to run the job.
// A missing job answers an os.ErrNotExist-wrapped error, so callers that
// map "job absent" keep working untouched.
func (s *Store) dbGet(id string) (Job, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return Job{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	var specB, stateB []byte
	err = pool.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).
		Scan(&specB, &stateB)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, os.ErrNotExist)
	}
	if err != nil {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, err)
	}
	j, err := scanJob(specB, stateB)
	if err != nil {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, err)
	}
	return j, nil
}

// listLiteSQL is the list view's query, and it deliberately does NOT
// select the instructions: spec - 'instructions' strips the largest field
// in the table (the job card text, megabytes across a few thousand jobs)
// and the list view never needs it — List orders and reports, the caller
// that runs a job re-reads it whole through dbGet. Every other spec field
// (class, priority, owner, tags, parent_id, wait_until, created_at) stays,
// which is all the ordering and the filtering read.
const listLiteSQL = `SELECT spec - 'instructions' AS spec, state FROM jobs`

// listLite runs listLiteSQL: every job without its instructions, in
// whatever order Postgres hands them back. dbList sorts them into queue
// order afterwards, exactly as the files mode does.
func (s *Store) listLite() ([]Job, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	rows, err := pool.Query(ctx, listLiteSQL)
	if err != nil {
		return nil, fmt.Errorf("agentjob: db list jobs (lite): %w", err)
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return nil, fmt.Errorf("agentjob: db list jobs (lite): %w", err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: db list jobs (lite): %w", err)
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: db list jobs (lite): %w", err)
	}
	return jobs, nil
}

// sortQueueOrders sorts jobs into the queue order Store.List promises:
// pinned-ready first (Pin ascending), then band (Store.BandOrder), then
// owner round-robin (mu-8), then effective priority desc, then age, then
// ID. It is the files mode's List comparator moved onto an already-loaded
// slice — KEEP IN SYNC with List in store.go; TestDBBackendListParity
// pins the two against each other so drift fails a test, not a queue.
func (s *Store) sortQueueOrders(jobs []Job) error {
	rank, err := s.bandRank()
	if err != nil {
		return err
	}
	fair := fairnessFactsFor(jobs)
	sort.Slice(jobs, func(a, b int) bool {
		x, y := jobs[a], jobs[b]
		if kx, ky := pinKey(x), pinKey(y); kx != ky {
			return kx < ky
		}
		if rx, ry := rank[EffectiveClass(x.Class, x.Source)], rank[EffectiveClass(y.Class, y.Source)]; rx != ry {
			return rx < ry
		}
		ox, oy := users.Resolve(x.Owner), users.Resolve(y.Owner)
		if lx, ly := fair.lastStarted[ox], fair.lastStarted[oy]; !lx.Equal(ly) {
			return lx.Before(ly)
		}
		if ex, ey := x.Priority+fair.bump[ox], y.Priority+fair.bump[oy]; ex != ey {
			return ex > ey
		}
		if !x.CreatedAt.Equal(y.CreatedAt) {
			return x.CreatedAt.Before(y.CreatedAt)
		}
		return x.ID < y.ID
	})
	return nil
}

// dbList is the database answer to Store.List: the lite select (no
// instructions), sorted into the same queue order the files mode returns.
func (s *Store) dbList() ([]Job, error) {
	jobs, err := s.listLite()
	if err != nil {
		return nil, err
	}
	if err := s.sortQueueOrders(jobs); err != nil {
		return nil, err
	}
	return jobs, nil
}

// dbChildren is the database answer to Store.Children: every job whose
// spec names parentID, sorted by ID — the same order the files mode's
// List-filter-resort produces. Children carry the full documents (the
// caller may run or report a child), so this is a plain select, not the
// lite one.
func (s *Store) dbChildren(parentID string) ([]Job, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	rows, err := pool.Query(ctx,
		`SELECT spec, state FROM jobs WHERE spec->>'parent_id' = $1 ORDER BY id`, parentID)
	if err != nil {
		return nil, fmt.Errorf("agentjob: db children of %s: %w", parentID, err)
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return nil, fmt.Errorf("agentjob: db children of %s: %w", parentID, err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: db children of %s: %w", parentID, err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: db children of %s: %w", parentID, err)
	}
	return out, nil
}

// dbStalledWaiting is the database answer to Store.StalledWaiting: the
// waiting jobs whose wake deadline has passed but which the switchboard
// has not woken. The generated status column (indexed, jobs_status) does
// the "is waiting" half in SQL; the deadline lives in the spec
// (wait_until) and is compared in Go, so the answer is exactly the files
// mode's — including the two exclusions: a job with no deadline at all
// waits by design and is never stalled, and the comparison is against
// the caller's clock, not the database's.
func (s *Store) dbStalledWaiting(now time.Time) ([]Job, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	rows, err := pool.Query(ctx,
		`SELECT spec - 'instructions' AS spec, state FROM jobs WHERE status = 'waiting'`)
	if err != nil {
		return nil, fmt.Errorf("agentjob: db stalled waiting: %w", err)
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return nil, fmt.Errorf("agentjob: db stalled waiting: %w", err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: db stalled waiting: %w", err)
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: db stalled waiting: %w", err)
	}
	// Queue order, as the files mode's List-then-filter leaves it.
	if err := s.sortQueueOrders(jobs); err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range jobs {
		dl := j.WaitDeadline()
		if !dl.IsZero() && now.After(dl) {
			out = append(out, j)
		}
	}
	return out, nil
}