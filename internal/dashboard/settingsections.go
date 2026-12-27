package dashboard

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settingsui"
)

// sectionResponse is the JSON shape returned by GET /api/settings/sections
// and by a successful PUT.
type sectionResponse struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Group   string         `json:"group"`
	Summary string         `json:"summary"`
	Fields  []plugin.Field `json:"fields"`
	Values  plugin.Values  `json:"values"`
	Widget  string         `json:"widget,omitempty"`
}

// sectionsResponse is the top-level shape returned by GET /api/settings/sections.
type sectionsResponse struct {
	Groups   []string                       `json:"groups"`
	Sections []sectionResponse              `json:"sections"`
	Options  map[string][]map[string]string `json:"options"`
}

// putSectionRequest is the body of PUT /api/settings/sections/{id}.
type putSectionRequest struct {
	Values map[string]any `json:"values"`
}

// handleSettingsSectionsGet lists the core settings sections (uix-3).
// Plugin sections are not included here; the page gets them from /api/plugins.
func (s *Server) handleSettingsSectionsGet(w http.ResponseWriter, r *http.Request) {
	// Load the model registry for building dropdown options.
	reg, err := loadRegistry(s.modelsPath)
	if err != nil {
		http.Error(w, "model registry unavailable: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Load the current settings.
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Get all core sections.
	allSections := settingsui.All()

	// Build the sections list with their current values.
	sections := make([]sectionResponse, 0, len(allSections))
	if reg != nil {
		st = canonicalModels(reg, st)
	}
	for _, sec := range allSections {
		// Get the section's values from the stored settings.
		values, err := settingsui.Values(sec, st)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		sections = append(sections, sectionResponse{
			ID:      sec.ID,
			Title:   sec.Title,
			Group:   sec.Group,
			Summary: sec.Summary,
			Fields:  sec.Fields,
			Values:  values,
			Widget:  sec.Widget,
		})
	}

	// Build the options for model dropdowns.
	options := make(map[string][]map[string]string)
	options["planner"] = modelOptionsToMaps(roleOptions(reg, "planner", st.DefaultPlanner))
	options["designer"] = modelOptionsToMaps(roleOptions(reg, "designer", st.DefaultDesigner))
	options["executor"] = modelOptionsToMaps(roleOptions(reg, "executor", st.DefaultExecutor))
	options["cloud"] = modelOptionsToMaps(cloudExecutorOptions(reg, st.CloudExecutor))
	options["fixer"] = modelOptionsToMaps(fixerOptions(reg, st.ErrorFixer))

	resp := sectionsResponse{
		Groups:   settingsui.Groups,
		Sections: sections,
		Options:  options,
	}

	respondJSON(w, resp)
}

// handleSettingsSectionPut updates one section's values (uix-3).
func (s *Server) handleSettingsSectionPut(w http.ResponseWriter, r *http.Request) {
	sectionID := r.PathValue("id")

	// Find the section.
	allSections := settingsui.All()
	var found *settingsui.Section
	for i, sec := range allSections {
		if sec.ID == sectionID {
			found = &allSections[i]
			break
		}
	}
	if found == nil {
		http.Error(w, "section not found: "+sectionID, http.StatusNotFound)
		return
	}

	// A section with no Keys is a widget section that saves through its own API.
	if len(found.Keys) == 0 {
		http.Error(w, "section "+sectionID+" has no keys to update", http.StatusBadRequest)
		return
	}

	// Decode the request body.
	var req putSectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Load the model registry for validation.
	reg, err := loadRegistry(s.modelsPath)
	if err != nil {
		http.Error(w, "model registry unavailable: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Convert the values to settings keys, validating as we go.
	keys, err := settingsui.ToKeys(*found, req.Values, reg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Load the current settings and merge in the new keys.
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Merge the section's keys into the settings.
	merged, err := mergeSettingsKeys(st, keys)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Validate the merged settings.
	if err := merged.Validate(reg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Save the merged settings.
	if err := settings.Save(s.settingsPath, merged); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Return the updated section.
	values, err := settingsui.Values(*found, merged)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := sectionResponse{
		ID:      found.ID,
		Title:   found.Title,
		Group:   found.Group,
		Summary: found.Summary,
		Fields:  found.Fields,
		Values:  values,
		Widget:  found.Widget,
	}

	respondJSON(w, resp)
}

// mergeSettingsKeys merges a map of raw JSON keys into a Settings struct.
// This is a temporary implementation until settings.Patch is available (PR #524).
func mergeSettingsKeys(st settings.Settings, keys map[string]json.RawMessage) (settings.Settings, error) {
	// Convert the settings to a map, merge in the new keys, then convert back.
	data, err := json.Marshal(st)
	if err != nil {
		return st, err
	}

	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return st, err
	}

	// Merge the new keys.
	for k, v := range keys {
		var val any
		if err := json.Unmarshal(v, &val); err != nil {
			return st, err
		}
		m[k] = val
	}

	// Convert back to Settings.
	var out settings.Settings
	data, err = json.Marshal(m)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return st, err
	}

	return out, nil
}

// modelOptionsToMaps converts a slice of modelOption to a slice of maps for JSON.
func modelOptionsToMaps(opts []modelOption) []map[string]string {
	out := make([]map[string]string, 0, len(opts))
	for _, opt := range opts {
		out = append(out, map[string]string{
			"value": opt.Value,
			"label": opt.Label,
		})
	}
	return out
}

// loadRegistry is a helper to load the model registry, handling the common
// error case of a missing file gracefully.
func loadRegistry(path string) (*registry.File, error) {
	// Try to load the registry. If the file doesn't exist, return an empty registry.
	reg, err := registry.Load(path)
	if err != nil {
		if strings.Contains(err.Error(), "no such file") {
			return &registry.File{Models: []registry.Model{}}, nil
		}
		return nil, err
	}
	return reg, nil
}
