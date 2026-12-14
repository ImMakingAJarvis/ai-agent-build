package planworker

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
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

// Deliverer delivers a finished plan out of the plan pipeline
// (M9.2i, inverted by pf-5): each plan task is **ingested as an internal
// job first** (the store is the source of truth — deps, executor,
// acceptance check and all) and then published as one `task.submitted`
// loop event, which the outward listener (internal/planesync) turns into
// the board's sub-item. The Deliverer performs no direct Plane writes —
// no items, states, labels, pages or comments — Plane is an event-synced
// UI, not on the hot path.
//
// Ingest-first means a Plane outage delays the mirror, never the work:
// the job exists, and its deps and acceptance check are on it, before
// anything is said to the board.
type Deliverer struct {
	// Jobs stores the plan's task jobs (*agentjob.Store satisfies it).
	Jobs JobStore
	// Loop publishes the task.submitted events (queue.Conn satisfies it).
	Loop LoopPublisher
	// Registry is the loaded model registry: a task's executor model must
	// be an enabled executor for delivery to accept it.
	Registry *registry.File
	// Policy, when set, decides each task's executor: a task without a
	// cloud tag gets DefaultExecutor and a tagged one CloudExecutor,
	// whatever the model wrote. Nil leaves the model's choice as is.
	Policy *ExecutorPolicy
}

// JobStore is the slice of the job store the deliverer needs: it ingests
// each plan task as a job.
type JobStore interface {
	Ingest(sp agentjob.Spec) (bool, error)
}

// LoopPublisher is the slice of the queue connection the deliverer needs:
// it publishes loop events (loop.events).
type LoopPublisher interface {
	PublishLoopEvent(ctx context.Context, ev queue.LoopEvent) error
}

// TaskJobID is the internal job id of the n-th task (0-based) of a plan
// job: <plan job id>-t<n>. It is deterministic, so a re-delivered plan
// ingests the same jobs instead of a second copy.
func TaskJobID(planJobID string, n int) string {
	return fmt.Sprintf("%s-t%d", planJobID, n+1)
}

// Deliver ingests one job per task in res's plan for job's epic and
// publishes one task.submitted loop event per task, in plan order.
//
// Each job carries the task's title and instructions (what to build, its
// files, the acceptance check), its blocked-by list mapped to the sibling
// job ids, the executor the policy chose, and the epic record as its
// parent (job.EpicJob) — on the board path, where there is no epic
// record, the task's Plane item is parented to the epic item instead.
// Each event's payload is the card text the listener writes into the
// sub-item's description.
//
// Every task is validated against the registry before the first job is
// ingested, so a plan with an unusable executor delivers nothing; an
// ingest or publish failure mid-way returns an error with the tasks
// before it left behind (ingest is idempotent by job id and the listener
// skips a job that already has an item, so a retry is safe).
func (d *Deliverer) Deliver(ctx context.Context, job *Job, res *Result) error {
	if d.Jobs == nil {
		return fmt.Errorf("plan job %s: no job store", msgID(job))
	}
	if d.Loop == nil {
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
	planJobID := job.StoreID
	if planJobID == "" {
		// No store id (a hand-built job, or a worker older than pf-5):
		// the deterministic plan ref, the same id the echo guard used.
		planJobID = "plane-" + job.Trigger + "-" + job.Item.ID
	}
	byTaskID := make(map[string]string, len(tasks))
	for i := range tasks {
		byTaskID[tasks[i].ID] = TaskJobID(planJobID, i)
	}
	for i := range tasks {
		t := &tasks[i]
		jobID := TaskJobID(planJobID, i)
		sp := agentjob.Spec{
			ID:           jobID,
			Title:        t.Title,
			Source:       "plan",
			Class:        agentjob.ClassBuild,
			WantModel:    t.ExecutorModel,
			Capability:   t.Capability,
			Instructions: taskInstructions(*t),
		}
		if d := t.Dependencies; len(d) > 0 {
			for _, dep := range d {
				if depID, ok := byTaskID[dep]; ok {
					sp.DependsOn = append(sp.DependsOn, depID)
				} else {
					log.Printf("planworker: task %q is blocked by unknown task %q; dependency dropped", t.ID, dep)
				}
			}
		}
		if t.AcceptanceCheck != "" {
			sp.Acceptance = []string{t.AcceptanceCheck}
		}
		if job.EpicJob != "" {
			sp.ParentID = job.EpicJob
			sp.RootID = job.EpicJob
		}
		if _, err := d.Jobs.Ingest(sp); err != nil {
			return fmt.Errorf("ingest task %q as job %s: %w", t.ID, jobID, err)
		}
		payload, err := json.Marshal(queue.TaskPayload{
			Title:     t.Title,
			Summary:   taskDescriptionHTML(*t),
			ParentJob: job.EpicJob,
			Epic:      job.Item.ID,
		})
		if err != nil {
			return fmt.Errorf("encode payload for task %q: %w", t.ID, err)
		}
		ev := queue.NewLoopEvent(queue.EvTaskSubmitted, jobID)
		ev.Payload = payload
		if err := d.Loop.PublishLoopEvent(ctx, ev); err != nil {
			return fmt.Errorf("publish task.submitted for task %q: %w", t.ID, err)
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

// taskInstructions is the body of a task job: what the executor gets when
// the runner picks it up. It is the card text in plain form — the marker
// line, the work, the files, the deps and the acceptance check — so the
// job is self-contained even if the board never gets its item.
func taskInstructions(t Task) string {
	var b strings.Builder
	b.WriteString(planTaskMarker + t.ID + "\n\n")
	b.WriteString("What to build:\n" + strings.TrimSpace(t.Description) + "\n\n")
	if len(t.Files) > 0 {
		b.WriteString("Files: " + strings.Join(t.Files, ", ") + "\n\n")
	}
	if len(t.Dependencies) > 0 {
		b.WriteString("Blocked by: " + strings.Join(t.Dependencies, ", ") + "\n\n")
	}
	if t.Capability != "" {
		b.WriteString("Capability: " + t.Capability + "\n\n")
	}
	if t.AcceptanceCheck != "" {
		b.WriteString("Acceptance check: " + t.AcceptanceCheck + "\n\n")
	}
	b.WriteString("Size: " + t.Size + "\n")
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
