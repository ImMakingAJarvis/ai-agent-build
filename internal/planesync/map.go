package planesync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Map is the job-id to Plane-item-id mapping the listener keeps at
// MapPath (~/.local/share/jarvis/plane-sync/map.json in the design),
// plus the event ids applied per job (m9-2c fills Applied).
type Map struct {
	Items   map[string]string   `json:"items"`   // job id -> Plane work item id
	Applied map[string][]string `json:"applied"` // job id -> applied event ids

	// Projects is job id -> the Plane project identifier the item lives
	// in (pf-5). Almost every job is in the listener's default project;
	// an epic record is in the project its own mirror scaffolded, and
	// its lifecycle writes (state moves, comments) have to name that
	// project, not the default one. A job absent from the map is in the
	// default project.
	Projects map[string]string `json:"projects,omitempty"`
}

// LoadMap reads the map at path. A missing file is an empty map (first
// run); a file that exists but cannot be read or parsed is an error —
// silently starting empty would lose the mapping and risk a duplicate
// item for a re-published task.submitted.
func LoadMap(path string) (*Map, error) {
	m := &Map{Items: map[string]string{}, Applied: map[string][]string{}, Projects: map[string]string{}}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return nil, fmt.Errorf("planesync: read map %s: %w", path, err)
	}
	if err := json.Unmarshal(b, m); err != nil {
		return nil, fmt.Errorf("planesync: parse map %s: %w", path, err)
	}
	if m.Items == nil {
		m.Items = map[string]string{}
	}
	if m.Applied == nil {
		m.Applied = map[string][]string{}
	}
	if m.Projects == nil {
		m.Projects = map[string]string{}
	}
	return m, nil
}

// Get returns the Plane item id recorded for jobID.
func (m *Map) Get(jobID string) (string, bool) {
	id, ok := m.Items[jobID]
	return id, ok
}

// Set records itemID as the Plane item for jobID (in memory; Save
// persists it).
func (m *Map) Set(jobID, itemID string) {
	if m.Items == nil {
		m.Items = map[string]string{}
	}
	m.Items[jobID] = itemID
}

// SetProject records the Plane project identifier jobID's item lives in.
func (m *Map) SetProject(jobID, project string) {
	if project == "" {
		return
	}
	if m.Projects == nil {
		m.Projects = map[string]string{}
	}
	m.Projects[jobID] = project
}

// Project returns the Plane project recorded for jobID, and whether one
// was recorded at all (false = the default project).
func (m *Map) Project(jobID string) (string, bool) {
	p, ok := m.Projects[jobID]
	return p, ok
}

// AppliedContains reports whether eventID was already applied for jobID
// (the idempotency check card m9-2c uses to skip a redelivered event).
func (m *Map) AppliedContains(jobID, eventID string) bool {
	for _, id := range m.Applied[jobID] {
		if id == eventID {
			return true
		}
	}
	return false
}

// MarkApplied records eventID as applied for jobID (in memory; Save
// persists it). A duplicate id is ignored, so calling it twice does not
// grow the list.
func (m *Map) MarkApplied(jobID, eventID string) {
	if m.Applied == nil {
		m.Applied = map[string][]string{}
	}
	if m.AppliedContains(jobID, eventID) {
		return
	}
	m.Applied[jobID] = append(m.Applied[jobID], eventID)
}

// Save writes the map to path atomically: a temp file in the same
// directory, then rename, so a crash cannot leave a torn file. The
// directory is created 0700 and the file written 0600 — the map holds
// no secrets, but it is per-user state that nothing else should read.
func (m *Map) Save(path string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("planesync: encode map: %w", err)
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("planesync: create map dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".plane-sync-map-*")
	if err != nil {
		return fmt.Errorf("planesync: temp map: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename has moved it
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return fmt.Errorf("planesync: chmod temp map: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("planesync: write map: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("planesync: close map: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("planesync: rename map into place: %w", err)
	}
	return nil
}
