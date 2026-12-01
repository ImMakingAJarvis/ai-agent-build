// Package bridge is the core of the plane-bridge service (P4 of
// docs/work-board/PLAN.md). It receives Plane webhooks, verifies their
// HMAC-SHA256 signature, ignores events made by the Jarvis bot (so the
// bridge and the bot never loop), and logs every event it acts on.
//
// Board changes do not act on the board directly: an item "in a trigger
// state" becomes an agent job in the agentjob store, which the agent-run
// loop picks up. The two trigger states (per PLAN.md P4):
//
//   - plan_epic: a top-level card in Planning whose assignee maps to a
//     planner model (internal/planeassign). A card that already has a
//     delivered plan is re-planned instead. The older Backlog + plan:
//     label path still queues, so labeled cards keep working.
//   - run_task: a sub-item (has a parent) in the Ready state with no job
//     yet → an execution job. The executor is the assignee's model when
//     that assignee is a known user, otherwise the model: label.
//
// The bridge watches a set of projects (one Plane project per epic, per
// the board standard — see docs/work-board/NOTES.md): webhooks are
// workspace-wide, so the same check runs on every webhook for a watched
// project and as a catch-up sync over all watched projects on every
// start, so changes made while the bridge was down (webhook lost) are
// picked up on the next boot.
package bridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planeassign"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// Trigger names recorded in queued job specs.
const (
	TriggerPlan   = "plan_epic"
	TriggerReplan = "replan_epic"
	TriggerRun    = "run_task"
)

// The epic states the B5 approval/re-plan paths key on (same names the
// planeepic standard states use).
const (
	planReviewState = "Plan review"
	readyState      = "Ready"
	blockedState    = "Blocked"
)

// Config configures a Bridge.
type Config struct {
	Plane *plane.Client
	Store *agentjob.Store
	Log   *slog.Logger
	// Projects are the project IDs whose items are checked for triggers
	// (the board standard is one project per epic, so this is usually
	// more than one). Webhooks are workspace-wide, so events for other
	// projects are logged but never acted on.
	Projects []string
	// ProjectNames maps a project id to its identifier for human-readable
	// job titles (e.g. "T2I"); ids not present fall back to "plane".
	ProjectNames map[string]string
	// WebhookURL is the full URL Plane posts events to (must match the
	// registered webhook).
	WebhookURL string
	// SecretFile stores the webhook's HMAC secret (created with the
	// webhook, 0600). The API never re-reveals it on list/retrieve.
	SecretFile string
	// BotEmail is the Jarvis bot account (e.g. jarvis-bot2@nathan.homes);
	// events whose actor matches it are ignored.
	BotEmail string
	// BoardURL is the Plane base URL, recorded in job specs.
	BoardURL string
	// Workspace is the Plane workspace slug, recorded in job specs.
	Workspace string
	// EventsFile is an optional JSONL file that receives one line per
	// event the bridge acted on (not bot events, not bad signatures).
	EventsFile string
	// ModelsFile is the model registry (config/models.yaml) for the A4
	// fit check; empty disables the fit comment.
	ModelsFile string
	// FitSource reads the live free memory for the fit comment; nil
	// uses fit.Live (nvidia-smi + /proc/meminfo).
	FitSource fit.Source
	// PlanQueue publishes plan_epic jobs at the front of the background
	// queue (B1). Nil keeps the store-only path: the job still lands in
	// the store, which is the idempotency anchor either way.
	PlanQueue PlanQueuePublisher
	// LocationQueue routes run_task jobs to the location queue the
	// placement decision picked (C1). Nil means no broker at bridge
	// start: run entries settle to failed instead, so the next catch-up
	// re-triggers them once a publisher is back.
	LocationQueue LocationQueuePublisher
	// Present is the box location snapshot (placement.Detect, A5) for
	// the run_task placement decision; nil means every location is
	// present.
	Present map[placement.Location]bool
}

// LocationQueuePublisher routes a run_task job to the location queue its
// placement decision picked. The implementation is
// queue.LocationPublisher; tests use a fake.
type LocationQueuePublisher interface {
	PublishLocation(ctx context.Context, loc string, m queue.Message) error
}

// PlanQueuePublisher publishes a plan_epic job at the front of the
// background queue and reports how many jobs line up behind it. The
// implementation is queue.PlanPublisher; tests use a fake.
type PlanQueuePublisher interface {
	PublishPlan(ctx context.Context, m queue.Message) (int, error)
}

// Bridge verifies, logs and routes Plane webhooks and runs the trigger
// checks. It is safe for concurrent use.
type Bridge struct {
	cfg Config

	mu        sync.Mutex
	secretKey []byte            // loaded from cfg.SecretFile
	labels    map[string]string // label id → name
	states    map[string]string // state id → name
	members   map[string]string // workspace member id → email
	botMember string            // workspace member id of cfg.BotEmail (B5 comment filter)

	evMu   sync.Mutex
	events *os.File

	wg sync.WaitGroup // in-flight trigger checks
}

