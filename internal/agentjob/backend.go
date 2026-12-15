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
)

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

// dbAuthoritative reports whether the database is the store's source of
// truth for reads AND writes: the db and dbonly modes. files and dual keep
// the files path for reads — in dual the files are what callers read and
// the database write beside them is best-effort (DualWrite).
func (s *Store) dbAuthoritative() bool {
	m := s.Mode()
	return m == ModeDB || m == ModeDBOnly
}

// SetMode persists the backend mode and validates it before writing.
// The mode setting is the store's bootstrap: resolveMode reads it from the
// settings FILE whatever the mode is (a dbonly store still has to resolve
// its own mode before it knows there is no files path), so SetMode always
// writes the file — and writes the database too when the database is
// authoritative, bypassing SetSetting's dbonly no-files rule.
func (s *Store) SetMode(m Mode) error {
	if !validMode(m) {
		return fmt.Errorf("agentjob: invalid backend mode %q", m)
	}
	if err := os.MkdirAll(s.settingsDir(), 0o755); err != nil {
		return err
	}
	if err := writeJSON(s.settingPath(settingJobsBackend), string(m)); err != nil {
		return err
	}
	if s.dbAuthoritative() {
		// Best-effort: resolveMode reads the FILE, so the file write above
		// is the switch. The database copy keeps DB-side readers in sync;
		// a database that cannot take it is logged, never a failed toggle.
		if err := s.dbSetSetting(settingJobsBackend, string(m)); err != nil {
			s.logDBError("settings", "set-mode-db", err)
		}
	}
	return nil
}