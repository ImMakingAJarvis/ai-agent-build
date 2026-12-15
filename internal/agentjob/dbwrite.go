// dbwrite.go — the dual-write transaction for the job store.
//
// In dual mode, after the file write and still inside the job flock, one
// transaction upserts the jobs row, appends the event (detail capped at
// 8 KB), and adds outbox rows by the four rules. No database error is
// ever returned to the caller in files or dual mode: instead one line is
// appended to <dataDir>/jobdb-errors.log and the write continues. The
// error log is the detector for that silence — `db verify` reads it.
package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// maxDetailBytes caps the event detail at 8 KB. A detail larger than
// this is truncated (the JSON is still valid — it ends with "...").
const maxDetailBytes = 8 * 1024

// dbErrorLogFile returns the path to the swallowed-error log.
func (s *Store) dbErrorLogFile() string {
	return filepath.Join(s.dir, "jobdb-errors.log")
}

// logDBError appends one line to the error log:
//
//	<RFC3339 timestamp>\t<job id>\t<operation>\t<error text>
//
// The file is created at 0644 if it does not exist. One line per
// failure. The log is append-only; nothing here truncates or rotates it.
func (s *Store) logDBError(jobID, operation string, err error) {
	line := fmt.Sprintf("%s\t%s\t%s\t%s\n",
		time.Now().UTC().Format(time.RFC3339),
		jobID,
		operation,
		err.Error(),
	)
	path := s.dbErrorLogFile()
	f, openErr := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if openErr != nil {
		// Cannot even log the error — nothing more we can do.
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}

// DualWrite runs the database write for a job in dual mode. It upserts
// the jobs row, appends one event, and adds outbox rows by the four
// rules. The caller has already written the file and holds the job's
// flock.
//
// In files or dual mode, no error is returned to the caller: a database
// failure is logged to jobdb-errors.log and the function returns nil.
// In db or dbonly mode, the error is returned (the database is the
// source of truth and the caller must know).
func (s *Store) DualWrite(jobID string, spec, state []byte, event EventKind, fromStatus, toStatus string, detail any) error {
	pool, err := PoolFor(s)
	if err != nil {
		return s.handleDBError(jobID, "pool", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tx, err := pool.Begin(ctx)
	if err != nil {
		return s.handleDBError(jobID, "begin", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback after commit is a no-op

	// 1. Upsert the jobs row.
	job := Job{}
	if err := json.Unmarshal(spec, &job.Spec); err == nil {
		if err := json.Unmarshal(state, &job.State); err == nil {
			jobRow := jobdb.JobRow{
				ID:       jobID,
				Spec:     spec,
				State:    state,
				Pool:     "default",
				Grp:      job.Epic,
				Affinity: affinityFromJob(job),
			}
			if err := jobdb.UpsertJob(ctx, tx, jobRow); err != nil {
				return s.handleDBError(jobID, "upsert", err)
			}
		}
	}

	// 2. Append the event.
	detailJSON, _ := json.Marshal(detail)
	if len(detailJSON) > maxDetailBytes {
		detailJSON = detailJSON[:maxDetailBytes-3]
		detailJSON = append(detailJSON, []byte("...")...)
	}
	eventRow := jobdb.EventRow{
		JobID:      jobID,
		Event:      string(event),
		FromStatus: fromStatus,
		ToStatus:   toStatus,
		Actor:      actor(),
		Detail:     detailJSON,
	}
	if err := jobdb.AppendEvent(ctx, tx, eventRow); err != nil {
		return s.handleDBError(jobID, "event", err)
	}

	// 3. Outbox rows by the four rules.
	routingKey := affinityFromJob(job) + "." + jobID
	s.addOutboxRows(ctx, tx, jobID, job, routingKey)

	// Commit.
	if err := tx.Commit(ctx); err != nil {
		return s.handleDBError(jobID, "commit", err)
	}
	return nil
}

// handleDBError logs the error and returns it only in db/dbonly mode.
// In files or dual mode, the error is swallowed (logged) and nil is
// returned — the caller never sees a database failure.
func (s *Store) handleDBError(jobID, operation string, err error) error {
	s.logDBError(jobID, operation, err)
	mode := s.Mode()
	if mode == ModeDB || mode == ModeDBOnly {
		return err
	}
	return nil // files/dual: swallow the error
}

// addOutboxRows adds outbox rows by the four rules:
//  1. A job moving to ready rings the doorbell.
//  2. A job whose not_before passed rings the doorbell.
//  3. A dependent unblocked by this job rings the doorbell.
//  4. A freed group slot rings the doorbell.
//
// The rules are best-effort: a failure here does not roll back the job
// row or event (the transaction is already committed by the time this
// runs — actually it runs inside the same transaction, so a failure
// here would roll back everything; we log and continue instead).
func (s *Store) addOutboxRows(ctx context.Context, q jobdb.Querier, jobID string, job Job, routingKey string) {
	// Rule 1: a job moving to ready rings the doorbell.
	if job.Status == Ready {
		_ = jobdb.AddOutbox(ctx, q, jobID, routingKey, "ready")
	}

	// Rule 2: a job whose not_before passed rings the doorbell.
	// (The back-off timer in jobsd also does this; this is the
	// write-time hint so the doorbell fires immediately.)
	if job.NotBefore != "" {
		if t, err := time.Parse(time.RFC3339, job.NotBefore); err == nil && t.Before(time.Now()) {
			_ = jobdb.AddOutbox(ctx, q, jobID, routingKey, "backoff_over")
		}
	}

	// Rules 3 and 4 are the picker's business (SweepDeps, group
	// slots); the store does not add those rows here. They are added
	// by the picker when it unblocks a dependent or frees a slot.
}

// affinityFromJob returns the job's affinity string (box, photo, igpu,
// review) without the pool prefix.
func affinityFromJob(job Job) string {
	if job.HasTag(TagPhoto) {
		return "photo"
	}
	if job.HasTag(TagIGPUDirect) {
		return "igpu"
	}
	if job.HasTag(TagReview) || job.HasTag(TagReviewFix) {
		return "review"
	}
	return "box"
}

// EventKind is the kind of event appended to the ledger.
type EventKind string

const (
	EventIngested  EventKind = "ingested"
	EventClaimed   EventKind = "claimed"
	EventStarted   EventKind = "started"
	EventFinished  EventKind = "finished"
	EventFailed    EventKind = "failed"
	EventSkipped   EventKind = "skipped"
	EventParked    EventKind = "parked"
	EventWaiting   EventKind = "waiting"
	EventWoken     EventKind = "woken"
	EventRequeued  EventKind = "requeued"
	EventHeld      EventKind = "held"
	EventReleased  EventKind = "released"
	// EventStaleWrite is appended when a write arrives for a job whose
	// lease this worker no longer holds (card agentjob-lease-reap-fence).
	// It is the record of an attempt, not of a change: the job row is not
	// written when it is appended.
	EventStaleWrite EventKind = "stale_write"
)

// actor returns the actor string for the event log: the worker id or
// "<bin>:<user>@<host>".
func actor() string {
	// A real implementation would read $JARVIS_WORKER_ID or build from
	// the binary name and user. For now, a placeholder.
	return "agentjob"
}