// New builds a Bridge. cfg.Plane, cfg.Store, cfg.Projects,
// cfg.WebhookURL and cfg.SecretFile are required.
func New(cfg Config) (*Bridge, error) {
	if cfg.Plane == nil {
		return nil, errors.New("bridge: Plane client is required")
	}
	if cfg.Store == nil {
		return nil, errors.New("bridge: job store is required")
	}
	if len(cfg.Projects) == 0 || cfg.WebhookURL == "" || cfg.SecretFile == "" {
		return nil, errors.New("bridge: Projects, WebhookURL and SecretFile are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	b := &Bridge{cfg: cfg}
	if cfg.EventsFile != "" {
		if err := os.MkdirAll(filepath.Dir(cfg.EventsFile), 0o755); err != nil {
			return nil, fmt.Errorf("bridge: events file dir: %w", err)
		}
		f, err := os.OpenFile(cfg.EventsFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, fmt.Errorf("bridge: opening events file: %w", err)
		}
		b.events = f
	}
	return b, nil
}

// Close flushes and closes the event log.
func (b *Bridge) Close() error {
	b.evMu.Lock()
	defer b.evMu.Unlock()
	if b.events != nil {
		return b.events.Close()
	}
	return nil
}

// --- webhook registration -----------------------------------------------------------

// EnsureWebhook makes sure the workspace has an active webhook pointing at
// cfg.WebhookURL subscribed to issue and issue_comment events, and that a
// usable HMAC secret is in cfg.SecretFile. It is idempotent:
//
//   - webhook exists + secret file present  → nothing happens
//   - webhook exists + secret file missing  → the secret is regenerated
//     (the API never re-reveals the old one) and stored
//   - webhook missing                        → it is created and the
//     returned secret is stored
func (b *Bridge) EnsureWebhook(ctx context.Context) error {
	ws, err := b.cfg.Plane.ListWebhooks(ctx)
	if err != nil {
		return fmt.Errorf("bridge: listing webhooks: %w", err)
	}
	var found *plane.Webhook
	for i := range ws {
		if ws[i].URL == b.cfg.WebhookURL {
			found = &ws[i]
			break
		}
	}
	if found == nil {
		w, err := b.cfg.Plane.CreateWebhook(ctx, b.cfg.WebhookURL, "issue", "issue_comment")
		if err != nil {
			return fmt.Errorf("bridge: creating webhook: %w", err)
		}
		if err := b.saveSecret(w.SecretKey); err != nil {
			return err
		}
		b.cfg.Log.Info("webhook registered", "url", b.cfg.WebhookURL, "id", w.ID)
		return nil
	}
	if sec, err := b.secret(); err == nil && len(sec) > 0 {
		return nil
	}
	// No stored secret: the API will not show us the existing one, so
	// rotate and store the fresh one.
	w, err := b.cfg.Plane.RegenerateWebhookSecret(ctx, found.ID)
	if err != nil {
		return fmt.Errorf("bridge: regenerating webhook secret: %w", err)
	}
	if err := b.saveSecret(w.SecretKey); err != nil {
		return err
	}
	b.cfg.Log.Warn("webhook secret was missing and has been regenerated", "id", found.ID)
	return nil
}

func (b *Bridge) saveSecret(secret string) error {
	if secret == "" {
		return errors.New("bridge: Plane returned no webhook secret")
	}
	if err := os.MkdirAll(filepath.Dir(b.cfg.SecretFile), 0o755); err != nil {
		return fmt.Errorf("bridge: secret dir: %w", err)
	}
	if err := os.WriteFile(b.cfg.SecretFile, []byte(secret+"\n"), 0o600); err != nil {
		return fmt.Errorf("bridge: writing secret file: %w", err)
	}
	b.mu.Lock()
	b.secretKey = []byte(strings.TrimSpace(secret))
	b.mu.Unlock()
	return nil
}

// secret returns the HMAC secret, loading it from cfg.SecretFile on first
// use.
func (b *Bridge) secret() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.secretKey) > 0 {
		return b.secretKey, nil
	}
	raw, err := os.ReadFile(b.cfg.SecretFile)
	if err != nil {
		return nil, fmt.Errorf("bridge: webhook secret not set: %w", err)
	}
	b.secretKey = []byte(strings.TrimSpace(string(raw)))
	return b.secretKey, nil
}

// --- webhook handling ----------------------------------------------------------------

// Payload is the Plane webhook body (see bgtasks/webhook_task.py in the
// Plane source: the HMAC in X-Plane-Signature covers exactly these bytes).
type Payload struct {
	Event         string    `json:"event"`
	Action        string    `json:"action"` // created, updated, deleted
	WebhookID     string    `json:"webhook_id"`
	WorkspaceID   string    `json:"workspace_id"`
	WorkspaceSlug string    `json:"workspace_slug"`
	Data          *Data     `json:"data"`
	Activity      *Activity `json:"activity"`
}

// Data is the serialized object the event is about. This Plane build sends
// full nested serializers in the webhook body — state and labels are
// objects and the project reference is "project", not bare ids (verified
// against a live delivery). On delete events Plane sends only the id.
type Data struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	ProjectID  string     `json:"project"`
	State      *StateRef  `json:"state"`
	Parent     string     `json:"parent"`
	Labels     []LabelRef `json:"labels"`
	SequenceID int        `json:"sequence_id"`
}

// StateRef is the state serializer embedded in a webhook data object.
type StateRef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"`
}

// LabelRef is a label serializer embedded in a webhook data object.
type LabelRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Activity describes what changed and who did it.
type Activity struct {
	Field *string `json:"field"`
	Actor *Actor  `json:"actor"`
}

// Actor is the user who made the change (UserLiteSerializer).
type Actor struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

// HandleWebhook is the http.Handler for the webhook endpoint. It verifies
// the signature before anything else, ignores bot events, logs the rest,
// and runs the trigger check for issue events in a watched project.
// It always answers quickly: the trigger check runs in the background.
func (b *Bridge) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := readBody(r, 1<<20)
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	sig := r.Header.Get("X-Plane-Signature")
	if !b.validSignature(body, sig) {
		b.cfg.Log.Warn("webhook rejected: bad signature",
			"delivery", r.Header.Get("X-Plane-Delivery"), "event", r.Header.Get("X-Plane-Event"))
		http.Error(w, "bad signature", http.StatusForbidden)
		return
	}
	var p Payload
	if err := json.Unmarshal(body, &p); err != nil {
		b.cfg.Log.Warn("webhook rejected: bad payload",
			"delivery", r.Header.Get("X-Plane-Delivery"), "err", err)
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	}
	if b.isBot(p) {
		b.cfg.Log.Info("webhook ignored (bot event)",
			"event", p.Event, "action", p.Action, "actor", p.actorEmail())
		w.WriteHeader(http.StatusOK)
		return
	}
	b.logEvent(&p)
	if p.Event == "issue" && p.Data != nil && b.isWatched(p.Data.ProjectID) {
		projectID := p.Data.ProjectID
		itemID := p.Data.ID
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		b.wg.Add(1)
		go func() {
			defer cancel()
			defer b.wg.Done()
			if n, err := b.CheckItem(ctx, projectID, itemID); err != nil {
				b.cfg.Log.Error("trigger check failed", "item", itemID, "err", err)
			} else if n > 0 {
				b.cfg.Log.Info("trigger check queued jobs", "item", itemID, "queued", n)
			}
		}()
	}
	w.WriteHeader(http.StatusOK)
}

// Wait blocks until in-flight trigger checks finish (for tests and
// shutdown).
func (b *Bridge) Wait() { b.wg.Wait() }

// isWatched reports whether projectID is one of the watched projects.
func (b *Bridge) isWatched(projectID string) bool {
	for _, id := range b.cfg.Projects {
		if id == projectID {
			return true
		}
	}
	return false
}

func readBody(r *http.Request, limit int64) ([]byte, error) {
	defer r.Body.Close()
	buf, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > limit {
		return nil, errors.New("body exceeds limit")
	}
	return buf, nil
}

// validSignature checks X-Plane-Signature: the hex HMAC-SHA256 of the raw
// body keyed with the webhook secret.
func (b *Bridge) validSignature(body []byte, sig string) bool {
	sec, err := b.secret()
	if err != nil || len(sec) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, sec)
	mac.Write(body)
	want := mac.Sum(nil)
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	return hmac.Equal(want, got)
}

