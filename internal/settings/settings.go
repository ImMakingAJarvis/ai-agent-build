// Package settings holds the plan-flow defaults (pf-1 of the plan-flow
// upgrades plan, docs/work-board/plan-flow-upgrades.md): which model
// plans and tasks run on by default, which cloud executor the task
// policy falls back to when local is not allowed, which task tags force
// cloud, and the planner's reasoning effort.
//
// The store is one JSON file, <dataDir>/settings.json (the dashboard's
// data dir). The job store is the truth; Plane is never consulted for
// these defaults.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// Settings is the plan-flow defaults document.
type Settings struct {
	DefaultPlanner  string   `json:"default_planner"`  // registry id, role planner
	DefaultExecutor string   `json:"default_executor"` // registry id, role executor
	CloudExecutor   string   `json:"cloud_executor"`   // used when policy says not local
	CloudTags       []string `json:"cloud_tags"`       // e.g. ["benchmark","self-test","timing"]
	PlannerEffort   string   `json:"planner_effort"`   // off|low|medium|high

	// Error queue (eq-1, docs/plans errq): failed jobs go to a fixer
	// while the failed job waits, up to ErrorWaitMinutes.
	ErrorFixer        string `json:"error_fixer"`         // registry id or driver (opus, sonnet)
	ErrorWaitMinutes  int    `json:"error_wait_minutes"`  // 5-1440
	ErrorQueueEnabled bool   `json:"error_queue_enabled"` // master switch
}

// Error-queue wait bounds, in minutes.
const (
	MinErrorWaitMinutes = 5
	MaxErrorWaitMinutes = 1440
)

// Efforts are the accepted planner reasoning efforts.
var Efforts = []string{"off", "low", "medium", "high"}

// Default returns the defaults every fresh install starts from.
//
// The planner and the executor are shared facts (config/facts.yaml), read
// here rather than spelled out: since PR #400 (Nathan, 2026-12-12) planning
// defaults to Opus and the live local executor is Qwen4 on Strata, which
// carries the executor role only. The card text predates that decision and
// named qwen4 as planner+executor; the registry no longer accepts it (a
// default that fails Validate against the live registry is not a default).
// A fact that is not there leaves the field empty and Validate() says so.
func Default() Settings {
	f := facts.Default()
	planner, _ := f.Get("planner.default")
	executor, _ := f.Get("executor.local")
	return Settings{
		DefaultPlanner:  planner,
		DefaultExecutor: executor,
		CloudExecutor:   "claude-sonnet-5-5",
		CloudTags:       []string{"benchmark", "self-test", "timing"},
		PlannerEffort:   "high",

		// The error fixer defaults to the planner: whoever plans a card
		// fixes the errors its own flow produced (eq-1). The settings
		// file overrides it per install.
		ErrorFixer:        planner,
		ErrorWaitMinutes:  120,
		ErrorQueueEnabled: true,
	}
}

// Load reads the settings file at path. A missing file is not an error:
// it yields Default(). A file that exists but does not parse is an
// error — silently resetting to the defaults would hide a corruption.
// Keys absent from an otherwise valid file keep their Default() value,
// so the document can grow without a migration.
func Load(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("read settings %s: %w", path, err)
	}
	s := Default()
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("parse settings %s: %w", path, err)
	}
	return s, nil
}

// Save writes s to path atomically: a temp file in the same directory,
// then a rename. The parent directory is created if missing.
func Save(path string, s Settings) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create settings dir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp settings file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp settings file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("chmod temp settings file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp settings file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename settings file: %w", err)
	}
	return nil
}

// Validate checks the settings against the model registry: every id
// must exist, be enabled, and carry the role the field names. A nil or
// empty registry is an error — validating against nothing would accept
// anything.
func (s Settings) Validate(reg *registry.File) error {
	if reg == nil || len(reg.Models) == 0 {
		return fmt.Errorf("settings: no model registry to validate against")
	}
	for _, f := range []struct {
		field string
		id    string
		role  string
	}{
		{"default_planner", s.DefaultPlanner, "planner"},
		{"default_executor", s.DefaultExecutor, "executor"},
		{"cloud_executor", s.CloudExecutor, "executor"},
	} {
		if f.id == "" {
			return fmt.Errorf("settings: %s must be set", f.field)
		}
		if err := checkRole(reg, f.field, f.id, f.role); err != nil {
			return err
		}
	}
	if !slices.Contains(Efforts, s.PlannerEffort) {
		return fmt.Errorf("settings: planner_effort %q (want one of %s)",
			s.PlannerEffort, strings.Join(Efforts, ", "))
	}
	if s.ErrorWaitMinutes < MinErrorWaitMinutes || s.ErrorWaitMinutes > MaxErrorWaitMinutes {
		return fmt.Errorf("settings: error_wait_minutes %d (want %d-%d)",
			s.ErrorWaitMinutes, MinErrorWaitMinutes, MaxErrorWaitMinutes)
	}
	if s.ErrorFixer == "" {
		return fmt.Errorf("settings: error_fixer must be set")
	}
	return nil
}

// checkRole verifies that id names an enabled registry model with role.
func checkRole(reg *registry.File, field, id, role string) error {
	for _, m := range reg.Models {
		if m.ID != id {
			continue
		}
		if !m.Enabled {
			return fmt.Errorf("settings: %s %q is disabled in the registry", field, id)
		}
		if !slices.Contains(m.Roles, role) {
			return fmt.Errorf("settings: %s %q does not have the %s role (has %s)",
				field, id, role, strings.Join(m.Roles, ", "))
		}
		return nil
	}
	return fmt.Errorf("settings: %s %q is not a registry model id", field, id)
}
