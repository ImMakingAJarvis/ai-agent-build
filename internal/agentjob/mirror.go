// The db-mode file mirror (card pgq-13): after a committed database
// transaction, the job's files under <dir>/jobs/<id>/ are rewritten from
// the row — job.json, state.json and the coordination files (dbFiles) —
// so the readers that still walk the directory keep seeing the truth.
// dbonly stops even this (pgq-22); the mirror never runs there.
//
// The mirror re-selects the row under the job's flock rather than writing
// the transaction's own documents, so two interleaved mirrors of the same
// job converge on the latest committed row instead of racing each other's
// snapshots. A mirror failure is logged to jobdb-errors.log, never
// returned: the row is the truth, the files are the convenience.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// mirrorFiles rewrites one job's files from its row. It does nothing in
// modes that do not mirror (files, dual — those write the files first and
// mirror after; dbonly — no files at all). The error is returned for
// jobsd's mirror pass to count (jobsd_mirror_errors_total) as well as
// logged: every failure path still writes the log line, and the callers
// inside the store keep ignoring it — the row is the truth, the files are
// the convenience.
func (s *Store) mirrorFiles(id string) error {
	if !s.mirrorsFiles() {
		return nil
	}
	// The flock serialises mirrors of one job against each other (and
	// against anything that still locks the job dir). The directory exists
	// in db mode — createDB makes it in every mode — but make sure, a
	// job ingested before the cutover may predate the mirror.
	if err := os.MkdirAll(s.JobDir(id), 0o755); err != nil {
		s.dbError(id, "mkdir", err)
		return err
	}
	lock, err := s.lockJob(id)
	if err != nil {
		s.dbError(id, "lock", err)
		return err
	}
	defer unlockJob(lock)

	pool, err := s.db()
	if err != nil {
		s.dbError(id, "connect", err)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()

	// Re-select under the lock: whatever the latest committed row is, the
	// files converge to it.
	var specB, stateB []byte
	err = pool.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).
		Scan(&specB, &stateB)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.dbError(id, "select", err)
		return err
	}
	if err == nil {
		var sp Spec
		var st State
		if uerr := json.Unmarshal(specB, &sp); uerr != nil {
			s.dbError(id, "mirrorjob", uerr)
			return uerr
		}
		if uerr := json.Unmarshal(stateB, &st); uerr != nil {
			s.dbError(id, "mirrorstate", uerr)
			return uerr
		}
		if err := writeJSON(filepath.Join(s.JobDir(id), "job.json"), sp); err != nil {
			s.dbError(id, "writejob", err)
			return err
		}
		if err := writeJSON(filepath.Join(s.JobDir(id), "state.json"), st); err != nil {
			s.dbError(id, "writestate", err)
			return err
		}
	}

	// The coordination files follow: job_files is their truth in these
	// modes, and the file is what the running rounds read.
	files, err := jobdb.ListFiles(ctx, pool, id)
	if err != nil {
		s.dbError(id, "listfiles", err)
		return err
	}
	for _, f := range files {
		if !isDBFileName(f.Name) {
			continue
		}
		if err := writeFileAtomic(filepath.Join(s.JobDir(id), f.Name), f.Body); err != nil {
			s.dbError(id, "writefile:"+f.Name, err)
			return err
		}
	}
	return nil
}

// MirrorJob rewrites one job's files from its database row and reports a
// failure. jobsd's mirror pass (card pgq-17) calls it for every job whose
// row or coordination files changed after the pass's cursor — the writes
// other nodes made against the shared database. It does nothing outside db
// mode, where the store's own writes keep the files current.
func (s *Store) MirrorJob(id string) error { return s.mirrorFiles(id) }