// isBot reports whether the event's actor is the Jarvis bot account.
func (b *Bridge) isBot(p Payload) bool {
	if b.cfg.BotEmail == "" || p.Activity == nil || p.Activity.Actor == nil {
		return false
	}
	return strings.EqualFold(p.Activity.Actor.Email, b.cfg.BotEmail)
}

func (p *Payload) actorEmail() string {
	if p.Activity != nil && p.Activity.Actor != nil {
		return p.Activity.Actor.Email
	}
	return ""
}

// logEvent appends one JSONL line to the events file and logs it.
func (b *Bridge) logEvent(p *Payload) {
	line := map[string]any{
		"ts":        time.Now().UTC().Format(time.RFC3339),
		"event":     p.Event,
		"action":    p.Action,
		"actor":     p.actorEmail(),
		"delivery":  p.WebhookID,
		"workspace": p.WorkspaceSlug,
	}
	if p.Data != nil {
		line["item_id"] = p.Data.ID
		line["item_name"] = p.Data.Name
		line["project_id"] = p.Data.ProjectID
	}
	if p.Activity != nil && p.Activity.Field != nil {
		line["field"] = *p.Activity.Field
	}
	b.cfg.Log.Info("webhook event",
		"event", p.Event, "action", p.Action, "actor", p.actorEmail(),
		"item", p.itemName(), "field", p.fieldName())
	b.evMu.Lock()
	defer b.evMu.Unlock()
	if b.events == nil {
		return
	}
	raw, err := json.Marshal(line)
	if err != nil {
		return
	}
	if _, err := b.events.Write(append(raw, '\n')); err != nil {
		b.cfg.Log.Warn("writing events file failed", "err", err)
	}
}

func (p *Payload) itemName() string {
	if p.Data == nil {
		return ""
	}
	return p.Data.Name
}

func (p *Payload) fieldName() string {
	if p.Activity == nil || p.Activity.Field == nil {
		return ""
	}
	return *p.Activity.Field
}

// --- trigger checks -------------------------------------------------------------------

// CheckItem re-reads the item from the API and queues jobs for any trigger
// state it is in. It is idempotent: already-queued items queue nothing.
func (b *Bridge) CheckItem(ctx context.Context, projectID, itemID string) (int, error) {
	item, err := b.cfg.Plane.GetWorkItem(ctx, projectID, itemID)
	if err != nil {
		return 0, err
	}
	return b.evaluate(ctx, projectID, item)
}

// CatchUp runs the trigger check over every item in every watched project.
// It is called on every start; it returns how many jobs were queued.
func (b *Bridge) CatchUp(ctx context.Context) (int, error) {
	b.invalidateMeta() // fresh board metadata after downtime
	total, items := 0, 0
	for _, projectID := range b.cfg.Projects {
		projectItems, err := b.cfg.Plane.ListWorkItems(ctx, projectID)
		if err != nil {
			return 0, fmt.Errorf("bridge: listing work items: %w", err)
		}
		items += len(projectItems)
		for i := range projectItems {
			n, err := b.evaluate(ctx, projectID, &projectItems[i])
			if err != nil {
				b.cfg.Log.Warn("catch-up: item check failed", "item", projectItems[i].ID, "err", err)
				continue
			}
			total += n
		}
	}
	b.cfg.Log.Info("catch-up sync done", "projects", len(b.cfg.Projects),
		"items", items, "queued", total)
	return total, nil
}

// evaluate decides whether item (of projectID) is in a trigger state and
// queues the matching job(s).
func (b *Bridge) evaluate(ctx context.Context, projectID string, item *plane.WorkItem) (int, error) {
	names, err := b.labelNames(ctx, item)
	if err != nil {
		return 0, err
	}
	stateName, err := b.stateName(ctx, item)
	if err != nil {
		return 0, err
	}
	var queued int
	modelID := modelLabel(names)
	isEpic := hasLabel(names, "epic") && item.Parent == ""
	// Assignee + Planning is the plan trigger. The assignee names the
	// planner. A card that already carries a delivered plan is re-planned.
	if item.Parent == "" && strings.EqualFold(stateName, "Planning") {
		id := b.assigneeModel(ctx, item)
		if id == "" && modelID == "" {
			// Nothing names a planner: say so on the card instead of
			// skipping it on every catch-up without a trace.
			b.cfg.Log.Info("planning card not queued", "item", item.ID,
				"reason", "no assignee is a model bot", "assignees", len(item.Assignees))
			b.noteOnce(ctx, projectID, item, "bridge: not planning — no assignee is a model bot. "+
				"Assign the planner (e.g. "+planeassign.QwenEmail+") to start planning.")
		}
		if id != "" {
			if reason := b.plannerBlock(id); reason != "" {
				b.noteOnce(ctx, projectID, item, "bridge: not planning — "+reason)
			} else if strings.Contains(item.DescriptionHTML, plane.PlanPageMarker) {
				if b.enqueueReplan(ctx, projectID, item, id, names) {
					queued++
				}
			} else if b.enqueue(ctx, projectID, TriggerPlan, item, id, names) {
				queued++
			}
		}
	}
	if isEpic && modelID != "" && strings.EqualFold(stateName, "Backlog") {
		if b.enqueue(ctx, projectID, TriggerPlan, item, modelID, names) {
			queued++
		}
	}
	// B5, "Approval in Plane": an epic moved to Plan approved moves its
	// planned sub-items to Ready, and an epic with a delivered plan moved
	// back to Planning is re-planned with its comments as feedback.
	if isEpic {
		if strings.EqualFold(stateName, "Plan approved") {
			queued += b.approveSubItems(ctx, projectID, item)
		}
		if modelID != "" && strings.EqualFold(stateName, "Planning") &&
			strings.Contains(item.DescriptionHTML, plane.PlanPageMarker) {
			if b.enqueueReplan(ctx, projectID, item, modelID, names) {
				queued++
			}
		}
	}
	if item.Parent != "" && strings.EqualFold(stateName, "Ready") {
		if b.enqueueRun(ctx, projectID, item, names) {
			queued++
		}
	}
	return queued, nil
}

// modelLabel returns the model id from a plan:<id> label, or "".
func modelLabel(names []string) string {
	for _, n := range names {
		if strings.HasPrefix(n, "plan:") {
			return strings.TrimPrefix(n, "plan:")
		}
	}
	return ""
}

func hasLabel(names []string, want string) bool {
	for _, n := range names {
		if strings.EqualFold(n, want) {
			return true
		}
	}
	return false
}

