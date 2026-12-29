package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

func TestPlannerEntryRefusesPlanningWindow(t *testing.T) {
	reg := &registry.File{Models: []registry.Model{{
		ID:      "test-planning-model",
		Enabled: true,
		Roles:   []string{"planner", "executor"},
		Window:  registry.WindowPlanning,
	}}}

	_, err := plannerEntry(reg, "test-planning-model")
	if err == nil || !strings.Contains(err.Error(), "planning window") {
		t.Fatalf("plannerEntry err = %v, want a planning-window refusal", err)
	}
}

func TestPlannerEntryAllowsResidentPlanner(t *testing.T) {
	reg := &registry.File{Models: []registry.Model{{
		ID:      "test-resident-model",
		Enabled: true,
		Roles:   []string{"planner", "executor"},
	}}}

	m, err := plannerEntry(reg, "test-resident-model")
	if err != nil {
		t.Fatalf("plannerEntry: %v", err)
	}
	if m.ID != "test-resident-model" {
		t.Fatalf("model ID = %q", m.ID)
	}
}
