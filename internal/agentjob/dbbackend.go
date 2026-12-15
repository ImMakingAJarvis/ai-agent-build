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

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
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
// dbWriteTimeout bounds one FOR UPDATE write transaction: it holds the
// row lock for its whole life, so it gets the DualWrite budget, not the
// read budget.
const dbWriteTimeout = 10 * time.Second

// writeThroughDB is the database mode's write (card agentjob-db-mirror):
// it takes SELECT ... FOR UPDATE on the job's row inside one transaction,
// hands the row to mutate, writes the changed documents back, commits —
// and only then calls mirrorJob, which rewrites the job's files from the
// committed row under the job's flock.
//
// A mutate error rolls the transaction back and is returned: the row is
// untouched. A database failure is returned (in db/dbonly modes the
// database is the source of truth — handleDBError returns it; the caller's
// write did NOT happen). A MIRROR failure never is: the write is already
// committed, and mirrorJob logs and swallows.
func (s *Store) writeThroughDB(jobID string, mutate func(j *Job) error) error {
	pool, err := PoolFor(s)
	if err != nil {
		return s.handleDBError(jobID, "pool", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbWriteTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return s.handleDBError(jobID, "begin", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	// FOR UPDATE: the row lock every other writeThroughDB on this job
	// waits on, so two mutators cannot interleave a read-modify-write.
	var specB, stateB []byte
	err = tx.QueryRow(ctx,
		`SELECT spec, state FROM jobs WHERE id = $1 FOR UPDATE`, jobID).
		Scan(&specB, &stateB)
	if errors.Is(err, pgx.ErrNoRows) {
		// The same "job absent" answer the files path gives through
		// os.ReadFile, so callers that map the sentinel keep working.
		return fmt.Errorf("agentjob: job %s: %w", jobID, os.ErrNotExist)
	}
	if err != nil {
		return s.handleDBError(jobID, "lock row", err)
	}
	j, err := scanJob(specB, stateB)
	if err != nil {
		return s.handleDBError(jobID, "scan", err)
	}
	if err := mutate(&j); err != nil {
		return err // rollback: the row is untouched
	}
	specOut, err := json.Marshal(j.Spec)
	if err != nil {
		return s.handleDBError(jobID, "marshal spec", err)
	}
	stateOut, err := json.Marshal(j.State)
	if err != nil {
		return s.handleDBError(jobID, "marshal state", err)
	}
	row := jobdb.JobRow{
		ID:       jobID,
		Spec:     specOut,
		State:    stateOut,
		Pool:     "default",
		Grp:      j.Spec.Epic,
		Affinity: affinityFromJob(j),
	}
	if err := jobdb.UpsertJob(ctx, tx, row); err != nil {
		return s.handleDBError(jobID, "upsert", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return s.handleDBError(jobID, "commit", err)
	}
	// The write is committed. The mirror is best-effort and must never
	// turn a committed write into a failure for the caller.
	s.mirrorJob(jobID)
	return nil
}

// writeState is the mode-routed state write (card agentjob-db-mirror):
// the database modes commit through writeThroughDB (row locked FOR
// UPDATE, then mirrored), files and dual keep the plain file write.
// Mutators not yet wired keep calling setState directly — the follow-up
// write-wiring covers them — but SweepDeps is routed, because SetStatus
// and Hold follow it and a sweep that only rewrote files would leave the
// committed rows stale.
func (s *Store) writeState(id string, st State) error {
	if s.dbAuthoritative() {
		return s.writeThroughDB(id, func(j *Job) error {
			j.State = st
			return nil
		})
	}
	return s.setState(id, st)
}

// ingestDB is the database mode's Ingest (card agentjob-db-mirror): the
// row goes in first — insert-if-missing, the SQL twin of the files path's
// "Mkdir said it exists" — and only then are the files mirrored from the
// committed row under the job's flock. A duplicate id changes nothing and
// answers (false, nil), exactly as the files path.
func (s *Store) ingestDB(sp Spec) (bool, error) {
	status := Ready
	if sp.HasTag(TagNightly) {
		status = Parked
	}
	st := State{Status: status}
	specB, err := json.Marshal(sp)
	if err != nil {
		return false, err
	}
	stateB, err := json.Marshal(st)
	if err != nil {
		return false, err
	}
	pool, err := PoolFor(s)
	if err != nil {
		return false, s.handleDBError(sp.ID, "pool", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbWriteTimeout)
	defer cancel()
	job := Job{Spec: sp, State: st}
	row := jobdb.JobRow{
		ID:       sp.ID,
		Spec:     specB,
		State:    stateB,
		Pool:     "default",
		Grp:      sp.Epic,
		Affinity: affinityFromJob(job),
	}
	added, err := jobdb.InsertJobIfMissing(ctx, pool, row)
	if err != nil {
		return false, s.handleDBError(sp.ID, "insert", err)
	}
	if !added {
		// A redelivered message or a second migration run: the row is
		// already there and nothing changes.
		return false, nil
	}
	s.mirrorJob(sp.ID)
	return true, nil
}

// dbWaiting is the database answer to the waiting page's list
// (card agentjob-db-mirror): every job whose generated status column says
// waiting, in queue order. The lite select keeps the instructions out —
// the waiting page reports, it never runs the jobs — and
// sortQueueOrders gives the same order the files mode's List-then-filter
// leaves.
func (s *Store) dbWaiting() ([]Job, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	rows, err := pool.Query(ctx,
		`SELECT spec - 'instructions' AS spec, state FROM jobs WHERE status = 'waiting'`)
	if err != nil {
		return nil, fmt.Errorf("agentjob: db waiting jobs: %w", err)
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return nil, fmt.Errorf("agentjob: db waiting jobs: %w", err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: db waiting jobs: %w", err)
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: db waiting jobs: %w", err)
	}
	if err := s.sortQueueOrders(jobs); err != nil {
		return nil, err
	}
	return jobs, nil
}
