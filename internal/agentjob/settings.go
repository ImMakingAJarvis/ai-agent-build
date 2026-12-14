// Runtime settings for the job queue and dispatch lanes.
//
// Settings are simple key-value pairs persisted in <store-dir>/settings/
// as JSON files. The cloud lane reads cloud_workers to know how many
// parallel loops to run; the dashboard settings UI and the CLI
// (`jarvis-jobs workers`) write them.
package agentjob

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

// GetSetting returns a setting value as a string. A missing file returns
// "" and no error (the caller applies the default).
func (s *Store) GetSetting(name string) (string, error) {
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

// SetSetting persists a setting value.
func (s *Store) SetSetting(name, value string) error {
	if err := os.MkdirAll(s.settingsDir(), 0o755); err != nil {
		return err
	}
	return writeJSON(s.settingPath(name), value)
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
