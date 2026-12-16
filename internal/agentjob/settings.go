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
	"syscall"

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

// The settings seam (card pgq-8): every setting file is read through
// getSetting and written through putSetting, and a read-modify-write cycle
// goes through updateSetting, which holds settings/.lock across the whole
// cycle. Callers name a setting, never a path — the day the settings move
// into the database, that is the only code that changes.
//
// putSetting and updateSetting take settings/.lock (flock LOCK_EX, the same
// mechanism as the job locks): writers of the settings tree serialise there
// instead of dropping each other's updates. getSetting takes no lock — every
// write is a temp+rename (writeFileAtomic), so a lock-free reader sees the
// old file or the new one, never a torn one. The lock is never nested: fn
// inside updateSetting must not call putSetting or updateSetting.

// withSettingsLock holds settings/.lock (LOCK_EX) for the duration of fn.
func (s *Store) withSettingsLock(fn func() error) error {
	if err := os.MkdirAll(s.settingsDir(), 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(s.settingsDir(), ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return err
	}
	defer unlockJob(lock)
	return fn()
}

// getSetting reads one setting's raw JSON bytes. A missing setting answers
// (nil, nil) — the caller applies its default. Lock-free by design (atomic
// renames mean no torn read); the lock exists for the cycles.
//
// The db modes read the setting from store_settings (card pgq-13): the
// database is the truth and the file is the mirror putSetting/updateSetting
// keep beside it. files and dual keep reading the file.
func (s *Store) getSetting(name string) ([]byte, error) {
	if s.readsDB() {
		return s.getSettingDB(name)
	}
	return s.settingRaw(name)
}

// getSettingDB reads one setting from store_settings. A missing row
// answers (nil, nil), the same as a missing file.
func (s *Store) getSettingDB(name string) ([]byte, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	v, err := jobdb.GetSetting(ctx, pool, name)
	if err != nil {
		return nil, err
	}
	if v == "" {
		return nil, nil
	}
	return []byte(v), nil
}

// settingRaw reads one setting from its file only — the mode bootstrap
// needs it: Mode() resolves jobs_backend through this, never through
// getSetting, because getSetting routes to the database according to the
// mode and resolving the mode through it would recurse. In db mode the
// file mirror carries jobs_backend too (putSetting writes both), so the
// answer is the same either way.
func (s *Store) settingRaw(name string) ([]byte, error) {
	b, err := os.ReadFile(s.settingPath(name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return b, nil
}

// putSetting writes one setting (v is JSON-encoded), under settings/.lock.
func (s *Store) putSetting(name string, v any) error {
	return s.withSettingsLock(func() error {
		if err := writeJSON(s.settingPath(name), v); err != nil {
			return err
		}
		// Dual mode (card pgq-9): the database copy of the store's own
		// preferences follows the file. Logged, never returned.
		s.mirrorSetting(name)
		return nil
	})
}

// updateSetting is the read-modify-write seam: under settings/.lock it reads
// the setting's current bytes, hands them to fn, and writes fn's result (a
// typed value; nil answers "write nothing") — one lock across the whole
// cycle, so concurrent RMWs of one setting serialise instead of losing each
// other's updates.
func (s *Store) updateSetting(name string, fn func(current []byte) (any, error)) error {
	return s.withSettingsLock(func() error {
		cur, err := s.getSetting(name)
		if err != nil {
			return err
		}
		v, err := fn(cur)
		if err != nil {
			return err
		}
		if v == nil {
			return nil
		}
		if err := writeJSON(s.settingPath(name), v); err != nil {
			return err
		}
		// Dual mode (card pgq-9): mirror the written setting into
		// store_settings, as putSetting does. Logged, never returned.
		s.mirrorSetting(name)
		return nil
	})
}

// GetSetting returns a setting value as a string. A missing file returns
// "" and no error (the caller applies the default).
func (s *Store) GetSetting(name string) (string, error) {
	b, err := s.getSetting(name)
	if err != nil {
		return "", err
	}
	if b == nil {
		return "", nil
	}
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return "", fmt.Errorf("agentjob: setting %s: %w", name, err)
	}
	return v, nil
}

// SetSetting persists a setting value.
func (s *Store) SetSetting(name, value string) error {
	if err := os.MkdirAll(s.settingsDir(), 0o755); err != nil {
		return err
	}
	if err := writeJSON(s.settingPath(name), value); err != nil {
		return err
	}
	// Dual/db modes (card pgq-9): the database copy of the store's own
	// preferences follows the file. Logged, never returned.
	s.mirrorSetting(name)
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

// mirrorSetting copies one setting's file into store_settings (card
// pgq-9): in db modes the database copy of the store's own preferences
// follows the file. Logged, never returned — a mirrored setting is a
// convenience, the file is written first either way.
func (s *Store) mirrorSetting(name string) {
	if !s.wantsDB() {
		return
	}
	b, err := os.ReadFile(s.settingPath(name))
	if err != nil {
		s.dbError("-", "readsetting", err)
		return
	}
	pool, err := PoolFor(s)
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
