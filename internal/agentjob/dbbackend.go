// The db read path and the write transaction (card pgq-13): in db and
// dbonly modes Postgres answers the reads (Get, List, Children,
// StalledWaiting, ...) and every job write is one transaction — the row
// locked FOR UPDATE, fn's changes, the UPDATE, the event and the outbox
// doorbells — with the file mirror (mirror.go) following the commit. In db
// mode a database failure is the caller's: the database is the truth, so a
// failed read or write is returned, not logged and swallowed like the
// dual-mode mirror's.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// dbReadTimeout bounds one read-path query: a read that cannot answer in
// time fails the caller, the same contract a file read under load has.
const dbReadTimeout = 5 * time.Second

// getDB loads one job's row. A missing job answers the os.ErrNotExist
// wrapped error the files mode's os.ReadFile answers, so callers that map
// "job absent" keep working untouched.
func (s *Store) getDB(id string) (Job, error) {
	pool, err := s.db()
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

// listDB selects every job's full documents, in no particular order —
// List sorts them in Go afterwards, exactly as the files mode does.
func (s *Store) listDB() ([]Job, error) {
	pool, err := s.db()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	rows, err := pool.Query(ctx, `SELECT spec, state FROM jobs`)
	if err != nil {
		return nil, fmt.Errorf("agentjob: list jobs: %w", err)
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return nil, fmt.Errorf("agentjob: list jobs: %w", err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: list jobs: %w", err)
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: list jobs: %w", err)
	}
	return jobs, nil
}

// listLite is the picker's walk: every job WITHOUT its instructions
// (spec - 'instructions'), plus a plan-worker flag the SQL computes for
// the one check PlanWorkerOwned would have run in Go. Instructions are
// the fat half of a job document — a queue of a few thousand jobs holds
// megabytes of card text no picker needs — so the ready/dependency walk
// (recover, SweepDeps, the pickers, PhotoReady, StalledWaiting) reads
// this instead of the full documents. Jobs with neither the tag nor the
// plan trigger come back with dbPlanWorker false and empty Instructions;
// PlanWorkerOwned consults the flag.
func (s *Store) listLite() ([]Job, error) {
	pool, err := s.db()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	// The trigger half of the flag mirrors planTriggerRe in Go: the
	// instructions are a planworker.Job JSON object whose "trigger" is
	// plan_epic or replan_epic. btrim with the whitespace class covers
	// strings.TrimSpace; the COALESCE keeps a job without tags a false,
	// never NULL.
	const q = `
		SELECT (spec - 'instructions') AS spec, state,
		       COALESCE(((spec->'tags' ? $1)
		                 OR (btrim(coalesce(spec->>'instructions', ''), E' \t\n\r\v\f') LIKE '{%'
		                     AND coalesce(spec->>'instructions', '') ~ '"trigger"[[:space:]]*:[[:space:]]*"(plan|replan)_epic"')
), false) AS plan_worker
		FROM jobs`
	rows, err := pool.Query(ctx, q, TagPlanWorker)
	if err != nil {
		return nil, fmt.Errorf("agentjob: list jobs (lite): %w", err)
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var specB, stateB []byte
		var planWorker bool
		if err := rows.Scan(&specB, &stateB, &planWorker); err != nil {
			return nil, fmt.Errorf("agentjob: list jobs (lite): %w", err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: list jobs (lite): %w", err)
		}
		j.dbPlanWorker = planWorker
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: list jobs (lite): %w", err)
	}
	return jobs, nil
}

// scanJobs is the fetch the ready/dependency walk uses: the lite select in
// the db modes, List in files mode. Callers that need the full documents
// (the CLI's list -json, the dashboard) keep calling List.
func (s *Store) scanJobs() ([]Job, error) {
	if s.readsDB() {
		jobs, err := s.listLite()
		if err != nil {
			return nil, err
		}
		// The picker's contract is List order — pin, band, owner turn,
		// effective priority, age — and the group walk takes a slot's
		// best as its FIRST candidate in that order. listLite returns
		// rows in whatever order Postgres hands them back, so the lite
		// walk sorts exactly as List does.
		return s.sortQueue(jobs)
	}
	return s.List()
}

// hydrate re-reads a job the lite walk picked: the picker hands out a job
// with its instructions stripped (listLite), and the caller runs the job
// it is given, instructions and all. It does nothing in files mode, where
// the pick is already whole.
func (s *Store) hydrate(j *Job) error {
	if j == nil || !s.readsDB() {
		return nil
	}
	full, err := s.getDB(j.ID)
	if err != nil {
		return err
	}
	*j = full
	return nil
}

// createDB is create's database transaction (card pgq-13): the row is
// inserted only when the id is new — the Mkdir-exists answer, in SQL — and
// the event and the outbox doorbells ride the same transaction. The
// job's directory is still created in every mode (the blobs live there,
// and the db-mode mirror writes the job documents back into it).
func (s *Store) createDB(sp Spec, st State, ev Event) (bool, error) {
	if err := os.MkdirAll(s.JobDir(sp.ID), 0o755); err != nil {
		return false, err
	}
	// The default affinity is a store setting, and in db mode reading a
	// setting is a database query on the pool. It must be resolved BEFORE
	// Begin: a pool query inside the transaction would ask for a second
	// connection while this one is held (and the row locked) — under
	// contention that is a self-deadlock every writer times out of.
	defAff := s.DefaultAffinity()
	pool, err := s.db()
	if err != nil {
		return false, err
	}
	specB, err := json.Marshal(sp)
	if err != nil {
		return false, err
	}
	stateB, err := json.Marshal(st)
	if err != nil {
		return false, err
	}
	row := jobdb.JobRow{
		ID: sp.ID, Spec: specB, State: stateB,
		Pool: PoolFor(sp), Grp: sp.Group(),
		Affinity: AffinityFor(sp, defAff),
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()
	added, err := jobdb.InsertJobIfMissing(ctx, tx, row)
	if err != nil {
		return false, err
	}
	if !added {
		// A redelivered message: the job exists, nothing is written.
		return false, nil
	}
	if ev.Kind == "" {
		ev.Kind = DeriveKind("", st.Status)
	}
	if ev.Kind != "" {
		if err := jobdb.AppendEvent(ctx, tx, jobdb.EventRow{
			JobID: sp.ID, Event: ev.Kind,
			FromStatus: "", ToStatus: st.Status,
			Actor: Actor(), Detail: capDetail(ev.Detail),
		}); err != nil {
			return false, err
		}
	}
	if err := s.outboxRules(ctx, tx, row, nil, st, ev, ""); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	committed = true
	// The file mirror follows the commit (db mode only; dbonly stops even
	// that — pgq-22). Its failures are logged, never returned: the row is
	// the truth and the files are readers' convenience.
	s.mirrorFiles(sp.ID)
	return true, nil
}

// updateDB is update's database transaction (card pgq-13): SELECT ... FOR
// UPDATE on the job's row, fn, the UPDATE, the event and the outbox
// doorbells — one transaction, the row locked across all of it, so two
// writers of one job serialise in Postgres exactly as the files mode's
// flock serialises them. A database failure is returned (the database is
// the truth in these modes); after the commit the file mirror follows.
//
// fn has the same contract as the files mode's update fn: no locking Store
// methods of the same job inside (the lock here is the row lock).
func (s *Store) updateDB(id string, ev Event, fn func(*Job) error) (Job, error) {
	// As in createDB: the default affinity is a setting read, resolved
	// before Begin so the transaction never asks the pool for a second
	// connection while holding one and the row lock.
	defAff := s.DefaultAffinity()
	pool, err := s.db()
	if err != nil {
		return Job{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return Job{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	var specB, stateB []byte
	var version int64
	var leaseOwner pgtype.Text
	err = tx.QueryRow(ctx,
		`SELECT spec, state, version, lease_owner FROM jobs WHERE id = $1 FOR UPDATE`, id).
		Scan(&specB, &stateB, &version, &leaseOwner)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, os.ErrNotExist)
	}
	if err != nil {
		return Job{}, fmt.Errorf("agentjob: job %s: %w", id, err)
	}
	before, err := scanJob(specB, stateB)
	if err != nil {
		return Job{}, err
	}
	oldSpec, err := json.Marshal(before.Spec)
	if err != nil {
		return Job{}, err
	}
	oldState, err := json.Marshal(before.State)
	if err != nil {
		return Job{}, err
	}

	next := before
	if err := fn(&next); err != nil {
		if errors.Is(err, ErrNoChange) {
			_ = tx.Rollback(context.Background())
			return before, nil
		}
		return next, err
	}
	// Fencing (card pgq-14): this store's lease keeper still holds the id,
	// and the row's lease belongs to ANOTHER worker — this write comes from
	// a round that lost its lease (the reaper put the job back, or a new
	// owner claimed it). Refuse it, and record what it tried to do as a
	// stale_write in its own transaction: the row is the truth, and the
	// truth says this worker no longer holds the job.
	if s.keeperHolds(id) && leaseOwner.Valid && leaseOwner.String != "" && leaseOwner.String != s.WorkerID() {
		_ = tx.Rollback(context.Background())
		s.writeStaleWrite(id, before.Status, next.State)
		return next, ErrLeaseLost
	}
	newSpec, err := json.Marshal(next.Spec)
	if err != nil {
		return next, err
	}
	newState, err := json.Marshal(next.State)
	if err != nil {
		return next, err
	}
	wrote := string(newSpec) != string(oldSpec) || string(newState) != string(oldState)
	if wrote {
		row := jobdb.JobRow{
			ID: id, Spec: newSpec, State: newState,
			Pool: PoolFor(next.Spec), Grp: next.Spec.Group(),
			Affinity: AffinityFor(next.Spec, defAff),
		}
		_, err := tx.Exec(ctx, `
			UPDATE jobs
			SET spec = $2, state = $3, pool = $4, grp = $5, affinity = $6,
			    version = $7, updated_at = now()
			WHERE id = $1`,
			id, row.Spec, row.State, row.Pool, row.Grp, row.Affinity, version+1)
		if err != nil {
			return next, fmt.Errorf("agentjob: job %s: %w", id, err)
		}
	}
	if ev.Kind == "" {
		ev.Kind = DeriveKind(before.Status, next.Status)
	}
	if wrote || ev.Kind != "" {
		from := before.Status
		if ev.Kind != "" {
			if err := jobdb.AppendEvent(ctx, tx, jobdb.EventRow{
				JobID: id, Event: ev.Kind,
				FromStatus: from, ToStatus: next.State.Status,
				Actor: Actor(), Detail: capDetail(ev.Detail),
			}); err != nil {
				return next, err
			}
		}
		row := jobdb.JobRow{
			ID: id, Spec: newSpec, State: newState,
			Pool: PoolFor(next.Spec), Grp: next.Spec.Group(),
			Affinity: AffinityFor(next.Spec, defAff),
		}
		if err := s.outboxRules(ctx, tx, row, &before.State, next.State, ev, from); err != nil {
			return next, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return next, err
	}
	committed = true
	// The file mirror follows the commit (db mode only). Its failures are
	// logged, never returned: the row is the truth.
	s.mirrorFiles(id)
	return next, nil
}