// enqueue stores the job for this trigger+item, or reports it already
// exists. Job ids are deterministic (plane-<trigger>-<item id>), so
// redelivered webhooks and repeated catch-ups never duplicate.
//
// A planning job (B1) takes a second path on top of the store: it is
// published at the front of the background queue (PlanEpicPriority), it
// moves the epic to Planning, and it comments its queue position. The
// order is chosen so partial failures self-repair: if the store ingest
// fails, the next redelivery re-runs the whole unit (the duplicate queue
// message is harmless — the worker's ingest is idempotent), while the
// store write is the anchor that makes a redelivery a no-op.
func (b *Bridge) enqueue(ctx context.Context, projectID, trigger string, item *plane.WorkItem, modelID string, labelNames []string) bool {
	id := "plane-" + trigger + "-" + item.ID
	if existing, err := b.cfg.Store.Get(id); err == nil {
		// A job for this trigger+item already exists. For a plan that
		// failed, the card would sit in Planning for good with no sign
		// why, so log and note it.
		if trigger == TriggerPlan && existing.Status == agentjob.Failed {
			b.cfg.Log.Info("planning card not queued", "item", item.ID,
				"reason", "plan job already exists", "job", id, "status", existing.Status)
			b.noteOnce(ctx, projectID, item, "bridge: not planning — the plan job "+id+
				" failed. Run jarvis-jobs requeue "+id+" to plan again.")
		}
		return false
	}
	effort := ""
	if trigger == TriggerPlan {
		effort = effortLabel(labelNames)
	}
	spec := agentjob.Spec{
		ID:       id,
		Title:    b.title(projectID, trigger, item, modelID),
		Class:    agentjob.ClassBackground,
		Priority: 100, // front of the background band; conversation work still
		// runs first (it is a different system)
		Source:       "plane-bridge",
		CreatedAt:    time.Now().UTC(),
		Instructions: instructions(trigger, b.cfg, projectID, item, modelID, effort, labelNames, nil),
	}
	// Queue path (B1): the plan job jumps to the front of the background
	// queue itself, so the worker ingests it ahead of normal background
	// work. The publish failure is not fatal — the store ingest below is
	// the anchor and the agent-run loop reads from it (store-only mode).
	published, behind := false, 0
	if trigger == TriggerPlan && b.cfg.PlanQueue != nil {
		pos, err := b.cfg.PlanQueue.PublishPlan(ctx, queue.Message{
			ID:              id,
			Type:            queue.BackgroundQueue,
			Priority:        queue.PlanEpicPriority,
			Kind:            queue.KindAgent,
			Class:           spec.Class,
			Title:           spec.Title,
			Instructions:    spec.Instructions,
			ReasoningEffort: effort,
			Source:          "plane-bridge",
			CreatedAt:       spec.CreatedAt,
		})
		if err != nil {
			b.cfg.Log.Warn("plan job queue publish failed; store-only", "job", id, "err", err)
		} else {
			published, behind = true, pos
		}
	}
	if trigger == TriggerPlan {
		b.moveToPlanning(ctx, projectID, item)
	}
	added, err := b.cfg.Store.Ingest(spec)
	if err != nil {
		b.cfg.Log.Error("queuing job failed", "job", id, "err", err)
		return false
	}
	if added {
		b.cfg.Log.Info("queued job from trigger state", "job", id, "trigger", trigger,
			"item", item.ID, "name", item.Name, "model", modelID)
		if trigger == TriggerPlan {
			if published {
				b.postPositionComment(ctx, projectID, item, behind)
			}
			b.postFitComment(ctx, projectID, item, modelID)
		}
	}
	return added
}

