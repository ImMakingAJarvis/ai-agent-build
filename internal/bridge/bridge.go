// Package bridge is the core of the plane-bridge service (P4 of
// docs/work-board/PLAN.md). It receives Plane webhooks, verifies their
// HMAC-SHA256 signature, ignores events made by the Jarvis bot (so the
// bridge and the bot never loop), and logs every event it acts on.
//
// Board changes do not act on the board directly and never touch the job
// store: an item "in a trigger state" becomes one planetask event on the
// events exchange (internal/planetask, routing plane.<item>.<action>),
// which the runtime's planein consumer applies to the internal task
// (M9.2g / M9.2h). Plane is an event-synced UI, not the source of truth.
// The bridge's effects (M9.2g):
//
//   - create: a top-level card in Planning whose assignee maps to a
//     planner model (internal/planeassign), or an epic with a plan: label
//     in Backlog. A card that already carries a delivered plan is
//     re-planned instead (same event, the re-plan trigger).
//   - schedule: a sub-item (has a parent) in the Ready state. The
//     executor is the assignee's model when that assignee is a known
//     user, otherwise the model: label, otherwise the registry's
//     default_split_executor. A card placement cannot place is moved to
//     Blocked (UI) and publishes nothing.
//   - cancel: an item moved to Cancelled.
//   - update: a human comment on a watched item (the listener's own
//     "plane-sync: "-prefixed comments are the echo guard).
//
// The UI-side moves (Planning, Ready on approval, Blocked) and the
// courtesy comments (fit verdict, the block reason, the no-planner
// explanation) still happen here: they are board affordances, not work.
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

	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planeassign"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// Trigger names recorded in planetask events.
const (
	TriggerPlan   = "plan_epic"
	TriggerReplan = "replan_epic"
	TriggerRun    = "run_task"
)

// The epic states the approval/re-plan/cancel paths key on (same names the
// planeepic standard states use).
const (
	planReviewState = "Plan review"
	readyState      = "Ready"
	blockedState    = "Blocked"
	cancelledState  = "Cancelled"
)

// The echo-guard prefix on comment webhooks and re-plan comments is
// planetask.CommentPrefix (m9-2j): the listener (internal/planesync)
// posts its progress and summaries on Plane with that prefix, so a
// prefixed comment is the listener's own write and publishes nothing and
// rides into no re-plan.

// Config configures a Bridge.
type Config struct {
	Plane *plane.Client
	Log   *slog.Logger
	// Projects are the project IDs whose items are checked for triggers
	// (the board standard is one project per epic, so this is usually
	// more than one). Webhooks are workspace-wide, so events for other
	// projects are logged but never acted on.
	Projects []string
	// ProjectNames maps a project id to its identifier for human-readable
	// event titles (e.g. "T2I"); ids not present fall back to "plane".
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
	// BoardURL is the Plane base URL, recorded in event descriptions.
	BoardURL string
	// Workspace is the Plane workspace slug, recorded in event
	// descriptions.
	Workspace string
	// EventsFile is an optional JSONL file that receives one line per
	// event the bridge acted on (not bot events, not bad signatures).
	EventsFile string
	// ModelsFile is the model registry (config/models.yaml) for the A4
	// fit check and the run placement decision; empty disables the fit
	// comment.
	ModelsFile string
	// FitSource reads the live free memory for the fit comment; nil
	// uses fit.Live (nvidia-smi + /proc/meminfo).
	FitSource fit.Source
	// Planetask publishes every board effect as a planetask event
	// (required). The bridge holds no job-store writer and no job queue:
	// the runtime's planein consumer applies the events.
	Planetask planetask.Publisher
	// Present is the box location snapshot (placement.Detect, A5) for
	// the run placement decision; nil means every location is present.
	Present map[placement.Location]bool
	// MirrorMapPath is the job→item map the outward listener keeps
	// (internal/planesync, PLANE_SYNC_MAP). Webhooks for items in it are
	// the mirror's own writes and are skipped (pf-5, mirror.go). Empty
	// disables the map half of the guard; the description marker still
	// applies.
	MirrorMapPath string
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

	mirror *mirrorGuard // pf-5 loop guard (nil when disabled)

	evMu   sync.Mutex
	events *os.File

	wg sync.WaitGroup // in-flight trigger checks
}

