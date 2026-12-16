// backend.go — mode selection for the job store's write path.
//
// The store can write to files only (the default, "files"), to both files
// and the database ("dual"), to the database only ("db"), or to the
// database with no file fallback ("dbonly"). The mode is read from
// <dataDir>/settings/jobs_backend.json (a JSON string), overridden by the
// environment variable JARVIS_JOBS_BACKEND. The default is "files" so
// the store works with no database present.
package agentjob

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// wantsDB reports whether the store writes to Postgres at all (dual, db,
// dbonly): files mode never touches the database.
func (s *Store) wantsDB() bool { return s.Mode() != ModeFiles }

// readsDB reports whether reads and the write transaction are answered by
// Postgres: db and dbonly (card pgq-13). The files remain what a db-mode
// store writes beside the database; dbonly stops even that (pgq-22).
func (s *Store) readsDB() bool {
	return s.Mode() == ModeDB || s.Mode() == ModeDBOnly
}

// mirrorsFiles reports whether the store keeps <dir>/jobs as a mirror of
// the database rows: db mode only. dbonly writes no files at all.
func (s *Store) mirrorsFiles() bool { return s.Mode() == ModeDB }

// dbTxTimeout bounds one db-mode transaction: a Postgres that does not
// answer costs the write at most this long, never wedges the queue
// (outage handling — retry, spool, replay — is pgq-15's).
const dbTxTimeout = 5 * time.Second

// Close closes the store's database pool (if one was created) and releases
// its test-schema reference. The file store needs no closing.
func (s *Store) Close() {
	if s.dbRelease != nil {
		s.dbRelease()
		s.dbRelease = nil
	}
	if s.ps != nil && s.ps.pool != nil {
		s.ps.pool.Close()
		s.ps.pool = nil
	}
}

// dbError records a database-mode failure (a mirror write, a read that
// could not answer) in <dir>/jobdb-errors.log. It never returns an error:
// the log is the last resort, and failing to write it must not cascade.
func (s *Store) dbError(id, op string, err error) {
	line := fmt.Sprintf("%s	%s	%s	%s\n",
		time.Now().UTC().Format(time.RFC3339), id, op, err)
	f, oerr := os.OpenFile(filepath.Join(s.dir, "jobdb-errors.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if oerr != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}

// Mode is the backend write mode for the job store.
type Mode string

const (
	// ModeFiles writes to the file store only (the default).
	ModeFiles Mode = "files"
	// ModeDual writes to the file store first, then to the database in
	// the same flock. A database error is swallowed and logged to
	// <dataDir>/jobdb-errors.log — the caller never sees it.
	ModeDual Mode = "dual"
	// ModeDB writes to the database only. The file store is still
	// written for compatibility, but the database is the source of truth.
	ModeDB Mode = "db"
	// ModeDBOnly writes to the database only, with no file fallback.
	ModeDBOnly Mode = "dbonly"
)

// validMode reports whether m is one of the four valid modes.
func validMode(m Mode) bool {
	switch m {
	case ModeFiles, ModeDual, ModeDB, ModeDBOnly:
		return true
	}
	return false
}

// settingJobsBackend is the settings key for the backend mode.
const settingJobsBackend = "jobs_backend"

// RunSinkFor returns the job_runs sink for the store's mode (card
// pgq-11): nil in files mode — the jsonl is the whole story there — and
// otherwise a jobdb sink on the store's lazily connected pool, so the
// sink needs no connection of its own and a database that is down at
// start comes back with the next job. History owns the error handling:
// the sink logs and never fails the job.
func RunSinkFor(s *Store) queue.RunSink {
	if s.Mode() == ModeFiles {
		return nil
	}
	return jobdb.NewRunSinkFunc(func() (*pgxpool.Pool, error) { return PoolFor(s) })
}

// EnvJobsBackend is the environment variable that overrides the file
// setting. When set and valid, it wins over the file.
const EnvJobsBackend = "JARVIS_JOBS_BACKEND"

// resolveMode returns the effective backend mode. Resolution order:
//  1. $JARVIS_JOBS_BACKEND (if set and a valid mode)
//  2. <dataDir>/settings/jobs_backend.json (if it holds a valid mode)
//  3. ModeFiles (the default)
func resolveMode(dataDir string) Mode {
	// 1. Environment wins.
	if env := os.Getenv(EnvJobsBackend); env != "" {
		m := Mode(strings.TrimSpace(strings.ToLower(env)))
		if validMode(m) {
			return m
		}
		// Invalid env value: fall through to the file (or default).
	}

	// 2. Settings file.
	path := filepath.Join(dataDir, "settings", settingJobsBackend+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		return ModeFiles
	}
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return ModeFiles
	}
	m := Mode(strings.TrimSpace(strings.ToLower(v)))
	if validMode(m) {
		return m
	}
	return ModeFiles
}

// Mode returns the store's effective backend mode.
func (s *Store) Mode() Mode {
	return resolveMode(s.dir)
}

// SetMode persists the backend mode to the settings file. It validates
// the mode before writing.
func (s *Store) SetMode(m Mode) error {
	if !validMode(m) {
		return fmt.Errorf("agentjob: invalid backend mode %q", m)
	}
	return s.SetSetting(settingJobsBackend, string(m))
}