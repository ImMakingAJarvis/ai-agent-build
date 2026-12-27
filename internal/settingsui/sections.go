package settingsui

import (
	"slices"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// All returns the built-in sections in menu order. The labels, help text
// and summaries are the ones internal/dashboard/templates/settings.html
// carries today, so moving a field onto a section changes nothing about
// what Nathan reads.
//
// A section with a Widget has no Fields: the renderer draws the card and
// the save goes wherever that widget says (the cloud lane's worker count
// lives in the job store, the Users card is the Users page).
func All() []Section {
	return []Section{
		{
			ID:      "plan-flow",
			Title:   "Plan flow",
			Group:   "Work",
			Summary: "Which model plans, which executes tasks, which tags force the cloud executor, and how hard the planner thinks.",
			Fields: []plugin.Field{
				{
					Key:   "default_planner",
					Label: "Default planner",
					Help:  "The model a new plan upload assigns the planning round to.",
					Type:  plugin.TypeModel,
					Role:  "planner",
				},
				{
					Key:   "default_designer",
					Label: "Default designer",
					Help:  "The model that draws the web pages in a plan (layout, colours, spacing, type, HTML mock-up). Empty: the planner draws them itself.",
					Type:  plugin.TypeModel,
					Role:  "designer",
					// Empty = the planner draws its own pages.
					Optional: true,
				},
				{
					Key:   "default_executor",
					Label: "Default executor",
					Help:  "The model task cards run on, unless the executor policy says otherwise.",
					Type:  plugin.TypeModel,
					Role:  "executor",
				},
				{
					Key:   "cloud_executor",
					Label: "Cloud executor",
					Help: "Used when the executor policy says a task must not run on a local model " +
						"(benchmarks, timing, self-tests that cannot run while the model is busy).",
					Type: plugin.TypeModel,
					Role: "executor",
				},
				{
					Key:   "cloud_tags",
					Label: "Cloud tags",
					Help:  "Comma-separated task tags that force the cloud executor.",
					Type:  plugin.TypeStrings,
				},
				{
					Key:     "planner_effort",
					Label:   "Planner effort",
					Help:    "Reasoning effort for the planner's thinking budget.",
					Type:    plugin.TypeEnum,
					Options: slices.Clone(settings.Efforts),
				},
			},
			Keys: []string{
				"default_planner", "default_designer", "default_executor", "cloud_executor",
				"cloud_tags", "planner_effort",
			},
		},
		{
			ID:      "cloud-lane",
			Title:   "Cloud lane",
			Group:   "Work",
			Summary: "How many cloud workers run the cloud lane's parallel loops (1-6).",
			Widget:  "cloud-workers",
		},
		{
			ID:      "errors",
			Title:   "Error queue",
			Group:   "Errors",
			Summary: "The fixer a failed job is sent to, how long it waits for that fix, and the master switch.",
			Fields: []plugin.Field{
				{
					Key:   "error_queue_enabled",
					Label: "Error queue enabled",
					Help:  "Master switch. When off, failures go no fix job and no job waits for one.",
					Type:  plugin.TypeBool,
				},
				{
					Key:   "error_fixer",
					Label: "Error fixer",
					Help: "The model a failed job's fix runs on while the failed job waits (the error " +
						"queue). A registry model or a cloud driver.",
					Type: plugin.TypeString,
				},
				{
					Key:   "error_wait_minutes",
					Label: "Error wait minutes",
					Help:  "How long a failed job waits for its fix before it fails for real (5-1440 minutes).",
					Type:  plugin.TypeInt,
					Min:   settings.MinErrorWaitMinutes,
					Max:   settings.MaxErrorWaitMinutes,
				},
			},
			Keys: []string{"error_queue_enabled", "error_fixer", "error_wait_minutes"},
		},
		{
			ID:      "gpu-priority",
			Title:   "GPU priority",
			Group:   "Hardware",
			Summary: "Highest first; game stays first. Locked: once running, nothing below or equal may preempt it.",
			Widget:  "gpu-priority",
			Keys:    []string{"gpu_priority"},
		},
		{
			ID:      "users",
			Title:   "Users",
			Group:   "People",
			Summary: "Per-user priority and GPU preemption, on the Users page.",
			Widget:  "link:/users",
		},
	}
}