// enqueueRun stores and publishes the run_task job for a Ready sub-item
// (C1). It differs from the generic enqueue in three ways:
//
//   - placement: the card's model:<id> label is resolved in the registry
//     and placement.Decide picks a box queue (a run:<loc> label pins
//     one). A card that cannot be placed (missing, unknown or disabled
//     model, no usable location, invalid override) is moved to Blocked
//     with a comment instead of queued — the runner would refuse it
//     anyway, and the Blocked state makes the problem visible on the
//     board.
//   - re-trigger: a finished store entry (done/failed/skipped) for a
//     Ready card is Refreshed and republished. The two paths that settle
//     an entry while the card is still Ready — a dep-waiting run (the
//     runner settles it skipped) and a publish failure (settled failed)
//     — emit no webhook for this card, so only the periodic catch-up
//     re-runs evaluate for it.
//   - the queue is the delivery mechanism: nothing else reads run_task
//     entries out of the store, so a missing publisher or a failed
//     publish settles the entry to failed — the next catch-up
//     re-triggers it (terminal entry + Ready card), which self-heals
//     once the broker or publisher is back.
func (b *Bridge) enqueueRun(ctx context.Context, projectID string, item *plane.WorkItem, labelNames []string) bool {
	id := "plane-" + TriggerRun + "-" + item.ID
	// The assignee is the model. Stamp it onto the job payload as a
	// model: label so the runner, which reads that label, places the
	// card even when the board itself has no model: tag.
	if modelID := b.assigneeModel(ctx, item); modelID != "" {
		labelNames = withModelLabel(labelNames, modelID)
	}
	// A card with no model: label (the plan chose no executor, or an
	// old card) takes the registry's default split executor — the owner
	// knob default_split_executor in config/models.yaml — so remaining
	// and future split work lands on it instead of Blocking.
	if labelValue(labelNames, placement.ModelPrefix) == "" {
		if def := b.defaultSplitExecutor(); def != "" {
			labelNames = withModelLabel(labelNames, def)
			b.cfg.Log.Info("run card uses the default split executor", "item", item.ID, "model", def)
		}
	}
	spec := agentjob.Spec{
		ID:           id,
		Title:        b.title(projectID, TriggerRun, item, ""),
		Class:        agentjob.ClassBackground,
		Priority:     100,
		Source:       "plane-bridge",
		CreatedAt:    time.Now().UTC(),
		Instructions: instructions(TriggerRun, b.cfg, projectID, item, "", "", labelNames, nil),
	}

	// An in-flight entry owns the card (the runner moves it to In
	// progress); any repeated trigger is a no-op.
	exists := false
	if existing, err := b.cfg.Store.Get(id); err == nil {
		exists = true
		if existing.Status != agentjob.Done &&
			existing.Status != agentjob.Failed && existing.Status != agentjob.Skipped {
			return false
		}
	}

	loc, reason := b.runPlacement(ctx, item, labelNames)
	if reason != "" {
		b.blockRunCard(ctx, projectID, item, reason)
		if _, err := b.cfg.Store.Ingest(spec); err != nil {
			b.cfg.Log.Error("settling blocked run job failed", "job", id, "err", err)
			return false
		}
		if err := b.cfg.Store.SetStatus(id, agentjob.State{
			Status:     agentjob.Done,
			Summary:    "blocked: " + reason,
			FinishedAt: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			b.cfg.Log.Error("settling blocked run job failed", "job", id, "err", err)
		}
		b.cfg.Log.Info("run card blocked by placement", "job", id, "item", item.ID, "reason", reason)
		return true
	}

	if exists {
		// Finished entry on a Ready card: re-trigger. Refresh resets
		// the status to ready (it enforces the terminal check itself)
		// before the republish below.
		if err := b.cfg.Store.Refresh(spec); err != nil {
			b.cfg.Log.Error("re-triggering finished run job failed", "job", id, "err", err)
			return false
		}
		b.cfg.Log.Info("re-triggered finished run job", "job", id, "item", item.ID)
	}
	if err := b.publishRunJob(ctx, item, spec, loc); err != nil {
		// The entry must exist (SetStatus has no anchor otherwise) and
		// must end terminal: a ready entry would read as in flight and
		// never be re-triggered. A crash between a successful publish
		// and the Ingest below self-heals through the runner, which
		// ingests a missing entry when it consumes the message.
		if _, ierr := b.cfg.Store.Ingest(spec); ierr != nil {
			b.cfg.Log.Error("queuing run job failed", "job", id, "err", ierr)
			return false
		}
		if serr := b.cfg.Store.SetStatus(id, agentjob.State{
			Status:     agentjob.Failed,
			Error:      "queue publish failed: " + err.Error(),
			FinishedAt: time.Now().UTC().Format(time.RFC3339),
		}); serr != nil {
			b.cfg.Log.Error("settling failed run job", "job", id, "err", serr)
		}
		b.cfg.Log.Error("run job queue publish failed; catch-up will re-trigger it", "job", id, "err", err)
		return false
	}
	if _, err := b.cfg.Store.Ingest(spec); err != nil {
		b.cfg.Log.Error("queuing run job failed", "job", id, "err", err)
		return false
	}
	b.cfg.Log.Info("queued run job", "job", id, "item", item.ID, "location", string(loc))
	return true
}

// runPlacement resolves the card's executor model (model:<id> label) and
// places it, returning the queue location and a block reason ("" =
// placeable). GPUPaused is deliberately false: a game-watchdog pause
// belongs to the queue lane — the streamwatcher pauses the consumer and
// the job waits there — not to the board card.
func (b *Bridge) runPlacement(ctx context.Context, item *plane.WorkItem, labelNames []string) (placement.Location, string) {
	modelID := labelValue(labelNames, placement.ModelPrefix)
	if modelID == "" {
		return "", "no model: label on the card and no default_split_executor in the registry"
	}
	regFile, err := registry.Load(b.cfg.ModelsFile)
	if err != nil {
		return "", fmt.Sprintf("model registry: %v", err)
	}
	var m *registry.Model
	for i := range regFile.Models {
		if regFile.Models[i].ID == modelID {
			m = &regFile.Models[i]
		}
	}
	if m == nil {
		return "", fmt.Sprintf("model %q is not in the registry", modelID)
	}
	if !m.Enabled {
		return "", fmt.Sprintf("model %q is disabled", modelID)
	}
	src := b.cfg.FitSource
	if src == nil {
		src = fit.Live{}
	}
	readings, err := src.Readings(ctx)
	if err != nil {
		return "", fmt.Sprintf("live memory readings: %v", err)
	}
	res := placement.Decide(*m, labelValue(labelNames, placement.RunPrefix), placement.State{
		FreeVRAMGB: readings.FreeVRAMGB,
		FreeRAMGB:  readings.FreeRAMGB,
		Present:    b.cfg.Present,
	})
	if res.Blocked {
		return "", res.Reason
	}
	return res.Location, ""
}

// defaultSplitExecutor returns the registry's default_split_executor id
// ("" if unset or the registry cannot be read — the card then Blocks as
// before, and the catch-up re-triggers it once the file is fixed).
func (b *Bridge) defaultSplitExecutor() string {
	f, err := registry.Load(b.cfg.ModelsFile)
	if err != nil {
		b.cfg.Log.Warn("reading default_split_executor failed", "err", err)
		return ""
	}
	return f.DefaultSplitExecutor
}

// publishRunJob delivers the run job to the location queue the placement
// decision picked. Cloud jobs have no cloud queue yet (C3): they are
// published to jobs.igpu as a wake lane — the lane is never paused by the
// game watchdog, and the runner re-decides placement at run time and
// leaves the card in Ready with a comment until C3 lands.
func (b *Bridge) publishRunJob(ctx context.Context, item *plane.WorkItem, spec agentjob.Spec, loc placement.Location) error {
	if b.cfg.LocationQueue == nil {
		return errors.New("no location queue publisher (broker down at bridge start)")
	}
	if loc == placement.Cloud {
		loc = placement.IGPU
	}
	// PublishLocation takes the location ("cpu") and maps it to the queue
	// itself; the lane name stays on the message — Type names the queue.
	lane, ok := queue.LocationQueueFor(string(loc))
	if !ok {
		return fmt.Errorf("location %q has no box queue", loc)
	}
	return b.cfg.LocationQueue.PublishLocation(ctx, string(loc), queue.Message{
		ID:           spec.ID,
		Type:         lane,
		Priority:     spec.Priority,
		Kind:         queue.KindAgent,
		Class:        spec.Class,
		Title:        spec.Title,
		Instructions: spec.Instructions,
		Source:       "plane-bridge",
		CreatedAt:    spec.CreatedAt,
	})
}

// blockRunCard moves a card that placement cannot place to Blocked with a
// comment (the bridge's own block path; the runner's says "taskrunner:").
// A card whose reason was already commented (a blocked card Nathan moved
// back to Ready without fixing it) gets no repeat comment on every
// catch-up.
func (b *Bridge) blockRunCard(ctx context.Context, projectID string, item *plane.WorkItem, reason string) {
	// The stored comment holds the escaped reason (Plane renders
	// comments as HTML), so the dedup needle must be escaped too.
	needle := "bridge: blocked — " + html.EscapeString(reason)
	dup := false
	comments, err := b.cfg.Plane.ListComments(ctx, projectID, item.ID)
	if err != nil {
		b.cfg.Log.Warn("block: listing comments failed", "item", item.ID, "err", err)
	} else {
		for _, c := range comments {
			if strings.Contains(c.CommentHTML, needle) {
				dup = true
				break
			}
		}
	}
	if !dup {
		msg := "<p>" + needle +
			" (fix the card's model:/run: labels or the model registry, then move it back to Ready)</p>"
		if _, err := b.cfg.Plane.AddComment(ctx, projectID, item.ID, msg); err != nil {
			b.cfg.Log.Warn("block comment failed", "item", item.ID, "err", err)
		}
	}
	blocked, err := b.cfg.Plane.StateByName(ctx, projectID, blockedState)
	if err != nil {
		b.cfg.Log.Warn("block: state lookup failed", "project", projectID, "err", err)
		return
	}
	if _, err := b.cfg.Plane.SetState(ctx, projectID, item.ID, blocked.ID); err != nil {
		b.cfg.Log.Warn("block: move to Blocked failed", "item", item.ID, "err", err)
	}
	b.cfg.Log.Info("run card blocked", "item", item.ID, "reason", reason)
}

// labelValue returns the label that starts with prefix, minus the prefix
// ("" if none).
func labelValue(names []string, prefix string) string {
	for _, n := range names {
		if v, ok := strings.CutPrefix(n, prefix); ok {
			return v
		}
	}
	return ""
}

// approveSubItems is the B5 approval: an epic moved to "Plan approved"
// moves its sub-items that are still in Plan review to Ready, and
// enqueues the run_task job for each of them (a Ready sub-item is a
// trigger state — without this the cards would sit there until the next
// catch-up). Cards in other states are left alone: Nathan may have
// blocked one, and one already in Ready or Done needs no move. The
// bridge ignores bot-actor events, so the moves cannot retrigger
// themselves. It returns how many run_task jobs were queued.
func (b *Bridge) approveSubItems(ctx context.Context, projectID string, epic *plane.WorkItem) int {
	review, err := b.cfg.Plane.StateByName(ctx, projectID, planReviewState)
	if err != nil {
		b.cfg.Log.Warn("approval: state lookup failed", "project", projectID, "err", err)
		return 0
	}
	ready, err := b.cfg.Plane.StateByName(ctx, projectID, readyState)
	if err != nil {
		b.cfg.Log.Warn("approval: state lookup failed", "project", projectID, "state", readyState, "err", err)
		return 0
	}
	items, err := b.cfg.Plane.ListWorkItems(ctx, projectID)
	if err != nil {
		b.cfg.Log.Warn("approval: listing sub-items failed", "project", projectID, "err", err)
		return 0
	}
	var queued int
	for i := range items {
		it := &items[i]
		if it.Parent != epic.ID || it.State != review.ID {
			continue
		}
		if _, err := b.cfg.Plane.SetState(ctx, projectID, it.ID, ready.ID); err != nil {
			b.cfg.Log.Warn("approval: move to Ready failed", "item", it.ID, "err", err)
			continue
		}
		b.cfg.Log.Info("approved sub-item moved to Ready", "item", it.ID, "name", it.Name)
		names, err := b.labelNames(ctx, it)
		if err != nil {
			b.cfg.Log.Warn("approval: label lookup failed", "item", it.ID, "err", err)
			continue
		}
		if b.enqueueRun(ctx, projectID, it, names) {
			queued++
		}
	}
	return queued
}

// enqueueReplan queues the B5 re-plan: an epic with a delivered plan (a
// plan-page: line in its description) that was moved back to Planning is
// planned again, with the epic's comments as feedback. The job id is
// deterministic per epic; a finished re-plan is refreshed in place
// (Store.Refresh) with the new comments, so a second round of feedback
// re-runs it, while a re-plan that is already in flight (ready/claimed/
// running/paused) makes a new trigger a no-op.
func (b *Bridge) enqueueReplan(ctx context.Context, projectID string, item *plane.WorkItem, modelID string, labelNames []string) bool {
	comments, err := b.replanComments(ctx, projectID, item.ID)
	if err != nil {
		b.cfg.Log.Warn("re-plan: listing epic comments failed", "item", item.ID, "err", err)
		return false
	}
	effort := effortLabel(labelNames)
	spec := agentjob.Spec{
		ID:           "plane-" + TriggerReplan + "-" + item.ID,
		Title:        b.title(projectID, TriggerReplan, item, modelID),
		Class:        agentjob.ClassBackground,
		Priority:     100, // front of the background band, as plan_epic
		Source:       "plane-bridge",
		CreatedAt:    time.Now().UTC(),
		Instructions: instructions(TriggerReplan, b.cfg, projectID, item, modelID, effort, labelNames, comments),
	}
	existing, err := b.cfg.Store.Get(spec.ID)
	var added bool
	switch {
	case err != nil:
		if added, err = b.cfg.Store.Ingest(spec); err != nil {
			b.cfg.Log.Error("queuing re-plan failed", "job", spec.ID, "err", err)
			return false
		}
	case existing.Status == agentjob.Done || existing.Status == agentjob.Failed || existing.Status == agentjob.Skipped:
		if err := b.cfg.Store.Refresh(spec); err != nil {
			b.cfg.Log.Error("refreshing re-plan failed", "job", spec.ID, "err", err)
			return false
		}
		added = true
	default:
		b.cfg.Log.Info("re-plan already in flight, skipping", "job", spec.ID, "status", existing.Status)
		return false
	}
	// Queue path, as plan_epic: the re-plan jumps to the front of the
	// background queue. A publish failure is not fatal — the store is the
	// anchor and the agent-run loop reads from it (store-only mode).
	if b.cfg.PlanQueue != nil {
		pos, err := b.cfg.PlanQueue.PublishPlan(ctx, queue.Message{
			ID:              spec.ID,
			Type:            queue.BackgroundQueue,
			Priority:        queue.PlanEpicPriority,
			Kind:            queue.KindAgent,
			Class:           spec.Class,
			Title:           spec.Title,
			Instructions:    spec.Instructions,
			ReasoningEffort: effort,
			Source:          "plane-bridge",
			CreatedAt:       spec.CreatedAt,
		})
		if err != nil {
			b.cfg.Log.Warn("re-plan queue publish failed; store-only", "job", spec.ID, "err", err)
		} else {
			b.postPositionComment(ctx, projectID, item, pos)
		}
	}
	b.cfg.Log.Info("queued job from trigger state", "job", spec.ID, "trigger", TriggerReplan,
		"item", item.ID, "name", item.Name, "model", modelID, "comments", len(comments))
	return added
}

// replanComments returns the epic's comments as plain text, oldest first,
// with the bot's own comments dropped — the bot's machine notes (queue
// position, fit verdict, "Plan ready") are not planning feedback. When
// the bot's member id cannot be resolved everything is kept: dropping
// human feedback is worse than carrying a line of machine noise.
func (b *Bridge) replanComments(ctx context.Context, projectID, itemID string) ([]string, error) {
	comments, err := b.cfg.Plane.ListComments(ctx, projectID, itemID)
	if err != nil {
		return nil, err
	}
	botID, _ := b.botMemberID(ctx) // "" = unresolvable: keep all
	out := make([]string, 0, len(comments))
	for _, c := range comments {
		if botID != "" && c.CreatedBy == botID {
			continue
		}
		if text := stripHTML(c.CommentHTML); text != "" {
			out = append(out, text)
		}
	}
	return out, nil
}

// botMemberID resolves cfg.BotEmail to the workspace member id — the
// comment serializer carries only the author's member id, not the email.
// The result is cached for the bridge's lifetime: membership rarely
// changes, and a miss just means bot comments ride along.
func (b *Bridge) botMemberID(ctx context.Context) (string, error) {
	b.mu.Lock()
	if b.botMember != "" {
		id := b.botMember
		b.mu.Unlock()
		return id, nil
	}
	b.mu.Unlock()
	if b.cfg.BotEmail == "" {
		return "", nil
	}
	members, err := b.cfg.Plane.ListWorkspaceMembers(ctx)
	if err != nil {
		return "", err
	}
	for i := range members {
		if strings.EqualFold(members[i].Email, b.cfg.BotEmail) {
			b.mu.Lock()
			b.botMember = members[i].ID
			b.mu.Unlock()
			return members[i].ID, nil
		}
	}
	return "", fmt.Errorf("bridge: bot %s is not a workspace member", b.cfg.BotEmail)
}

// effortLabel reads the planning effort from an effort:<v> label
// (low/medium/high per PLAN.md, default high). The value is stored
// verbatim — deliberately not run through queue.CanonicalEffort, which
// would rewrite "high" to "xhigh".
func effortLabel(names []string) string {
	for _, n := range names {
		if v, ok := strings.CutPrefix(n, "effort:"); ok {
			v = strings.ToLower(strings.TrimSpace(v))
			if v == queue.EffortLow || v == queue.EffortMedium || v == queue.EffortHigh {
				return v
			}
		}
	}
	return queue.EffortHigh
}

// moveToPlanning moves the epic to the Planning state once its planning
// job is queued (B1). The bridge ignores bot-actor events, so the state
// move cannot retrigger itself. A failure is logged and dropped: the job
// is on its way and the planning job updates the board as it progresses.
func (b *Bridge) moveToPlanning(ctx context.Context, projectID string, item *plane.WorkItem) {
	st, err := b.cfg.Plane.StateByName(ctx, projectID, "Planning")
	if err != nil {
		b.cfg.Log.Warn("planning state lookup failed", "project", projectID, "err", err)
		return
	}
	if _, err := b.cfg.Plane.SetState(ctx, projectID, item.ID, st.ID); err != nil {
		b.cfg.Log.Warn("move to Planning failed", "item", item.ID, "err", err)
		return
	}
	b.cfg.Log.Info("epic moved to Planning", "item", item.ID)
}

// postPositionComment posts the B1 queue-position comment on the epic
// whose planning job was just published to the front of the background
// queue. Like the fit comment, any failure is logged and dropped — a
// courtesy, never a gate.
func (b *Bridge) postPositionComment(ctx context.Context, projectID string, item *plane.WorkItem, behind int) {
	plural := "jobs"
	if behind == 1 {
		plural = "job"
	}
	html := fmt.Sprintf(
		"<p>Planning job queued at the front of the background queue — %d %s behind. "+
			"It starts as soon as the current background job finishes; conversation jobs still come first.</p>",
		behind, plural)
	if _, err := b.cfg.Plane.AddComment(ctx, projectID, item.ID, html); err != nil {
		b.cfg.Log.Warn("position comment failed", "item", item.ID, "err", err)
		return
	}
	b.cfg.Log.Info("position comment posted", "item", item.ID, "behind", behind)
}

// postFitComment posts the A4 VRAM/RAM fit verdict for modelID on the
// item whose planning job was just queued. Any problem (missing or
// unparseable models file, model unknown to the registry, unreadable
// memory, failed comment) is logged and dropped: the job is already
// queued and the comment is a courtesy, never a gate.
func (b *Bridge) postFitComment(ctx context.Context, projectID string, item *plane.WorkItem, modelID string) {
	if b.cfg.ModelsFile == "" {
		return
	}
	f, err := registry.Load(b.cfg.ModelsFile)
	if err != nil {
		b.cfg.Log.Warn("fit comment skipped: models file", "err", err)
		return
	}
	var m *registry.Model
	for i := range f.Models {
		if f.Models[i].ID == modelID {
			m = &f.Models[i]
			break
		}
	}
	if m == nil {
		b.cfg.Log.Warn("fit comment skipped: model not in registry", "model", modelID)
		return
	}
	src := b.cfg.FitSource
	if src == nil {
		src = fit.Live{}
	}
	r, err := src.Readings(ctx)
	if err != nil {
		b.cfg.Log.Warn("fit comment skipped: reading free memory", "err", err)
		return
	}
	o := fit.Decision(*m, r)
	if _, err := b.cfg.Plane.AddComment(ctx, projectID, item.ID, fit.Comment(*m, r, o)); err != nil {
		b.cfg.Log.Warn("fit comment failed", "item", item.ID, "err", err)
		return
	}
	b.cfg.Log.Info("fit comment posted", "item", item.ID, "model", modelID,
		"outcome", string(o), "free_vram_gb", r.FreeVRAMGB, "free_ram_gb", r.FreeRAMGB)
}

func (b *Bridge) title(projectID, trigger string, item *plane.WorkItem, modelID string) string {
	code := b.cfg.ProjectNames[projectID]
	if code == "" {
		code = "plane"
	}
	switch trigger {
	case TriggerPlan:
		return fmt.Sprintf("Plane: plan epic %s-%d (%s) with %s", code, item.SequenceID, item.Name, modelID)
	case TriggerReplan:
		return fmt.Sprintf("Plane: re-plan epic %s-%d (%s) with %s", code, item.SequenceID, item.Name, modelID)
	case TriggerRun:
		return fmt.Sprintf("Plane: run task %s-%d (%s)", code, item.SequenceID, item.Name)
	}
	return fmt.Sprintf("Plane: %s %s-%d (%s)", trigger, code, item.SequenceID, item.Name)
}

// instructions is the JSON body of the queued job — the contract later
// phases (B2, C1) consume. effort (low/medium/high) rides along with
// planning jobs; it defaults to high in the bridge, never empty. comments
// (re-plan feedback, B5) rides along with replan_epic jobs only.
func instructions(trigger string, cfg Config, projectID string, item *plane.WorkItem, modelID, effort string, labelNames, comments []string) string {
	body := map[string]any{
		"trigger": trigger,
		"board": map[string]string{
			"url":        cfg.BoardURL,
			"workspace":  cfg.Workspace,
			"project":    cfg.ProjectNames[projectID],
			"project_id": projectID,
		},
		"item": map[string]any{
			"id":          item.ID,
			"name":        item.Name,
			"description": stripHTML(item.DescriptionHTML),
			"sequence_id": item.SequenceID,
			"parent":      item.Parent,
			"state":       item.State,
			"labels":      labelNames,
		},
	}
	if trigger == TriggerPlan || trigger == TriggerReplan {
		if modelID != "" {
			body["model_id"] = modelID
		}
		body["effort"] = effort
		if trigger == TriggerReplan {
			body["comments"] = comments
		}
	}
	raw, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"trigger": %q, "item_id": %q}`, trigger, item.ID)
	}
	return string(raw)
}

// stripHTML reduces a Plane description (description_html) to plain text
// for the plan job's contract: tags dropped, common entities decoded. It
// is deliberately dependency-free — the description only needs to be
// readable by the planning model, not perfectly rendered.
func stripHTML(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	out := b.String()
	for _, ent := range []struct{ s, r string }{
		{"&nbsp;", " "},
		{"&lt;", "<"},
		{"&gt;", ">"},
		{"&quot;", `"`},
		{"&#39;", "'"},
		{"&amp;", "&"}, // last: "&amp;lt;" must become "&lt;", not "<"
	} {
		out = strings.ReplaceAll(out, ent.s, ent.r)
	}
	return strings.TrimSpace(out)
}