// New builds a Bridge. cfg.Plane, cfg.Planetask, cfg.Projects,
// cfg.WebhookURL and cfg.SecretFile are required.
func New(cfg Config) (*Bridge, error) {
	if cfg.Plane == nil {
		return nil, errors.New("bridge: Plane client is required")
	}
	if cfg.Planetask == nil {
		return nil, errors.New("bridge: planetask publisher is required")
	}
	if len(cfg.Projects) == 0 || cfg.WebhookURL == "" || cfg.SecretFile == "" {
		return nil, errors.New("bridge: Projects, WebhookURL and SecretFile are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	b := &Bridge{cfg: cfg, mirror: newMirrorGuard(cfg.MirrorMapPath, cfg.Log)}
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
// On issue_comment events the object is the comment itself: ID names the
// comment, Issue the item it was posted on, Comment its HTML body.
type Data struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	ProjectID string     `json:"project"`
	State     *StateRef  `json:"state"`
	Parent    string     `json:"parent"`
	Labels    []LabelRef `json:"labels"`
	// Issue is the item an issue_comment event is about (the comment's
	// parent issue); empty on issue events.
	Issue string `json:"issue"`
	// Comment is the comment's HTML body (issue_comment events).
	Comment string `json:"comment"`
	// CommentHTML is the alternative body field name this Plane build
	// may use for the same comment.
	CommentHTML string `json:"comment_html"`
	SequenceID  int    `json:"sequence_id"`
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
				b.cfg.Log.Info("trigger check published events", "item", itemID, "events", n)
			}
		}()
	}
	if p.Event == "issue_comment" && p.Data != nil && b.isWatched(p.Data.ProjectID) {
		projectID := p.Data.ProjectID
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		b.wg.Add(1)
		go func() {
			defer cancel()
			defer b.wg.Done()
			if err := b.publishCommentUpdate(ctx, projectID, p.Data); err != nil {
				b.cfg.Log.Error("comment update publish failed", "item", p.Data.commentItemID(), "err", err)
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

// commentItemID is the item an issue_comment webhook is about: the
// comment's issue. (The payload's own id names the comment object.)
func (d *Data) commentItemID() string {
	if d == nil {
		return ""
	}
	if d.Issue != "" {
		return d.Issue
	}
	return d.ID
}

// commentText is the comment's plain text, whichever body field the
// delivery used.
func (d *Data) commentText() string {
	if d == nil {
		return ""
	}
	if d.Comment != "" {
		return d.Comment
	}
	return d.CommentHTML
}

// publishCommentUpdate turns a human comment on a watched item into one
// planetask update event carrying the comment text. The listener's own
// comments (the "plane-sync: " prefix) are the echo guard and publish
// nothing; bot-actor events never reach here (HandleWebhook drops them).
func (b *Bridge) publishCommentUpdate(ctx context.Context, projectID string, d *Data) error {
	itemID := d.commentItemID()
	if itemID == "" {
		b.cfg.Log.Warn("comment webhook has no issue reference; dropped")
		return nil
	}
	text := stripHTML(d.commentText())
	if strings.HasPrefix(text, planetask.CommentPrefix) {
		b.cfg.Log.Info("comment webhook skipped (plane-sync echo)", "item", itemID)
		return nil
	}
	err := b.cfg.Planetask.PublishPlaneTask(ctx, planetask.Event{
		Action:   planetask.ActionUpdate,
		ItemID:   itemID,
		Comments: []string{text},
	})
	if err != nil {
		return fmt.Errorf("publishing comment update: %w", err)
	}
	b.cfg.Log.Info("comment webhook published update", "item", itemID)
	return nil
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

// CheckItem re-reads the item from the API and publishes one planetask
// event per trigger state it is in. Every evaluation publishes: dedupe is
// the consumer's job (the stable plan reference plane-<trigger>-<item>
// rides on the create events), so redelivered webhooks and repeated
// catch-ups are safe.
func (b *Bridge) CheckItem(ctx context.Context, projectID, itemID string) (int, error) {
	item, err := b.cfg.Plane.GetWorkItem(ctx, projectID, itemID)
	if err != nil {
		return 0, err
	}
	return b.evaluate(ctx, projectID, item)
}

// CatchUp runs the trigger check over every item in every watched project.
// It is called on every start; it returns how many events were published.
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
		"items", items, "published", total)
	return total, nil
}

// evaluate decides whether item (of projectID) is in a trigger state and
// publishes the matching planetask event(s), returning how many.
func (b *Bridge) evaluate(ctx context.Context, projectID string, item *plane.WorkItem) (int, error) {
	// Loop guard (pf-5): an item the listener mirrored from an internal
	// job is the store's work, not the board's. Publishing a planetask
	// event for it would queue a second job for work already held.
	if why, ok := b.mirror.mirrored(item); ok {
		b.cfg.Log.Debug("item is a mirror of an internal job, not a trigger",
			"item", item.ID, "project", projectID, "signal", why)
		return 0, nil
	}
	names, err := b.labelNames(ctx, item)
	if err != nil {
		return 0, err
	}
	stateName, err := b.stateName(ctx, item)
	if err != nil {
		return 0, err
	}
	// Cancelled short-circuits everything: one cancel event, no other
	// effect.
	if strings.EqualFold(stateName, cancelledState) {
		if err := b.cfg.Planetask.PublishPlaneTask(ctx, planetask.Event{
			Action: planetask.ActionCancel,
			ItemID: item.ID,
		}); err != nil {
			return 0, fmt.Errorf("publishing cancel: %w", err)
		}
		b.cfg.Log.Info("cancelled item published cancel", "item", item.ID)
		return 1, nil
	}
	var published int
	modelID := modelLabel(names)
	isEpic := hasLabel(names, "epic") && item.Parent == ""
	// Assignee + Planning is the plan trigger. The assignee names the
	// planner. A card that already carries a delivered plan is re-planned.
	if item.Parent == "" && strings.EqualFold(stateName, "Planning") {
		id := b.assigneeModel(ctx, item)
		if id == "" && modelID == "" {
			// Nothing names a planner: say so on the card instead of
			// skipping it on every catch-up without a trace.
			b.cfg.Log.Info("planning card has no planner", "item", item.ID,
				"reason", "no assignee is a model bot", "assignees", len(item.Assignees))
			b.noteOnce(ctx, projectID, item, "bridge: not planning — no assignee is a model bot. "+
				"Assign the planner (e.g. "+planeassign.DefaultPlannerEmail+") to start planning.")
		}
		if id != "" {
			if reason := b.plannerBlock(id); reason != "" {
				b.noteOnce(ctx, projectID, item, "bridge: not planning — "+reason)
			} else if strings.Contains(item.DescriptionHTML, plane.PlanPageMarker) {
				if b.publishReplan(ctx, projectID, item, id, names) {
					published++
				}
			} else if b.publishCreate(ctx, projectID, TriggerPlan, item, id, names) {
				published++
			}
		}
	}
	if isEpic && modelID != "" && strings.EqualFold(stateName, "Backlog") {
		if b.publishCreate(ctx, projectID, TriggerPlan, item, modelID, names) {
			published++
		}
	}
	// B5, "Approval in Plane": an epic moved to Plan approved moves its
	// planned sub-items to Ready, and an epic with a delivered plan moved
	// back to Planning is re-planned with its comments as feedback.
	if isEpic {
		if strings.EqualFold(stateName, "Plan approved") {
			published += b.approveSubItems(ctx, projectID, item)
		}
		if modelID != "" && strings.EqualFold(stateName, "Planning") &&
			strings.Contains(item.DescriptionHTML, plane.PlanPageMarker) {
			if b.publishReplan(ctx, projectID, item, modelID, names) {
				published++
			}
		}
	}
	if item.Parent != "" && strings.EqualFold(stateName, "Ready") {
		if b.publishSchedule(ctx, projectID, item, names) {
			published++
		}
	}
	return published, nil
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

// publishCreate publishes the plan event for a card in a plan trigger
// state: a top-level card in Planning with a planner, or an epic with a
// plan: label in Backlog.
//
// The event's PlanID is the stable dedupe reference
// plane-<trigger>-<item id> — every evaluation publishes, and the
// consumer's dedupe is what makes redelivered webhooks and repeated
// catch-ups a no-op. The board side effects stay here (they are
// affordances, not work): the card moves to Planning, and the fit verdict
// is posted as a courtesy comment.
func (b *Bridge) publishCreate(ctx context.Context, projectID, trigger string, item *plane.WorkItem, modelID string, labelNames []string) bool {
	effort := ""
	if trigger == TriggerPlan {
		effort = effortLabel(labelNames)
	}
	err := b.cfg.Planetask.PublishPlaneTask(ctx, planetask.Event{
		Action:      planetask.ActionCreate,
		ItemID:      item.ID,
		PlanID:      "plane-" + trigger + "-" + item.ID,
		EpicID:      item.ID,
		Title:       b.title(projectID, trigger, item, modelID),
		Description: instructions(trigger, b.cfg, projectID, item, modelID, effort, labelNames, nil),
		Model:       modelID,
	})
	if err != nil {
		b.cfg.Log.Error("plan event publish failed; catch-up republishes", "item", item.ID, "err", err)
		return false
	}
	b.cfg.Log.Info("published plan create event", "plan", "plane-"+trigger+"-"+item.ID,
		"item", item.ID, "name", item.Name, "model", modelID)
	if trigger == TriggerPlan {
		b.moveToPlanning(ctx, projectID, item)
		b.postFitComment(ctx, projectID, item, modelID)
	}
	return true
}

// publishSchedule publishes the schedule event for a Ready sub-item
// (C1). The executor is the assignee's model when that assignee is a
// known user, otherwise the card's model:<id> label, otherwise the
// registry's default_split_executor (config/models.yaml) — the same
// resolution chain the runner applies at run time.
//
// Placement still gates the publish: a card that cannot be placed
// (missing, unknown or disabled model, no usable location, invalid
// override) is moved to Blocked with a comment and publishes nothing —
// the runtime would refuse it anyway, and the Blocked state makes the
// problem visible on the board. The placement decision itself
// (runPlacement) no longer writes to the job store; nothing here does.
func (b *Bridge) publishSchedule(ctx context.Context, projectID string, item *plane.WorkItem, labelNames []string) bool {
	// The assignee is the model. Stamp it onto the event as a model:
	// label so the placement check below, and the runtime reading the
	// event, see the assignee's executor even when the board itself has
	// no model: tag.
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
	if _, reason := b.runPlacement(ctx, item, labelNames); reason != "" {
		b.blockRunCard(ctx, projectID, item, reason)
		b.cfg.Log.Info("run card blocked by placement; nothing published", "item", item.ID, "reason", reason)
		return false
	}
	modelID := labelValue(labelNames, placement.ModelPrefix)
	err := b.cfg.Planetask.PublishPlaneTask(ctx, planetask.Event{
		Action:      planetask.ActionSchedule,
		ItemID:      item.ID,
		Title:       b.title(projectID, TriggerRun, item, ""),
		Description: instructions(TriggerRun, b.cfg, projectID, item, "", "", labelNames, nil),
		Model:       modelID,
	})
	if err != nil {
		b.cfg.Log.Error("schedule event publish failed; catch-up republishes", "item", item.ID, "err", err)
		return false
	}
	b.cfg.Log.Info("published schedule event", "item", item.ID, "model", modelID)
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
// moves its sub-items that are still in Plan review to Ready, then
// publishes the schedule event for each of them (a Ready sub-item is a
// trigger state — without this the cards would sit there until the next
// catch-up). Cards in other states are left alone: Nathan may have
// blocked one, and one already in Ready or Done needs no move. The
// bridge ignores bot-actor events, so the moves cannot retrigger
// themselves. It returns how many schedule events were published.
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
	var published int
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
		if b.publishSchedule(ctx, projectID, it, names) {
			published++
		}
	}
	return published
}

// publishReplan publishes the B5 re-plan: an epic with a delivered plan
// (a plan-page: line in its description) that was moved back to Planning
// is planned again, with the epic's comments as feedback. The event is a
// create whose PlanID is the stable reference plane-replan_epic-<item>,
// so the consumer's dedupe decides whether a repeat evaluation is a no-op
// — the bridge itself publishes on every trigger. The card is already in
// Planning (that is the trigger), so no state move happens here.
func (b *Bridge) publishReplan(ctx context.Context, projectID string, item *plane.WorkItem, modelID string, labelNames []string) bool {
	comments, err := b.replanComments(ctx, projectID, item.ID)
	if err != nil {
		b.cfg.Log.Warn("re-plan: listing epic comments failed", "item", item.ID, "err", err)
		return false
	}
	effort := effortLabel(labelNames)
	err = b.cfg.Planetask.PublishPlaneTask(ctx, planetask.Event{
		Action:      planetask.ActionCreate,
		ItemID:      item.ID,
		PlanID:      "plane-" + TriggerReplan + "-" + item.ID,
		EpicID:      item.ID,
		Title:       b.title(projectID, TriggerReplan, item, modelID),
		Description: instructions(TriggerReplan, b.cfg, projectID, item, modelID, effort, labelNames, comments),
		Model:       modelID,
	})
	if err != nil {
		b.cfg.Log.Error("re-plan event publish failed; catch-up republishes", "item", item.ID, "err", err)
		return false
	}
	b.cfg.Log.Info("published re-plan create event", "plan", "plane-"+TriggerReplan+"-"+item.ID,
		"item", item.ID, "name", item.Name, "model", modelID, "comments", len(comments))
	return true
}

// replanComments returns the epic's comments as plain text, oldest first,
// with the bot's own comments and the listener's prefixed comments
// (planetask.CommentPrefix, m9-2j) dropped — the bot's machine notes
// (queue position, fit verdict, "Plan ready") and the listener's progress
// lines are not planning feedback. When the bot's member id cannot be
// resolved the prefix filter still applies: dropping human feedback is
// worse than carrying a line of machine noise, but the listener's own
// writes must never ride back into a re-plan.
func (b *Bridge) replanComments(ctx context.Context, projectID, itemID string) ([]string, error) {
	comments, err := b.cfg.Plane.ListComments(ctx, projectID, itemID)
	if err != nil {
		return nil, err
	}
	botID, _ := b.botMemberID(ctx) // "" = unresolvable: keep all but the prefixed
	out := make([]string, 0, len(comments))
	for _, c := range comments {
		if botID != "" && c.CreatedBy == botID {
			continue
		}
		text := stripHTML(c.CommentHTML)
		if text == "" || strings.HasPrefix(text, planetask.CommentPrefix) {
			continue
		}
		out = append(out, text)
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
