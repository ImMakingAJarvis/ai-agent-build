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
)

// The store's backend mode (plan-jobs-db, pgq-9): which store the runner
// trusts and what the store writes beside it.
//
//	files   (default) the files under <dir>/jobs — today's behaviour, no
//	        database connection at all.
//	dual    the files stay the truth; every write is mirrored into
//	        Postgres (one transaction per job write, card pgq-9) and the
//	        outbox rings the doorbell for jobsd (pgq-17).
//	db      Postgres is the truth: reads and the write transaction live in
//	        the database (card pgq-13), and every committed write is
//	        mirrored back to <dir>/jobs so the file readers keep working.
//	        The write stop (files no longer mirrored) is pgq-22.
//	dbonly  the files stop entirely — NOT BUILT until pgq-22.
const (
	ModeFiles  = "files"
	ModeDual   = "dual"
	ModeDB     = "db"
	ModeDBOnly = "dbonly"
)

// ErrModeNotAvailable is the answer for the modes the store does not serve
// yet: the message names the cards that unblock them.
const ErrModeNotAvailable = "not available before pgq-22"

// settingJobsBackend names the mode setting: <dir>/settings/
// jobs_backend.json, e.g. {"mode":"dual"}. "jarvis-jobs db mode [files|
// dual]" writes it (Store.SetMode); JARVIS_JOBS_BACKEND overrides it for
// one machine at a time.
const settingJobsBackend = "jobs_backend"

// Mode returns the store's backend mode: $JARVIS_JOBS_BACKEND when set,
// else the jobs_backend setting, else files. A mode the store does not
// know answers as files — an unreadable preference must never connect to a
// database.
//
// The setting is read from the file mirror directly (settingRaw), never
// through getSetting: getSetting routes to the database according to the
// mode, and resolving the mode through it would recurse. In db mode the
// file mirror carries jobs_backend too (putSetting writes both), so the
// answer is the same.
func (s *Store) Mode() string {
	if m := os.Getenv("JARVIS_JOBS_BACKEND"); m != "" {
		return m
	}
	b, err := s.settingRaw(settingJobsBackend)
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

// SetMode persists the backend mode. files, dual and db are settable (db
// since pgq-13); dbonly answers ErrModeNotAvailable (pgq-22 owns it), and
// any other name is refused. The write goes through the settings seam, so
// a database-aware store mirrors the change into store_settings too.
func (s *Store) SetMode(mode string) error {
	switch mode {
	case ModeFiles, ModeDual, ModeDB:
	case ModeDBOnly:
		return fmt.Errorf("agentjob: mode %s: %s", mode, ErrModeNotAvailable)
	default:
		return fmt.Errorf("agentjob: unknown backend mode %q (files|dual|db)", mode)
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

// readsDB reports whether reads and the write transaction are answered by
// Postgres: db and dbonly (card pgq-13). The files remain what a db-mode
// store writes beside the database; dbonly stops even that (pgq-22).
func (s *Store) readsDB() bool {
	switch s.Mode() {
	case ModeDB, ModeDBOnly:
		return true
	}
	return false
}

// mirrorsFiles reports whether the store keeps <dir>/jobs as a mirror of
// the database rows: db mode only. dbonly writes no files at all.
func (s *Store) mirrorsFiles() bool { return s.Mode() == ModeDB }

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
// store that never connected has nothing to do here. A test-binary store
// (db mode, schema ref-counted per store dir — card pgq-13) instead
// releases its reference through dbRelease: the pool is shared with any
// sibling store on the same dir and closes when the last one closes.
func (s *Store) Close() {
	// The lease keeper (card pgq-14) stops first: its beat may be mid-query
	// on the pool, so it is joined before the pool goes away.
	s.stopKeeper()
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if s.dbRelease != nil {
		release := s.dbRelease
		s.dbRelease = nil
		s.dbPool = nil
		release()
		return
	}
	if s.dbPool != nil {
		s.dbPool.Close()
		s.dbPool = nil
	}
}
