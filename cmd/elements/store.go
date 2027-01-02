package elements

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// StageState is the persistent state of one episode stage.
type StageState string

const (
	StagePending StageState = "pending"
	StageRunning StageState = "running"
	StageDone    StageState = "done"
	StageFailed  StageState = "failed"
)

// StageRecord describes the last attempt at a stage.
type StageRecord struct {
	State      StageState `json:"state"`
	Error      string     `json:"error,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Seconds    float64    `json:"seconds,omitempty"`
}

// State is the on-disk state of an episode.
type State struct {
	Slug      string                  `json:"slug"`
	Title     string                  `json:"title"`
	Topics    []string                `json:"topics,omitempty"`
	UpdatedAt time.Time               `json:"updated_at"`
	Stages    map[string]*StageRecord `json:"stages"`
}

// Episode is one episode directory and its loaded state.
type Episode struct {
	Slug, Dir string
	State     *State
}

var slugPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

// ElementsDir returns the root under which episode directories are stored.
func ElementsDir() string {
	if dir := os.Getenv("ELEMENTS_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".local", "share", "jarvis", "elements")
}

// OpenEpisode opens or creates an episode and ensures all stages have records.
func OpenEpisode(slug string) (*Episode, error) {
	if !slugPattern.MatchString(slug) {
		return nil, fmt.Errorf("invalid episode slug %q", slug)
	}

	dir := filepath.Join(ElementsDir(), slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create episode directory: %w", err)
	}
	e := &Episode{Slug: slug, Dir: dir}
	statePath := filepath.Join(dir, "state.json")
	data, err := os.ReadFile(statePath)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read episode state: %w", err)
	}

	if err == nil {
		e.State = &State{}
		if err := json.Unmarshal(data, e.State); err != nil {
			return nil, fmt.Errorf("decode episode state: %w", err)
		}
		if e.State.Stages == nil {
			e.State.Stages = make(map[string]*StageRecord)
		}
		changed := false
		if e.State.Slug == "" {
			e.State.Slug = slug
			changed = true
		}
		for _, name := range stageOrder {
			if rec := e.State.Stages[name]; rec == nil {
				e.State.Stages[name] = &StageRecord{State: StagePending}
				changed = true
			}
		}
		if changed {
			if err := e.Save(); err != nil {
				return nil, err
			}
		}
		return e, nil
	}

	e.State = &State{
		Slug:      slug,
		Title:     slug,
		UpdatedAt: time.Now(),
		Stages:    make(map[string]*StageRecord, len(stageOrder)),
	}
	for _, name := range stageOrder {
		e.State.Stages[name] = &StageRecord{State: StagePending}
	}
	if err := e.Save(); err != nil {
		return nil, err
	}
	return e, nil
}

// Save atomically replaces state.json with the episode's current state.
func (e *Episode) Save() error {
	if e == nil || e.State == nil {
		return fmt.Errorf("cannot save an episode without state")
	}
	if err := os.MkdirAll(e.Dir, 0o755); err != nil {
		return fmt.Errorf("create episode directory: %w", err)
	}
	e.State.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(e.State, "", "  ")
	if err != nil {
		return fmt.Errorf("encode episode state: %w", err)
	}
	tmp := filepath.Join(e.Dir, "state.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write temporary episode state: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(e.Dir, "state.json")); err != nil {
		return fmt.Errorf("replace episode state: %w", err)
	}
	return nil
}

// Path joins a path below the episode directory. Invalid parts panic because
// this convenience API cannot return an error.
func (e *Episode) Path(parts ...string) string {
	for _, part := range parts {
		if strings.Contains(part, "..") || strings.Contains(part, "/") {
			panic(fmt.Sprintf("invalid episode path part %q", part))
		}
	}
	all := append([]string{e.Dir}, parts...)
	return filepath.Join(all...)
}

// record returns a stage record, initialising missing state when necessary.
func (e *Episode) record(name string) *StageRecord {
	if e.State == nil {
		e.State = &State{
			Slug:      e.Slug,
			UpdatedAt: time.Now(),
			Stages:    make(map[string]*StageRecord),
		}
	}
	if e.State.Stages == nil {
		e.State.Stages = make(map[string]*StageRecord)
	}
	if rec := e.State.Stages[name]; rec != nil {
		return rec
	}
	rec := &StageRecord{State: StagePending}
	e.State.Stages[name] = rec
	return rec
}