// --- board metadata (label/state name maps) -------------------------------------------

// labelNames returns the label names of item, using a project-wide cache
// that is refreshed when an item references an unknown label.
func (b *Bridge) labelNames(ctx context.Context, item *plane.WorkItem) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.labels == nil {
		if err := b.refreshLocked(ctx); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(item.Labels))
	missing := false
	for _, id := range item.Labels {
		if n, ok := b.labels[id]; ok {
			names = append(names, n)
		} else {
			missing = true
			break
		}
	}
	if missing {
		if err := b.refreshLocked(ctx); err != nil {
			return nil, err
		}
		names = make([]string, 0, len(item.Labels))
		for _, id := range item.Labels {
			if n, ok := b.labels[id]; ok {
				names = append(names, n)
			}
		}
	}
	return names, nil
}

// stateName returns the display name of the item's state.
func (b *Bridge) stateName(ctx context.Context, item *plane.WorkItem) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.states == nil {
		if err := b.refreshLocked(ctx); err != nil {
			return "", err
		}
	}
	if n, ok := b.states[item.State]; ok {
		return n, nil
	}
	// unknown state: refresh once (the project's states may have changed)
	if err := b.refreshLocked(ctx); err != nil {
		return "", err
	}
	if n, ok := b.states[item.State]; ok {
		return n, nil
	}
	return "", fmt.Errorf("bridge: unknown state id %q", item.State)
}

