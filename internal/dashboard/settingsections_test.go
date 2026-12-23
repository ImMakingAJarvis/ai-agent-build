package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// newSettingsSectionsServer creates a test server with a temporary settings
// file and a minimal model registry.
func newSettingsSectionsServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()

	// Create a minimal model registry with all required fields.
	registryPath := filepath.Join(dir, "models.yaml")
	registryData := `
models:
  - id: deepseek-v4.1-flash-1214-q2
    display_name: DeepSeek V4.1 Flash
    location: local
    engine: openai-compatible
    endpoint: http://localhost:11437/v1
    roles: [planner, designer]
    context_tokens: 65536
    vram_gb: 22
    ram_gb: 100
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: none
    window: planning
  - id: mistral-5-nano
    display_name: Mistral 5 Nano
    location: local
    engine: ollama
    endpoint: http://localhost:11434/v1
    roles: [planner, executor]
    context_tokens: 131072
    vram_gb: 20
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
  - id: claude-opus-5-5
    display_name: Claude Opus 5.5
    location: cloud
    engine: anthropic
    endpoint: https://api.anthropic.com
    roles: [planner]
    context_tokens: 200000
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 15
    enabled: true
    home_location: cloud
    fallback_location: none
  - id: claude-sonnet-5-5
    display_name: Claude Sonnet 5.5
    location: cloud
    engine: anthropic
    endpoint: https://api.anthropic.com
    roles: [executor]
    context_tokens: 200000
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 3
    enabled: true
    home_location: cloud
    fallback_location: none
`
	if err := os.WriteFile(registryPath, []byte(registryData), 0600); err != nil {
		t.Fatal(err)
	}

	// Create a settings file with defaults.
	settingsPath := filepath.Join(dir, "settings.json")
	st := settings.Default()
	if err := settings.Save(settingsPath, st); err != nil {
		t.Fatal(err)
	}

	s := &Server{
		settingsPath: settingsPath,
		modelsPath:   registryPath,
	}
	return s
}

// TestSettingsSectionsGet tests that GET /api/settings/sections returns
// the five core sections with their values.
func TestSettingsSectionsGet(t *testing.T) {
	s := newSettingsSectionsServer(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/settings/sections", nil)
	s.handleSettingsSectionsGet(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}

	var resp sectionsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// Check that we have the expected groups.
	if len(resp.Groups) != 5 {
		t.Errorf("expected 5 groups, got %d", len(resp.Groups))
	}

	// Check that we have the expected sections.
	// The core sections are: plan-flow, cloud-lane, errors, gpu-priority, users
	if len(resp.Sections) < 5 {
		t.Errorf("expected at least 5 sections, got %d", len(resp.Sections))
	}

	// Find the plan-flow section and check it has values.
	var planFlow *sectionResponse
	for i, sec := range resp.Sections {
		if sec.ID == "plan-flow" {
			planFlow = &resp.Sections[i]
			break
		}
	}
	if planFlow == nil {
		t.Fatal("plan-flow section not found")
	}

	// Check that it has the expected fields.
	if len(planFlow.Fields) != 6 {
		t.Errorf("expected 6 fields in plan-flow, got %d", len(planFlow.Fields))
	}

	// Check that it has values.
	if planFlow.Values == nil {
		t.Error("plan-flow section has no values")
	}

	// Check that the options are present.
	if resp.Options["planner"] == nil {
		t.Error("planner options missing")
	}
	if resp.Options["executor"] == nil {
		t.Error("executor options missing")
	}
}

// TestSettingsSectionPutErrors tests that PUT /api/settings/sections/errors
// updates the error section correctly.
func TestSettingsSectionPutErrors(t *testing.T) {
	s := newSettingsSectionsServer(t)

	// First, set planner_effort to a known value.
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	st.PlannerEffort = "medium"
	if err := settings.Save(s.settingsPath, st); err != nil {
		t.Fatal(err)
	}

	// Now update the errors section with error_wait_minutes=45.
	body := `{"values": {"error_wait_minutes": 45}}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/settings/sections/errors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "errors")
	s.handleSettingsSectionPut(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}

	// Check that the response is the errors section.
	var resp sectionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.ID != "errors" {
		t.Errorf("expected errors section, got %s", resp.ID)
	}

	// Check that error_wait_minutes was updated.
	if v, ok := resp.Values["error_wait_minutes"]; !ok || v.(float64) != 45 {
		t.Errorf("error_wait_minutes not updated: %v", resp.Values["error_wait_minutes"])
	}

	// Check that planner_effort was NOT changed (it's in a different section).
	st2, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if st2.PlannerEffort != "medium" {
		t.Errorf("planner_effort changed unexpectedly: %s", st2.PlannerEffort)
	}
}

// TestSettingsSectionPutInvalid tests that PUT with an invalid value
// returns 400.
func TestSettingsSectionPutInvalid(t *testing.T) {
	s := newSettingsSectionsServer(t)

	// Try to set error_wait_minutes to 2, which is below the minimum (5).
	body := `{"values": {"error_wait_minutes": 2}}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/settings/sections/errors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "errors")
	s.handleSettingsSectionPut(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

// TestSettingsSectionPutNotFound tests that PUT to an unknown section
// returns 404.
func TestSettingsSectionPutNotFound(t *testing.T) {
	s := newSettingsSectionsServer(t)

	body := `{"values": {"foo": "bar"}}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/settings/sections/nope", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "nope")
	s.handleSettingsSectionPut(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}