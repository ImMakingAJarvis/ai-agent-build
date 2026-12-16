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

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// dbReadTimeout bounds one read-path query: a read that cannot answer in
// time fails the caller, the same contract a file read under load has.
const dbReadTimeout = 5 * time.Second

// getDB loads one job's row. A missing job answers the os.ErrNotExist
// wrapped error the files mode's os.ReadFile answers, so callers that map
// "job absent" keep working untouched.
func (s *Store) getDB(id string) (Job, error) {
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

// listDB selects every job's full documents, in no particular order —
// List sorts them in Go afterwards, exactly as the files mode does.
func (s *Store) listDB() ([]Job, error) {
	pool, err := PoolFor(s)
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
	pool, err := PoolFor(s)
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
	pool, err := PoolFor(s)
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
		Pool: "default", Grp: sp.Group(),
		Affinity: affinityFromJob(Job{Spec: sp}),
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
	pool, err := PoolFor(s)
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
	var leaseOwner *string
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
	if s.keeperHolds(id) && leaseOwner != nil && *leaseOwner != "" && *leaseOwner != s.WorkerID() {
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
			Pool: "default", Grp: next.Spec.Group(),
			Affinity: affinityFromJob(Job{Spec: next.Spec}),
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
			Pool: "default", Grp: next.Spec.Group(),
			Affinity: affinityFromJob(Job{Spec: next.Spec}),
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

// capDetail renders an event's detail for the ledger, capped at
// maxDetailBytes: a detail over the cap is replaced by a marker naming the
// real size, because a jsonb column is not the place to swallow a
// transcript.
func capDetail(detail map[string]any) []byte {
	if len(detail) == 0 {
		return []byte("{}")
	}
	b, err := json.Marshal(detail)
	if err != nil || len(b) > maxDetailBytes {
		marker, merr := json.Marshal(map[string]any{
			"detail_truncated": true,
			"detail_bytes":     len(b),
		})
		if merr != nil {
			return []byte("{}")
		}
		return marker
	}
	return b
}

// outboxRules writes the doorbells for a job write inside its transaction
// (card pgq-13): the routing key is "<pool>.<affinity>", the same key the
// files mode's outbox uses, so a db-mode write rings the same bells.
func (s *Store) outboxRules(ctx context.Context, tx pgx.Tx, row jobdb.JobRow, before *State, st State, ev Event, from string) error {
	key := row.Pool + "." + row.Affinity

	// 1. The status became ready from anything else: a doorbell for the
	// job — ingest, requeue, wake, release, unpark, dep-unblock, nightly
	// enqueue, lease expiry and restart all land here.
	if st.Status == Ready && from != Ready {
		reason := ev.Kind
		if reason == "" {
			reason = EventRequeued
		}
		if err := jobdb.AddOutbox(ctx, tx, row.ID, key, reason); err != nil {
			return err
		}
	}

	// 2. A ready job's not_before was cleared: a doorbell. The job was
	// already ready (rule 1 does not fire) but the back-off that held the
	// picker off it is gone.
	if st.Status == Ready && st.NotBefore == "" && before != nil && before.NotBefore != "" {
		if err := jobdb.AddOutbox(ctx, tx, row.ID, key, "not_before_cleared"); err != nil {
			return err
		}
	}

	// 3. The job became done: a doorbell for each ready job that lists it
	// in depends_on — its dependency is satisfied. The result set is drained
	// before the first outbox insert: pgx carries one query per connection at
	// a time, so a write on the same tx while rows are open fails "conn busy".
	if st.Status == Done {
		type depTarget struct{ id, key string }
		var targets []depTarget
		rows, err := tx.Query(ctx,
			`SELECT id, pool, affinity FROM jobs
			 WHERE status = 'ready' AND spec->'depends_on' ? $1`, row.ID)
		if err != nil {
			return fmt.Errorf("dependents of %s: %w", row.ID, err)
		}
		for rows.Next() {
			var depID, depPool, depAff string
			if err := rows.Scan(&depID, &depPool, &depAff); err != nil {
				rows.Close()
				return fmt.Errorf("dependents of %s: %w", row.ID, err)
			}
			targets = append(targets, depTarget{depID, depPool + "." + depAff})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return fmt.Errorf("dependents of %s: %w", row.ID, err)
		}
		for _, d := range targets {
			if err := jobdb.AddOutbox(ctx, tx, d.id, d.key, EventDepUnblocked); err != nil {
				return err
			}
		}
	}

	// 4. The job left claimed/running/paused (finished, failed, requeued,
	// paused-and-moved-on): its group's per-epic slot is free, so ring a
	// doorbell for every (pool, affinity) that has ready jobs in the same
	// group — the picker may now take one of them.
	if from != st.Status && (from == Claimed || from == Running || from == Paused) {
		var targets [][2]string // drained first, as in rule 3: one query per conn
		rows, err := tx.Query(ctx,
			`SELECT DISTINCT pool, affinity FROM jobs
			 WHERE status = 'ready' AND grp = $1`, row.Grp)
		if err != nil {
			return fmt.Errorf("group %s: %w", row.Grp, err)
		}
		for rows.Next() {
			var p, a string
			if err := rows.Scan(&p, &a); err != nil {
				rows.Close()
				return fmt.Errorf("group %s: %w", row.Grp, err)
			}
			targets = append(targets, [2]string{p, a})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return fmt.Errorf("group %s: %w", row.Grp, err)
		}
		for _, t := range targets {
			if err := jobdb.AddOutbox(ctx, tx, row.ID, t[0]+"."+t[1], "slot_freed"); err != nil {
				return err
			}
		}
	}
	return nil
}