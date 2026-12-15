// Runtime settings for the job queue and dispatch lanes.
//
// Settings are simple key-value pairs persisted in <store-dir>/settings/
// as JSON files. The cloud lane reads cloud_workers to know how many
// parallel loops to run; the dashboard settings UI and the CLI
// (`jarvis-jobs workers`) write them.
package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// settingCloudWorkers is the number of parallel cloud-lane workers (1..6).
const settingCloudWorkers = "cloud_workers"

// settingsDir returns the directory where settings files live.
func (s *Store) settingsDir() string {
	return filepath.Join(s.dir, "settings")
}

// settingPath returns the path to one setting file.
func (s *Store) settingPath(name string) string {
	return filepath.Join(s.settingsDir(), name+".json")
}

// GetSetting returns a setting value as a string. A missing setting
// returns "" and no error (the caller applies the default). In the
// database modes the store_settings table answers (card
// agentjob-db-mirror); a database failure is returned — the callers
// (CloudWorkers, LocalWorkers) fall back to their defaults on error, so a
// dead database never wedges the lane. files and dual keep reading the
// settings files.
func (s *Store) GetSetting(name string) (string, error) {
	if s.dbAuthoritative() {
		return s.dbGetSetting(name)
	}
	b, err := os.ReadFile(s.settingPath(name))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return "", fmt.Errorf("agentjob: setting %s: %w", name, err)
	}
	return v, nil
}

// SetSetting persists a setting value. In the database modes the
// database is the source of truth: a database failure is returned and the
// setting did NOT stick. In db mode (not dbonly) the settings file is
// kept as a best-effort mirror for tools that still read it — a mirror
// failure is logged (MirrorLogPrefix) and never fails the write. files
// and dual keep the files path.
func (s *Store) SetSetting(name, value string) error {
	if s.dbAuthoritative() {
		if err := s.dbSetSetting(name, value); err != nil {
			return err
		}
		if s.Mode() == ModeDB {
			if err := s.setSettingFile(name, value); err != nil {
				s.logDBError("settings", "mirror-setting",
					fmt.Errorf("%s %w", MirrorLogPrefix, err))
			}
		}
		return nil
	}
	return s.setSettingFile(name, value)
}

// setSettingFile is the files half of SetSetting: the settings dir plus
// one JSON file, atomic by temp+rename (writeJSON).
func (s *Store) setSettingFile(name, value string) error {
	if err := os.MkdirAll(s.settingsDir(), 0o755); err != nil {
		return err
	}
	return writeJSON(s.settingPath(name), value)
}

// dbGetSetting reads one setting from the store_settings table. A
// missing setting answers ("", nil) — jobdb.GetSetting's contract, the
// same answer the missing file gives.
func (s *Store) dbGetSetting(name string) (string, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return "", fmt.Errorf("agentjob: setting %s: %w", name, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	return jobdb.GetSetting(ctx, pool, name)
}

// dbSetSetting writes one setting to the store_settings table.
func (s *Store) dbSetSetting(name, value string) error {
	pool, err := PoolFor(s)
	if err != nil {
		return fmt.Errorf("agentjob: setting %s: %w", name, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	if err := jobdb.PutSetting(ctx, pool, name, value); err != nil {
		return fmt.Errorf("agentjob: setting %s: %w", name, err)
	}
	return nil
}

// DefaultCloudWorkers is the cloud-lane worker count when none is set, or
// the setting is unreadable. It is 1 on purpose: every cloud worker is a
// paid sonnet/opus round, and on 2026-12-13 three parallel workers ran one
// opus job at once (~$50). More workers is an explicit owner choice
// (`jarvis-jobs workers N`, the dashboard), never a fallback.
const DefaultCloudWorkers = 1

// CloudWorkers returns the number of parallel cloud-lane workers (1..6).
// A missing or invalid file falls back to DefaultCloudWorkers (1) so a bad
// file can never wedge the lane — nor widen it.
func (s *Store) CloudWorkers() (int, error) {
	v, err := s.GetSetting(settingCloudWorkers)
	if err != nil {
		// Unreadable or corrupt: fall back to the default, so a bad file
		// can never wedge the lane.
		return DefaultCloudWorkers, nil
	}
	if v == "" {
		return DefaultCloudWorkers, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 6 {
		return DefaultCloudWorkers, nil // invalid: fall back to default
	}
	return n, nil
}

// SetCloudWorkers persists the cloud-lane worker count (1..6).
func (s *Store) SetCloudWorkers(n int) error {
	if n < 1 || n > 6 {
		return fmt.Errorf("agentjob: cloud_workers must be 1..6, got %d", n)
	}
	return s.SetSetting(settingCloudWorkers, strconv.Itoa(n))
}

// settingLocalWorkers is how many local (brain) rounds run at once
// (card lw-4, docs/agent-lanes.md step 3). The default is 1 — Nathan,
// 2026-12-12: "I'd rather do one thing fast than two things slow" — and
// lw-6 sets the default from the 1-vs-2 measurements. Only the owner
// raises it: the auto guard (lw-5) puts it back to 1 and never above.
const settingLocalWorkers = "local_workers"

// LocalWorkersHardMax is the ceiling when the build-slot count is unknown
// (resourced down and no runtime config): a file that says more than the
// engine has slots is clamped on read, so the setting can never promise
// rounds the engine cannot run.
const LocalWorkersHardMax = 8

// LocalWorkers returns how many local rounds may run at once, clamped to
// 1..maxSlots. maxSlots <= 0 means the build-slot count is unknown; the
// value is then clamped to LocalWorkersHardMax instead. A missing, empty
// or unreadable file falls back to DefaultLocalWorkers, so a bad file can
// never wedge the lane.
func (s *Store) LocalWorkers(maxSlots int) (int, error) {
	max := maxSlots
	if max < 1 {
		max = LocalWorkersHardMax
	}
	v, err := s.GetSetting(settingLocalWorkers)
	if err != nil || v == "" {
		return DefaultLocalWorkers, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return DefaultLocalWorkers, nil
	}
	if n < 1 {
		n = 1
	}
	if n > max {
		n = max
	}
	return n, nil
}

// DefaultLocalWorkers is the worker count when nothing is set.
const DefaultLocalWorkers = 1

// SetLocalWorkers persists the local worker count, clamped to
// 1..maxSlots. Lowering it never stops a running round — the dispatcher
// simply hands out nothing new until the count is under the cap (the
// rounds in flight keep their leases).
func (s *Store) SetLocalWorkers(n, maxSlots int) error {
	max := maxSlots
	if max < 1 {
		max = LocalWorkersHardMax
	}
	if n < 1 || n > max {
		return fmt.Errorf("agentjob: local_workers must be 1..%d, got %d", max, n)
	}
	return s.SetSetting(settingLocalWorkers, strconv.Itoa(n))
}
