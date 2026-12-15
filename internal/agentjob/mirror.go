// mirror.go — the files mirror of the database modes (card
// agentjob-db-mirror).
//
// In db mode Postgres is the source of truth, but tools that still read
// the files store (the dashboard, the CLI, the runner scripts) must see
// current data. Every committed database write calls mirrorJob, which —
// under the job's flock — rewrites the job's files from the committed
// row:
//
//	state.json — the row's state document, byte-for-byte
//	job.json   — the row's spec document, byte-for-byte (written last,
//	             the files store's visibility convention: a job dir
//	             without job.json is not yet a visible job)
//	<name>     — every job_files row of the job (continuation.md,
//	             continuation.json, results.json, wake.json, ...),
//	             each under the job dir under its base name
//
// mirrorJob is idempotent: mirroring the same row twice writes the same
// bytes. It never returns an error — a mirror failure must not fail the
// caller's COMMITTED write; the row is already in Postgres, and the next
// write (or the next mirrorJob call) repairs the files. Failures are
// logged to <dataDir>/jobdb-errors.log with the stable prefix
// "agentjob: mirror:" (MirrorLogPrefix), the token a counter or
// `db verify` greps for.
package agentjob

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/jackc/pgx/v5"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// MirrorLogPrefix prefixes every mirror-failure log message. It is the
// stable token for a counter (or a grep over jobdb-errors.log): the log
// line carries it even though the operation column already says "mirror".
const MirrorLogPrefix = "agentjob: mirror:"

// mirrorJob rewrites one job's files from its committed database row.
// It never fails the caller: every error is logged (MirrorLogPrefix) and
// swallowed. Called after a committed write; safe to call any time the
// row may be newer than the files.
func (s *Store) mirrorJob(id string) {
	if err := s.mirrorJobFromDB(id); err != nil {
		s.logDBError(id, "mirror", fmt.Errorf("%s %w", MirrorLogPrefix, err))
	}
}

// mirrorJobFromDB is the working half of mirrorJob: it returns the error
// instead of logging it, so a caller that wants to know (a test, a
// repair tool) can. The row's documents and its job_files rows are read
// inside one transaction, so the mirror cannot mix a before and an after
// of the same write.
func (s *Store) mirrorJobFromDB(id string) error {
	pool, err := PoolFor(s)
	if err != nil {
		return fmt.Errorf("pool: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	var specB, stateB []byte
	err = tx.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).
		Scan(&specB, &stateB)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("job %s: no row to mirror", id)
	}
	if err != nil {
		return fmt.Errorf("read row: %w", err)
	}
	files, err := jobdb.ListFiles(ctx, tx, id)
	if err != nil {
		return err
	}

	// The job's flock — the same file every job writer takes — so a
	// mirror can never interleave with a files write.
	dir := s.JobDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open lock: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("flock: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)

	// state.json first, job.json last: the Ingest visibility convention.
	if err := writeFileAtomic(filepath.Join(dir, "state.json"), stateB); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "job.json"), specB); err != nil {
		return err
	}
	for _, f := range files {
		name := filepath.Base(f.Name)
		if name == "" || name == "." || name == ".." ||
			name == "job.json" || name == "state.json" || name == "lock" {
			// Never let a coordination file shadow a document the mirror
			// itself owns, and never let a name escape the job dir.
			continue
		}
		if err := writeFileAtomic(filepath.Join(dir, name), f.Body); err != nil {
			return err
		}
	}
	return nil
}

// writeFileAtomic writes b to path via a temp file and a rename: a reader
// sees either the old bytes or the new ones, never a half write. The
// bytes go out as given — the mirror never re-marshals, so the files
// stay byte-for-byte the documents the database committed.
func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}