package settingsui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// find returns the built-in section with id, failing the test when the
// card is gone.
func find(t *testing.T, id string) Section {
	t.Helper()
	for _, s := range All() {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no section %q in All()", id)
	return Section{}
}

// errSection is the errors card, the one the job's acceptance checks name.
func errSection(t *testing.T) Section { return find(t, "errors") }

func TestValidateAll(t *testing.T) {
	if err := Validate(All()); err != nil {
		t.Fatalf("Validate(All()) = %v, want nil", err)
	}
}

func TestAllOrder(t *testing.T) {
	want := []string{"plan-flow", "cloud-lane", "errors", "gpu-priority", "users"}
	got := []string{}
	for _, s := range All() {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, want) {
		t.Errorf("All() ids = %v, want %v", got, want)
	}
}

func TestValidateRejects(t *testing.T) {
	base := Section{ID: "plan-flow", Title: "Plan flow", Group: "Work",
		Keys: []string{"planner_effort"},
		Fields: []plugin.Field{{Key: "planner_effort", Type: plugin.TypeEnum,
			Options: []string{"off", "high"}}}}
	tests := []struct {
		name string
		sec  Section
		want string
	}{
		{"uppercase id", Section{ID: "Plan-Flow", Title: "x", Group: "Work"}, "not [a-z0-9-]+"},
		{"trailing dash", Section{ID: "plan-flow-", Title: "x", Group: "Work"}, "not [a-z0-9-]+"},
		{"empty id", Section{ID: "", Title: "x", Group: "Work"}, "not [a-z0-9-]+"},
		{"no title", Section{ID: "plan-flow", Group: "Work"}, "no title"},
		{"unknown group", Section{ID: "plan-flow", Title: "x", Group: "Nowhere"}, "unknown group"},
		{"unknown widget", Section{ID: "plan-flow", Title: "x", Group: "Work", Widget: "sparkline"}, "unknown widget"},
		{"bare link widget", Section{ID: "plan-flow", Title: "x", Group: "Work", Widget: "link:users"}, "not link:/path"},
		{"field key not in Keys", withExtraField(base), "does not list it in Keys"},
		{"key not [a-z0-9_]+", Section{ID: "plan-flow", Title: "x", Group: "Work", Keys: []string{"planner-effort"}}, "not [a-z0-9_]+"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate([]Section{tt.sec})
			if err == nil {
				t.Fatalf("Validate accepted %+v, want an error", tt.sec)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to mention %q", err, tt.want)
			}
		})
	}
}

// withExtraField adds a field whose key the section does not own.
func withExtraField(s Section) Section {
	s.Fields = append(slices.Clone(s.Fields),
		plugin.Field{Key: "error_fixer", Type: plugin.TypeString})
	return s
}

func TestValidateDuplicateID(t *testing.T) {
	sec := Section{ID: "errors", Title: "Error queue", Group: "Errors"}
	err := Validate([]Section{sec, sec})
	if err == nil || !strings.Contains(err.Error(), "duplicate section id") {
		t.Errorf("Validate = %v, want a duplicate id error", err)
	}
}

func TestValidateDuplicateFieldKey(t *testing.T) {
	sec := Section{ID: "errors", Title: "Errors", Group: "Errors",
		Keys:   []string{"error_fixer"},
		Fields: []plugin.Field{{Key: "error_fixer", Type: plugin.TypeString}, {Key: "error_fixer", Type: plugin.TypeString}}}
	err := Validate([]Section{sec})
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("Validate = %v, want a duplicate field key error", err)
	}
}

func TestValuesErrorsFromDefault(t *testing.T) {
	v, err := Values(errSection(t), settings.Default())
	if err != nil {
		t.Fatalf("Values: %v", err)
	}
	enabled, err := v.Bool("error_queue_enabled")
	if err != nil {
		t.Fatalf("error_queue_enabled: %v", err)
	}
	if !enabled {
		t.Errorf("error_queue_enabled = false, want the default true")
	}
	fixer, err := v.String("error_fixer")
	if err != nil {
		t.Fatalf("error_fixer: %v", err)
	}
	if fixer != settings.Default().ErrorFixer {
		t.Errorf("error_fixer = %q, want %q", fixer, settings.Default().ErrorFixer)
	}
	wait, err := v.Int("error_wait_minutes")
	if err != nil {
		t.Fatalf("error_wait_minutes: %v", err)
	}
	if wait != settings.Default().ErrorWaitMinutes {
		t.Errorf("error_wait_minutes = %d, want %d", wait, settings.Default().ErrorWaitMinutes)
	}
	if len(v) != 3 {
		t.Errorf("Values has %d keys (%v), want the section's three", len(v), v)
	}
}

func TestValuesPlanFlow(t *testing.T) {
	v, err := Values(find(t, "plan-flow"), settings.Default())
	if err != nil {
		t.Fatalf("Values: %v", err)
	}
	planner, err := v.String("default_planner")
	if err != nil || planner != settings.Default().DefaultPlanner {
		t.Errorf("default_planner = %q (%v), want %q", planner, err, settings.Default().DefaultPlanner)
	}
	tags, err := v.Strings("cloud_tags")
	if err != nil {
		t.Fatalf("cloud_tags: %v", err)
	}
	if !slices.Equal(tags, settings.Default().CloudTags) {
		t.Errorf("cloud_tags = %v, want %v", tags, settings.Default().CloudTags)
	}
	effort, err := v.String("planner_effort")
	if err != nil || effort != settings.Default().PlannerEffort {
		t.Errorf("planner_effort = %q (%v), want %q", effort, err, settings.Default().PlannerEffort)
	}
}

