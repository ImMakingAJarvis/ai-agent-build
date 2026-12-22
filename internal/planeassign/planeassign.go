// Package planeassign maps Plane workspace members to registry model ids.
// The board picks a model by assignee, not by a plan: or model: label.
package planeassign

import "strings"

// QwenEmail is the Plane user that runs the current local model
// (mistral-5-nano on Strata since 2026-12-22). Planned tasks are assigned
// to this user and set Ready.
const QwenEmail = "jarvis-bot2@nathan.homes"

// DefaultPlannerEmail is the Plane user that plans an epic unless someone
// picks another planner. It is the local model's member (Nathan,
// 2026-12-13: the default planning worker is local; it was Opus from
// 2026-12-12 to then). The settings page (pf-1/pf-3) makes this
// configurable — the email follows the registry id chosen there.
const DefaultPlannerEmail = QwenEmail

// user is one Plane member and the registry model that member stands for.
type user struct {
	email   string
	modelID string
}

// users is the assignee map Nathan set up on the jarvis workspace.
// jarvis-big-brain is the future MoE planner; that registry entry stays
// disabled until the model is pulled, so assigning it does not run a job.
var users = []user{
	{QwenEmail, "mistral-5-nano"},
	{QwenEmail, "qwen4-35b-a3b"}, // the old id, an alias of the brain (config/models.yaml)
	{"jarvis-big-brain@nathan.homes", "qwen3.8-flash-next"},
	{"fable-bot@nathan.homes", "claude-fable-5-1"},
	{"sonnet-bot@nathan.homes", "claude-sonnet-5-5"},
	{"haiku-bot@nathan.homes", "claude-haiku-5-5"},
	{"opus-bot@nathan.homes", "claude-opus-5-5"},
}

// ModelForEmail returns the registry id for a Plane member email.
func ModelForEmail(email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, u := range users {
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
	for _, u := range users {
		if u.modelID == modelID {
			return u.email, true
		}
	}
	return "", false
}