func (b *Bridge) invalidateMeta() {
	b.mu.Lock()
	b.labels = nil
	b.states = nil
	b.members = nil
	b.mu.Unlock()
}

// assigneeModel is the registry id for the card's first assignee that
// maps to a model, or "" when the card has no such assignee.
//
// Every assignee is checked, in order: a card assigned to Nathan and a
// model bot used to be skipped without a word when Nathan was listed
// first (BWT-1, 2026-11-20).
func (b *Bridge) assigneeModel(ctx context.Context, item *plane.WorkItem) string {
	for _, userID := range item.Assignees {
		email, err := b.memberEmail(ctx, userID)
		if err != nil {
			b.cfg.Log.Warn("assignee lookup failed", "item", item.ID, "err", err)
			return ""
		}
		if id, ok := planeassign.ModelForEmail(email); ok {
			return id
		}
	}
	return ""
}

// memberEmail resolves a workspace member id to an email, caching the
// member list on the bridge.
func (b *Bridge) memberEmail(ctx context.Context, userID string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.members == nil {
		members, err := b.cfg.Plane.ListWorkspaceMembers(ctx)
		if err != nil {
			return "", err
		}
		b.members = make(map[string]string, len(members))
		for _, m := range members {
			b.members[m.ID] = m.Email
		}
	}
	return b.members[userID], nil
}

