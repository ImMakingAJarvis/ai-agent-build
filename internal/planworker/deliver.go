package planworker

import (
	"context"
	"fmt"
	"html"
	"log"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// planTaskMarker is the plan-task: marker line a task's description
// starts with. The canonical constant stays in internal/plane
// (plane.PlanTaskMarker — the bridge's replan check matches on it); this
// package no longer imports internal/plane (M9.2i removed the board
// client from the Deliverer), but ParseTaskCard (card.go) still parses
// the marker back out of a card description, so the same string is kept
// here. The two must stay equal.
const planTaskMarker = "plan-task: "

// Deliverer delivers a finished plan out of the plan pipeline (M9.2i):
// each plan task goes out as one planetask create event
// (plane.plan.create on the events exchange) and the plane-sync listener
// (m9-2b onward) makes the board items. The Deliverer performs no direct
// Plane writes — no items, states, labels, pages or comments — Plane is
// an event-synced UI, not on the hot path.
type Deliverer struct {
	// Events publishes the plan tasks as planetask events.
	Events planetask.Publisher
	// Registry is the loaded model registry: a task's executor model must
	// be an enabled executor for delivery to accept it.
	Registry *registry.File
	// Policy, when set, decides each task's executor: a task without a
	// cloud tag gets DefaultExecutor and a tagged one CloudExecutor,
	// whatever the model wrote. Nil leaves the model's choice as is.
	Policy *ExecutorPolicy
}

// Deliver publishes one create event per task in res's plan for job's
// epic. Each event carries the plan's ref (the plan job's deterministic
// id, plane-<trigger>-<item>, the same stable job id the echo guard
// dedupes on), the epic's work-item id, the task's title, the task
// description HTML (the card text ParseTaskCard reads back) and the
// task's executor model.
//
// Every task is validated against the registry before the first event
// goes out, so a plan with an unusable executor publishes nothing; a
// publish failure mid-way returns an error with the tasks already
// published left on the event bus (the listener is idempotent per the
// plan ref and title, so a retry is safe).
func (d *Deliverer) Deliver(ctx context.Context, job *Job, res *Result) error {
	if d.Events == nil {
		return fmt.Errorf("plan job %s: no event publisher", msgID(job))
	}
	if len(res.Tasks.Tasks) == 0 {
		return fmt.Errorf("plan job %s: plan has no tasks to deliver", msgID(job))
	}
	tasks := append([]Task(nil), res.Tasks.Tasks...)
	for i := range tasks {
		t := &tasks[i]
		if d.Policy == nil || t.Capability != "" {
			continue
		}
		if want := d.Policy.Resolve(*t); want != t.ExecutorModel {
			log.Printf("planworker: task %q executor %q overridden to %q by policy", t.ID, t.ExecutorModel, want)
			t.ExecutorModel = want
		}
	}
	for _, t := range tasks {
		if !d.enabledExecutor(t.ExecutorModel) {
			return fmt.Errorf("task %q: executor model %s is not an enabled executor in the registry", t.ID, t.ExecutorModel)
		}
	}
	planID := "plane-" + job.Trigger + "-" + job.Item.ID
	epicID := job.Item.ID
	for _, t := range tasks {
		err := d.Events.PublishPlaneTask(ctx, planetask.Event{
			Action:      planetask.ActionCreate,
			PlanID:      planID,
			EpicID:      epicID,
			Title:       t.Title,
			Description: taskDescriptionHTML(t),
			Model:       t.ExecutorModel,
		})
		if err != nil {
			return fmt.Errorf("publish create event for task %q: %w", t.ID, err)
		}
	}
	return nil
}

// enabledExecutor reports whether id is an enabled model with the executor
// role in d.Registry.
func (d *Deliverer) enabledExecutor(id string) bool {
	if d.Registry == nil {
		return false
	}
	for i := range d.Registry.Models {
		m := d.Registry.Models[i]
		if m.ID != id || !m.Enabled {
			continue
		}
		for _, r := range m.Roles {
			if r == "executor" {
				return true
			}
		}
	}
	return false
}

// taskDescriptionHTML renders a task as its card's description: the
// plan-task: marker line first (what the listener's items and the re-plan
// flow find by), then the task content. ParseTaskCard (card.go) is the
// inverse of this.
func taskDescriptionHTML(t Task) string {
	var b strings.Builder
	b.WriteString("<p>" + planTaskMarker + t.ID + "</p>\n")
	b.WriteString("<p><strong>What to build:</strong> " + cardText(t.Description) + "</p>\n")
	if len(t.Files) > 0 {
		b.WriteString("<p><strong>Files:</strong> " + html.EscapeString(strings.Join(t.Files, ", ")) + "</p>\n")
	}
	if len(t.Dependencies) > 0 {
		b.WriteString("<p><strong>Blocked by:</strong> " + html.EscapeString(strings.Join(t.Dependencies, ", ")) + "</p>\n")
	}
	if t.Capability != "" {
		b.WriteString("<p><strong>Capability:</strong> " + html.EscapeString(t.Capability) + "</p>\n")
	}
	b.WriteString("<p><strong>Acceptance check:</strong> " + html.EscapeString(t.AcceptanceCheck) + "</p>\n")
	b.WriteString("<p><strong>Size:</strong> " + html.EscapeString(t.Size) + " &middot; <strong>Executor:</strong> " +
		html.EscapeString(placement.ModelLabel(t.ExecutorModel)) + "</p>")
	return b.String()
}

// cardText escapes a multi-line value for a card paragraph, keeping its
// line breaks as <br> (ParseTaskCard turns them back into newlines). The
// value is escaped first, so a literal "<br>" in it stays "&lt;br&gt;" and
// the round trip is exact.
func cardText(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n")
	return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>")
}

// markerValue returns the value of a "<marker><value>" occurrence in s,
// where value is a task id (schema: [a-z][a-z0-9-]*). It is HTML-agnostic:
// the markers are written as plain text inside <p> elements.
func markerValue(s, marker string) (string, bool) {
	i := strings.Index(s, marker)
	if i < 0 {
		return "", false
	}
	j := i + len(marker)
	for j < len(s) && isIDChar(s[j]) {
		j++
	}
	if j == i+len(marker) {
		return "", false
	}
	return s[i+len(marker) : j], true
}

func isIDChar(c byte) bool {
	return c == '-' || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

// msgID is a short job identifier for error messages.
func msgID(job *Job) string {
	if job.Item.ID != "" {
		return job.Item.ID
	}
	return job.Item.Name
}
