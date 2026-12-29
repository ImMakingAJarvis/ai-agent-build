package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

func TestPlannerEntryRefusesPlanningWindow(t *testing.T) {
	reg := &registry.File{Models: []registry.Model{{
		ID:      "deepseek-v4.1-flash-1214-q2",
		Enabled: true,
		Roles:   []string{"planner", "executor"},
		Window:  registry.WindowPlanning,
	}}}

	_, err := plannerEntry(reg, "deepseek-v4.1-flash-1214-q2")
	if err == nil || !strings.Contains(err.Error(), "planning window") {
		t.Fatalf("plannerEntry err = %v, want a planning-window refusal", err)
	}
}

func TestPlannerEntryAllowsResidentPlanner(t *testing.T) {
	reg := &registry.File{Models: []registry.Model{{
		ID:      "mistral-5-nano",
		Enabled: true,
		Roles:   []string{"planner", "executor"},
	}}}

	m, err := plannerEntry(reg, "mistral-5-nano")
	if err != nil {
		t.Fatalf("plannerEntry: %v", err)
	}
	if m.ID != "mistral-5-nano" {
		t.Fatalf("model ID = %q", m.ID)
	}
}