// plannerBlock reports why modelID cannot plan, or "" when it can.
// An empty models file skips the check (tests and a bridge that has
// not been pointed at a registry).
func (b *Bridge) plannerBlock(modelID string) string {
	if strings.TrimSpace(b.cfg.ModelsFile) == "" {
		return ""
	}
	f, err := registry.Load(b.cfg.ModelsFile)
	if err != nil {
		return fmt.Sprintf("model registry: %v", err)
	}
	for i := range f.Models {
		m := &f.Models[i]
		if m.ID != modelID {
			continue
		}
		if !m.Enabled {
			return fmt.Sprintf("model %s is disabled", modelID)
		}
		for _, role := range m.Roles {
			if role == "planner" {
				return ""
			}
		}
		return fmt.Sprintf("model %s is not a planner", modelID)
	}
	return fmt.Sprintf("model %s is not in the registry", modelID)
}

// noteOnce posts text on the card unless a comment already contains it.
func (b *Bridge) noteOnce(ctx context.Context, projectID string, item *plane.WorkItem, text string) {
	comments, err := b.cfg.Plane.ListComments(ctx, projectID, item.ID)
	if err != nil {
		b.cfg.Log.Warn("note: listing comments failed", "item", item.ID, "err", err)
		return
	}
	for _, c := range comments {
		if strings.Contains(c.CommentHTML, text) {
			return
		}
	}
	if _, err := b.cfg.Plane.AddComment(ctx, projectID, item.ID, "<p>"+html.EscapeString(text)+"</p>"); err != nil {
		b.cfg.Log.Warn("note comment failed", "item", item.ID, "err", err)
	}
}

// withModelLabel returns names with a single model:<id> label for modelID.
func withModelLabel(names []string, modelID string) []string {
	out := make([]string, 0, len(names)+1)
	for _, n := range names {
		if strings.HasPrefix(n, placement.ModelPrefix) {
			continue
		}
		out = append(out, n)
	}
	return append(out, placement.ModelPrefix+modelID)
}

// refreshLocked reloads labels and states for every watched project.
// Label and state ids are globally unique, so the union map is safe.
// Callers hold mu; a client-side 429 backoff (30 s) inside the list
// calls briefly stalls sibling evaluations while the lock is held,
// which is acceptable — the alternative (trigger items missed in a
// throttle window) is worse.
func (b *Bridge) refreshLocked(ctx context.Context) error {
	b.labels = make(map[string]string)
	b.states = make(map[string]string)
	for _, projectID := range b.cfg.Projects {
		labels, err := b.cfg.Plane.ListLabels(ctx, projectID)
		if err != nil {
			return fmt.Errorf("bridge: listing labels: %w", err)
		}
		states, err := b.cfg.Plane.ListStates(ctx, projectID)
		if err != nil {
			return fmt.Errorf("bridge: listing states: %w", err)
		}
		for _, l := range labels {
			b.labels[l.ID] = l.Name
		}
		for _, s := range states {
			b.states[s.ID] = s.Name
		}
	}
	return nil
}
