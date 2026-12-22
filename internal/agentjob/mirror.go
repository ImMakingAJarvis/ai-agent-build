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

// MirrorJob is mirrorFiles for jobsd's mirror pass, which carries writes
// made by other nodes back to this node's files. It does nothing outside db
// mode, so it can never overwrite the files where they are the truth.
func (s *Store) MirrorJob(id string) { s.mirrorFiles(id) }

// mirrorFiles rewrites one job's files from its row. It does nothing in
// modes that do not mirror (files, dual — those write the files first and
// mirror after; dbonly — no files at all).
func (s *Store) mirrorFiles(id string) {
	if !s.mirrorsFiles() {
		return
	}
	// The flock serialises mirrors of one job against each other (and
	// against anything that still locks the job dir). The directory exists
	// in db mode — createDB makes it in every mode — but make sure, a
	// job ingested before the cutover may predate the mirror.
	if err := os.MkdirAll(s.JobDir(id), 0o755); err != nil {
		s.dbError(id, "mkdir", err)
		return
	}
	lock, err := s.lockJob(id)
	if err != nil {
		s.dbError(id, "lock", err)
		return
	}
	defer unlockJob(lock)

	pool, err := PoolFor(s)
	if err != nil {
		s.dbError(id, "connect", err)
		return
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
		return
	}
	if err == nil {
		var sp Spec
		var st State
		if uerr := json.Unmarshal(specB, &sp); uerr != nil {
			s.dbError(id, "mirrorjob", uerr)
			return
		}
		if uerr := json.Unmarshal(stateB, &st); uerr != nil {
			s.dbError(id, "mirrorstate", uerr)
			return
		}
		if err := writeJSON(filepath.Join(s.JobDir(id), "job.json"), sp); err != nil {
			s.dbError(id, "writejob", err)
			return
		}
		if err := writeJSON(filepath.Join(s.JobDir(id), "state.json"), st); err != nil {
			s.dbError(id, "writestate", err)
			return
		}
	}

	// The coordination files follow: job_files is their truth in these
	// modes, and the file is what the running rounds read.
	files, err := jobdb.ListFiles(ctx, pool, id)
	if err != nil {
		s.dbError(id, "listfiles", err)
		return
	}
	for _, f := range files {
		if !isDBFileName(f.Name) {
			continue
		}
		if err := writeFileAtomic(filepath.Join(s.JobDir(id), f.Name), f.Body); err != nil {
			s.dbError(id, "writefile:"+f.Name, err)
			return
		}
	}
}

// mirrorFile stores one coordination file (a dbFiles name) written through
// WriteFile into job_files. Its own statement: the files stay the
// coordination the running rounds use; the row is the database's copy.
// Failures are logged, never returned — the file is written first either
// way.
func (s *Store) mirrorFile(id, name string, data []byte) {
	if !s.wantsDB() {
		return
	}
	pool, err := PoolFor(s)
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

// isDBFileName reports whether name is one of the coordination files the
// db modes keep in job_files (the dbFiles list — continuation, results and
// wake files). Anything else in job_files is not mirrored to disk.
func isDBFileName(name string) bool {
	for _, n := range dbFiles {
		if n == name {
			return true
		}
	}
	return false
}