func TestValuesWidgetSectionIsEmpty(t *testing.T) {
	v, err := Values(find(t, "users"), settings.Default())
	if err != nil {
		t.Fatalf("Values: %v", err)
	}
	if len(v) != 0 {
		t.Errorf("Values of the link section = %v, want empty", v)
	}
}

func TestToKeysErrors(t *testing.T) {
	st := settings.Default()
	v, err := Values(errSection(t), st)
	if err != nil {
		t.Fatalf("Values: %v", err)
	}
	keys, err := ToKeys(errSection(t), v, nil)
	if err != nil {
		t.Fatalf("ToKeys: %v", err)
	}
	if len(keys) != 3 {
		t.Fatalf("ToKeys returned %d keys, want 3", len(keys))
	}
	var wait int
	if err := json.Unmarshal(keys["error_wait_minutes"], &wait); err != nil {
		t.Fatalf("error_wait_minutes is not a number: %s", keys["error_wait_minutes"])
	}
	if wait != st.ErrorWaitMinutes {
		t.Errorf("error_wait_minutes = %d, want %d", wait, st.ErrorWaitMinutes)
	}
	var enabled bool
	if err := json.Unmarshal(keys["error_queue_enabled"], &enabled); err != nil || !enabled {
		t.Errorf("error_queue_enabled = %s (%v), want true", keys["error_queue_enabled"], err)
	}
}

func TestToKeysWaitBelowMinimum(t *testing.T) {
	v := map[string]any{"error_queue_enabled": true, "error_fixer": "opus",
		"error_wait_minutes": float64(2)}
	keys, err := ToKeys(errSection(t), v, nil)
	if err == nil {
		t.Fatalf("ToKeys accepted %d, want an error (min %d)", 2, settings.MinErrorWaitMinutes)
	}
	if !strings.Contains(err.Error(), "below the minimum") {
		t.Errorf("error = %q, want it to mention the minimum", err)
	}
	if keys != nil {
		t.Errorf("ToKeys returned %v with the error, want nil", keys)
	}
}

func TestToKeysWaitAboveMaximum(t *testing.T) {
	v := map[string]any{"error_wait_minutes": float64(settings.MaxErrorWaitMinutes + 1)}
	if _, err := ToKeys(errSection(t), v, nil); err == nil {
		t.Error("ToKeys accepted a wait above the maximum, want an error")
	}
}

func TestToKeysModelRole(t *testing.T) {
	sec := find(t, "plan-flow")
	reg := &registry.File{Models: []registry.Model{
		{ID: "brain", DisplayName: "Brain", Enabled: true, Roles: []string{"planner", "executor"}},
		{ID: "helper", DisplayName: "Helper", Enabled: true, Roles: []string{"executor"}},
		{ID: "retired", DisplayName: "Retired", Enabled: false, Roles: []string{"planner"}},
	}}
	good := map[string]any{"default_planner": "brain", "default_executor": "helper"}
	if _, err := ToKeys(sec, good, reg); err != nil {
		t.Errorf("ToKeys with valid models: %v", err)
	}
	bad := map[string]any{"default_planner": "helper"} // executor role, field wants planner
	if _, err := ToKeys(sec, bad, reg); err == nil {
		t.Error("ToKeys accepted an executor model for a planner field, want an error")
	}
	off := map[string]any{"default_planner": "retired"}
	if _, err := ToKeys(sec, off, reg); err == nil {
		t.Error("ToKeys accepted a disabled model, want an error")
	}
	unknown := map[string]any{"default_planner": "nope"}
	if _, err := ToKeys(sec, unknown, reg); err == nil {
		t.Error("ToKeys accepted an unregistered model, want an error")
	}
}

func TestToKeysUnknownKey(t *testing.T) {
	v := map[string]any{"error_wait_minutes": float64(30), "surface_tension": 3}
	if _, err := ToKeys(errSection(t), v, nil); err == nil {
		t.Error("ToKeys accepted an undeclared key, want an error")
	}
}

func TestToKeysRefusesAKeyTheSectionDoesNotOwn(t *testing.T) {
	// Validate rejects this section at startup; the write path must not
	// depend on that having run.
	sec := Section{ID: "plan-flow", Title: "Plan flow", Group: "Work",
		Fields: []plugin.Field{{Key: "planner_effort", Type: plugin.TypeEnum, Options: []string{"off"}}}}
	if _, err := ToKeys(sec, map[string]any{"planner_effort": "off"}, nil); err == nil {
		t.Error("ToKeys wrote a key the section does not own, want an error")
	}
}

func TestToKeysEffortEnum(t *testing.T) {
	sec := find(t, "plan-flow")
	reg := &registry.File{}
	for _, e := range settings.Efforts {
		if _, err := ToKeys(sec, map[string]any{"planner_effort": e}, reg); err != nil {
			t.Errorf("ToKeys rejected the effort %q: %v", e, err)
		}
	}
	if _, err := ToKeys(sec, map[string]any{"planner_effort": "max"}, reg); err == nil {
		t.Error("ToKeys accepted an effort outside the enum, want an error")
	}
}

func TestToKeysCloudTags(t *testing.T) {
	sec := find(t, "plan-flow")
	keys, err := ToKeys(sec, map[string]any{"cloud_tags": []any{"benchmark", "self-test"}}, nil)
	if err != nil {
		t.Fatalf("ToKeys: %v", err)
	}
	var tags []string
	if err := json.Unmarshal(keys["cloud_tags"], &tags); err != nil {
		t.Fatalf("cloud_tags: %v", err)
	}
	if !slices.Equal(tags, []string{"benchmark", "self-test"}) {
		t.Errorf("cloud_tags = %v", tags)
	}
	if _, err := ToKeys(sec, map[string]any{"cloud_tags": "benchmark"}, nil); err == nil {
		t.Error("ToKeys accepted a string for a strings field, want an error")
	}
}