package agentjob

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// The store's write seam (card pgq-7): every mutation of a job goes through
// create or update, each carrying the Event it raises. One write path means
// one lock, one "did anything change" answer and one place for the event
// log (pgq-8) to hang off.

// ErrNoChange says fn decided nothing has to happen: update writes neither
// job.json nor state.json and returns the job as it read it. A mutator
// returns it when its own precondition makes the write pointless (an
// idempotent no-op) instead of silently writing the same bytes again.
var ErrNoChange = errors.New("agentjob: no change")

// lockJob takes the job's flock — the file Claim has always locked,
// jobs/<id>/lock — and returns the open handle the caller must close. It
// blocks until the lock is free: two writers of one job are serialised here,
// which is what makes read-modify-write (AddTag, SetOrder, ...) safe.
func (s *Store) lockJob(id string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(s.JobDir(id), "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func unlockJob(lock *os.File) {
	if lock == nil {
		return
	}
	// The kernel drops the lock on Close anyway; unlocking keeps a crash of
	// an in-between reader from seeing the file held by a dead fd.
	_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	_ = lock.Close()
}

// create writes a brand new job: state.json first, job.json last (a job
// without job.json is not visible to readers, so a half-written job reads as
// absent, not as a broken one). The directory must not exist yet — an
// existing job is a redelivered message, and create reports (false, nil)
// without touching it. ev names the event this raised (ingested).
func (s *Store) create(sp Spec, st State, ev Event) (bool, error) {
	if s.readsDB() {
		// db/dbonly (card pgq-13): the transaction is the write; the files
		// follow its commit (db mode) or not at all (dbonly).
		return s.createDB(sp, st, ev)
	}
	if err := os.Mkdir(s.JobDir(sp.ID), 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	if err := writeJSON(filepath.Join(s.JobDir(sp.ID), "state.json"), st); err != nil {
		return false, err
	}
	if err := writeJSON(filepath.Join(s.JobDir(sp.ID), "job.json"), sp); err != nil {
		return true, err
	}
	// Dual mode (card pgq-9): the files are written, so mirror the job into
	// Postgres. The Mkdir above is create's serialization point — no flock
	// is taken here — and a mirror failure is logged, never returned.
	s.mirrorJob(sp, st, ev, nil)
	return true, nil
}

// update is the one write path for an existing job. It takes the job's flock,
// reads the job, hands it to fn, and writes job.json only when the marshalled
// Spec changed and state.json only when the marshalled State changed — a
// mutator that decides to change nothing (or returns ErrNoChange) leaves both
// files as they were. fn may return an error to abort: nothing is written and
// the error is returned as it is.
//
// An empty ev.Kind is filled from the status change (DeriveKind). Events are
// carried, not stored, in this card.
//
// fn MUST NOT call any Store method that takes the same lock (another
// update/create, or anything locking jobs/<id>/lock): the flock is per open
// file description, so a nested acquire in the same process deadlocks instead
// of re-entering. Read-only helpers (Get, List, results, Ops, ...) and
// writers of other files (PutOp, markServed, sidecars) are fine; do the job's
// own state changes in fn, not through a mutator.
func (s *Store) update(id string, ev Event, fn func(*Job) error) (Job, error) {
	if s.readsDB() {
		// db/dbonly (card pgq-13): the row locked FOR UPDATE is the lock;
		// one transaction carries fn, the UPDATE, the event and the
		// doorbells, and the file mirror follows the commit.
		return s.updateDB(id, ev, fn)
	}
	lock, err := s.lockJob(id)
	if err != nil {
		return Job{}, err
	}
	defer unlockJob(lock)

	before, err := s.Get(id)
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
			return before, nil
		}
		return next, err
	}

	newSpec, err := json.Marshal(next.Spec)
	if err != nil {
		return next, err
	}
	newState, err := json.Marshal(next.State)
	if err != nil {
		return next, err
	}
	wrote := false
	if string(newSpec) != string(oldSpec) {
		if err := writeJSON(filepath.Join(s.JobDir(id), "job.json"), next.Spec); err != nil {
			return next, err
		}
		wrote = true
	}
	if string(newState) != string(oldState) {
		if err := writeJSON(filepath.Join(s.JobDir(id), "state.json"), next.State); err != nil {
			return next, err
		}
		wrote = true
	}
	if ev.Kind == "" {
		ev.Kind = DeriveKind(before.Status, next.Status)
	}
	// Dual mode (card pgq-9): mirror the write into Postgres — the row, the
	// event and the doorbells — in one transaction, still under the job's
	// flock so the mirror never runs ahead of the files. A write that
	// changed nothing and raised no event mirrors nothing.
	if wrote || ev.Kind != "" {
		s.mirrorJob(next.Spec, next.State, ev, &before.State)
	}
	return next, nil
}

// setState writes a job's state.json with no change detection and no event.
// Production code all goes through create/update (cards pgq-7/pgq-8); only
// tests seed corrupt or in-between states with it directly.
func (s *Store) setState(id string, st State) error {
	if s.readsDB() {
		// db/dbonly (card pgq-13): seed the state through the database —
		// no change detection, no event of its own (a status change the
		// seed implies still derives one, as any write would).
		_, err := s.updateDB(id, Event{}, func(j *Job) error {
			j.State = st
			return nil
		})
		return err
	}
	return writeJSON(filepath.Join(s.JobDir(id), "state.json"), st)
}
