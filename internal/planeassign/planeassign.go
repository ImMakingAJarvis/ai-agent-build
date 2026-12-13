// Package planeassign maps Plane workspace members to registry model ids.
// The board picks a model by assignee, not by a plan: or model: label.
//
// The two identities the board cares about — who runs the local model and
// who plans an epic — are shared facts (config/facts.yaml, spec
// specs/facts.md), read here rather than spelled out: the brain model moved
// on 2026-12-08 and this package was one of the places that went stale.
package planeassign

import (
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

// fact reads one shared fact. A missing key (a FACTS_FILE without it) gives
// the empty string: the callers treat that as "no such member" rather than
// guessing an address.
func fact(key string) string {
	v, _ := facts.Default().Get(key)
	return v
}

// LocalEmail is the Plane user that runs the local model (fact
// executor.local_email). Planned tasks are assigned to this user and set
// Ready.
func LocalEmail() string { return fact("executor.local_email") }

// PlannerEmail is the Plane user that plans an epic unless someone picks
// another planner (fact planner.default_email; Nathan, 2026-12-12: planning
// goes to Opus). The settings page (pf-1/pf-3) makes the planner
// configurable; this is the default it falls back to.
func PlannerEmail() string { return fact("planner.default_email") }

// user is one Plane member and the registry model that member stands for.
type user struct {
	email   string
	modelID string
}

// users is the assignee map Nathan set up on the jarvis workspace. The two
// rows that name a shared fact take it from config/facts.yaml; the cloud
// models are not facts (they are opt-in, one per job), so they stay here.
// jarvis-big-brain is the future MoE planner; that registry entry stays
// disabled until the model is pulled, so assigning it does not run a job.
func assignees() []user {
	return []user{
		{LocalEmail(), fact("executor.local")},
		{"jarvis-big-brain@nathan.homes", "qwen3.8-flash-next"},
		{"fable-bot@nathan.homes", "claude-fable-5-1"},
		{"sonnet-bot@nathan.homes", "claude-sonnet-5-5"},
		{"haiku-bot@nathan.homes", "claude-haiku-5-5"},
		{PlannerEmail(), fact("planner.default")},
	}
}

// ModelForEmail returns the registry id for a Plane member email.
func ModelForEmail(email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, u := range assignees() {
		if u.email == email {
			return u.modelID, true
		}
	}
	return "", false
}

// EmailForModel returns the Plane member email for a registry model id
// (pf-3: the dashboard's plan-flow settings name the planner by registry
// id; the recipe needs the member to assign). Case- and space-insensitive;
// ok is false when the model has no Plane member.
func EmailForModel(modelID string) (string, bool) {
	modelID = strings.ToLower(strings.TrimSpace(modelID))
	for _, u := range assignees() {
		if u.modelID == modelID {
			return u.email, true
		}
	}
	return "", false
}
