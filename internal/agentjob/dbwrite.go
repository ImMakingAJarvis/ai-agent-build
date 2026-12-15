package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// The dual write (card pgq-9): every job mutation the file store makes is
// mirrored into Postgres in one transaction — the row, the event, and the
// doorbells Design §2 asks for — after the file write and still under the
// job's flock, so the mirror can never run ahead of the files.
//
// A mirror failure is never the caller's: it appends one line to
// <dir>/jobdb-errors.log and returns. In dual mode the files remain the
// store the runner trusts; the log is what "jarvis-jobs db status" tails
// and what pgq-15's retry/spool/replay will work from.

// maxDetailBytes caps an event's detail: a ledger line describes the write,
// it does not swallow it. Bigger details are replaced by a marker that
// says how big the real one was.
const maxDetailBytes = 8 * 1024

// dbTxTimeout bounds one mirror transaction. The job's flock is held across
// it, so a slow database may delay another writer of the SAME job by this
// long — and no longer.
const dbTxTimeout = 5 * time.Second

// mirrorJob upserts the job's row, appends its event and adds its outbox
// doorbells, in one transaction. before is the job's State as it was
// (nil for a created job); from is the status the job came from, and the
// outbox rules read it. sp and st are the documents as they were just
// written to disk — the row carries the same bytes the files hold.
func (s *Store) mirrorJob(sp Spec, st State, ev Event, before *State) {
	if !s.wantsDB() {
		return
	}
	id := sp.ID
	pool, err := s.db()
	if err != nil {
		s.dbError(id, "connect", err)
		return
	}
	specB, err := json.Marshal(sp)
	if err != nil {
		s.dbError(id, "marshal", err)
		return
	}
	stateB, err := json.Marshal(st)
	if err != nil {
		s.dbError(id, "marshal", err)
		return
	}
	affinity := AffinityFor(sp, s.DefaultAffinity())
	row := jobdb.JobRow{
		ID: id, Spec: specB, State: stateB,
		Pool: PoolFor(sp), Grp: sp.Group(), Affinity: affinity,
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		s.dbError(id, "begin", err)
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	if err := jobdb.UpsertJob(ctx, tx, row); err != nil {
		s.dbError(id, "upsert", err)
		return
	}
	from := ""
	if before != nil {
		from = before.Status
	}
	if ev.Kind != "" {
		e := jobdb.EventRow{
			JobID: id, Event: ev.Kind,
			FromStatus: from, ToStatus: st.Status,
			Actor: Actor(), Detail: capDetail(ev.Detail),
		}
		if err := jobdb.AppendEvent(ctx, tx, e); err != nil {
			s.dbError(id, "event", err)
			return
		}
	}
	if err := s.outboxRules(ctx, tx, row, before, st, ev, from); err != nil {
		s.dbError(id, "outbox", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.dbError(id, "commit", err)
		return
	}
	committed = true
}

// outboxRules adds the doorbell rows of Design §2 that this card owns
// (rules 1-4; rule 5 — a ready job whose not_before has passed — is
// jobsd's, pgq-17). The job's own row is already upserted in this
// transaction, so the queries below see the write's after-state. A lost
// doorbell costs one poll interval and a duplicate finds nothing to claim,
// so the rules may overlap; none of them may be missed silently.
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

// mirrorFile stores one coordination file (a dbFiles name) written through
// Store.WriteFile into job_files. Its own statement: the files stay the
// coordination the running rounds use; the row is the database's copy.
func (s *Store) mirrorFile(id, name string, data []byte) {
	if !s.wantsDB() {
		return
	}
	pool, err := s.db()
	if err != nil {
		s.dbError(id, "connect", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	if err := jobdb.PutFile(ctx, pool, id, name, data); err != nil {
		s.dbError(id, "putfile", err)
	}
}

// mirrorSetting stores one setting written through the settings seam into
// store_settings, as the same text the file holds. The "-" job id says the
// line is about the store's own preferences, not a job.
func (s *Store) mirrorSetting(name string) {
	if !s.wantsDB() {
		return
	}
	b, err := os.ReadFile(s.settingPath(name))
	if err != nil {
		s.dbError("-", "readsetting", err)
		return
	}
	pool, err := s.db()
	if err != nil {
		s.dbError("-", "connect", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	if err := jobdb.PutSetting(ctx, pool, name, string(b)); err != nil {
		s.dbError("-", "putsetting", err)
	}
}

// isDBFileName reports whether name is one of the coordination files the
// store swaps for the database (card pgq-8).
func isDBFileName(name string) bool {
	for _, n := range dbFiles {
		if n == name {
			return true
		}
	}
	return false
}

// dbError appends one line to <dir>/jobdb-errors.log:
// <RFC3339>\t<id>\t<op>\t<error>. The log is the mirror's only voice —
// dual mode never fails a file write — and "jarvis-jobs db status" tails
// it. A failure to write the log is silence: there is nothing left to
// report it to.
func (s *Store) dbError(id, op string, err error) {
	line := fmt.Sprintf("%s\t%s\t%s\t%s\n",
		time.Now().UTC().Format(time.RFC3339), id, op, err)
	f, oerr := os.OpenFile(filepath.Join(s.dir, "jobdb-errors.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if oerr != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}
