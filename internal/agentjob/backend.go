package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// The store's backend mode (plan-jobs-db, pgq-9): which store the runner
// trusts and what the store writes beside it.
//
//	files   (default) the files under <dir>/jobs — today's behaviour, no
//	        database connection at all.
//	dual    the files stay the truth; every write is mirrored into
//	        Postgres (one transaction per job write, card pgq-9) and the
//	        outbox rings the doorbell for jobsd (pgq-17).
//	db      the mirror is the truth and the files stop — NOT BUILT: the
//	        read path lands in pgq-13, the write stop in pgq-22.
//	dbonly  the files stop entirely — NOT BUILT until pgq-22.
const (
	ModeFiles  = "files"
	ModeDual   = "dual"
	ModeDB     = "db"
	ModeDBOnly = "dbonly"
)

// ErrModeNotAvailable is the answer for the modes the store does not serve
// yet: the message names the cards that unblock them.
const ErrModeNotAvailable = "not available before pgq-13/pgq-22"

// settingJobsBackend names the mode setting: <dir>/settings/
// jobs_backend.json, e.g. {"mode":"dual"}. "jarvis-jobs db mode [files|
// dual]" writes it (Store.SetMode); JARVIS_JOBS_BACKEND overrides it for
// one machine at a time.
const settingJobsBackend = "jobs_backend"

// Mode returns the store's backend mode: $JARVIS_JOBS_BACKEND when set,
// else the jobs_backend setting, else files. A mode the store does not
// know answers as files — an unreadable preference must never connect to a
// database.
func (s *Store) Mode() string {
	if m := os.Getenv("JARVIS_JOBS_BACKEND"); m != "" {
		return m
	}
	b, err := s.getSetting(settingJobsBackend)
	if err != nil || b == nil {
		return ModeFiles
	}
	var doc struct {
		Mode string `json:"mode"`
	}
	if json.Unmarshal(b, &doc) != nil || doc.Mode == "" {
		return ModeFiles
	}
	return doc.Mode
}

// SetMode persists the backend mode. Only files and dual are settable: db
// and dbonly answer ErrModeNotAvailable (pgq-13/pgq-22 own them), and any
// other name is refused. The write goes through the settings seam, so a
// dual-mode store mirrors the change into store_settings too.
func (s *Store) SetMode(mode string) error {
	switch mode {
	case ModeFiles, ModeDual:
	case ModeDB, ModeDBOnly:
		return fmt.Errorf("agentjob: mode %s: %s", mode, ErrModeNotAvailable)
	default:
		return fmt.Errorf("agentjob: unknown backend mode %q (files|dual)", mode)
	}
	return s.putSetting(settingJobsBackend, map[string]string{"mode": mode})
}

// wantsDB reports whether writes go to the database as well as the files:
// every mode but files (and every mode files does not recognise).
func (s *Store) wantsDB() bool {
	switch s.Mode() {
	case ModeDual, ModeDB, ModeDBOnly:
		return true
	}
	return false
}

// RunSinkFor returns the job_runs sink for the store's mode (card
// pgq-11): nil in files mode — the jsonl is the whole story there — and
// otherwise a jobdb sink on the store's lazily connected pool, so the
// sink needs no connection of its own and a database that is down at
// start comes back with the next job. History owns the error handling:
// the sink logs and never fails the job.
func RunSinkFor(s *Store) queue.RunSink {
	if !s.wantsDB() {
		return nil
	}
	return jobdb.NewRunSinkFunc(s.db)
}

// dbConnTimeout bounds the lazy dial: a Postgres that does not answer must
// cost a write at most this long, never wedge the queue (outage handling —
// retry, spool, replay — is pgq-15's).
const dbConnTimeout = 10 * time.Second

// db returns the store's Postgres pool, connecting lazily on the first
// write that needs it (card pgq-9): infra.PostgresDSN for the endpoint,
// jobdb.Open to connect, jobdb.Require for the schema contract — services
// never migrate themselves. A failed connect is returned, not cached: the
// next write tries again.
func (s *Store) db() (*pgxpool.Pool, error) {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.dbPool != nil {
		return s.dbPool, nil
	}
	dsn, err := infra.PostgresDSN()
	if err != nil {
		return nil, fmt.Errorf("agentjob: postgres endpoint: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbConnTimeout)
	defer cancel()
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		pool.Close()
		return nil, err
	}
	s.dbPool = pool
	return pool, nil
}

// Close releases the lazily connected pool. The files need no closing; a
// store that never connected has nothing to do here.
func (s *Store) Close() {
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.dbPool != nil {
		s.dbPool.Close()
		s.dbPool = nil
	}
}
