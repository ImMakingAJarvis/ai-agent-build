// Package planein is the runtime side of the plane task loop (ELR-1,
// M9.2h): plane-bridge's webhooks and the plan pipeline publish
// planetask events onto the events exchange, the runtime's durable
// plane.inbound queue carries them here, and the Consumer applies each
// event to the internal task — the operations the old bridge did inline
// (ingest + queue publish for plan and run jobs, comments into the job's
// message log, cancel) now live in the runtime.
//
// Plane is an event-synced view, not the source of truth and not on the
// hot path: every Apply is idempotent and dedupes on the stable job id
// plane-<trigger>-<item>, so a redelivered event is safe to apply again.
package planein

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"

	amqp "github.com/rabbitmq/amqp091-go"
)

// The old bridge's job id shapes, kept verbatim: the live store and the
// runner's dry-run exclusion both match on them, so a rename would
// orphan running jobs.
const (
	triggerPlan        = "plan_epic"
	triggerReplan      = "replan_epic"
	triggerRun         = "run_task"
	sourcePlane        = "plane-bridge"
	priorityBackground = 100

	// unknownFreeGB stands in for free memory when no reading is possible.
	unknownFreeGB = 1 << 20
)

// PlanQueuePublisher publishes a plan job onto the plan queue (the old
// bridge's interface; queue.PlanPublisher implements it).
type PlanQueuePublisher interface {
	PublishPlan(ctx context.Context, m queue.Message) (int, error)
}

// LocationQueuePublisher publishes a run job onto its location lane (the
// old bridge's interface; queue.LocationPublisher implements it).
type LocationQueuePublisher interface {
	PublishLocation(ctx context.Context, loc string, m queue.Message) error
}

// Config wires the consumer. Conn and Store are required; a nil publisher
// degrades to store-only (the entry is ingested, the loop reads it from
// the store); a nil Registry blocks every schedule placement; Fit nil
// means live readings.
type Config struct {
	Conn          *queue.Conn
	Store         *agentjob.Store
	Registry      *registry.File
	Fit           fit.Source
	PlanQueue     PlanQueuePublisher
	LocationQueue LocationQueuePublisher
	// Wake is the job-wake hook (chat-first card C4): after an update
	// event's comments are appended to the job's log, the consumer calls
	// it once with the job id, on the path the API's message handler
	// uses — publish user.message, then let the loop act on it (a job
	// waiting on its user goes ready and is submitted). cmd/loopd wires
	// it to the loop; nil wakes nothing and the comments still land.
	Wake func(jobID string) error
	Log  *slog.Logger
}

// Consumer applies planetask events to the internal task store.
type Consumer struct {
	cfg Config
	// ctx is the Run context; Apply called directly (tests) uses a
	// background context for the publish calls.
	ctx context.Context

	// logMu guards lastLogged: the once-per-job-per-minute log limiter
	// (BOX-14) — the bridge catch-up re-triggers a blocked card, and an
	// unthrottled line per trigger filled the log twice a second.
	logMu      sync.Mutex
	lastLogged map[string]time.Time
}

// logEvery is the minimum gap between two limited log lines for one key.
const logEvery = time.Minute

// shouldLog reports whether a limited line for key may be written now.
func (c *Consumer) shouldLog(key string) bool {
	c.logMu.Lock()
	defer c.logMu.Unlock()
	if c.lastLogged == nil {
		c.lastLogged = map[string]time.Time{}
	}
	now := time.Now()
	if t, ok := c.lastLogged[key]; ok && now.Sub(t) < logEvery {
		return false
	}
	c.lastLogged[key] = now
	return true
}

// New builds a consumer from cfg.
func New(cfg Config) *Consumer {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Consumer{cfg: cfg}
}

// Run consumes plane.inbound (EnsurePlanetaskInboundQueue + prefetch 1 +
// manual ack are the queue package's job) and applies every delivery. A
// delivery whose body cannot be decoded is logged and acked — it will
// never decode on redelivery — while an Apply error nacks for requeue:
// the store and the publishers are idempotent, so a transient failure
// (broker flap, disk error) retries cleanly.
func (c *Consumer) Run(ctx context.Context) error {
	if c.cfg.Conn == nil {
		return errors.New("planein: no broker connection")
	}
	c.ctx = ctx
	return c.cfg.Conn.ConsumePlanetaskInbound(ctx, func(d amqp.Delivery) error {
		e, err := decode(d.Body)
		if err != nil {
			c.cfg.Log.Error("undecodable plane.inbound delivery; acking", "err", err)
			return nil
		}
		if err := c.Apply(e); err != nil {
			c.cfg.Log.Error("applying planetask event failed",
				"action", string(e.Action), "item", e.ItemID, "plan", e.PlanID, "err", err)
			return err
		}
		return nil
	})
}

// Apply turns one event into the internal task operation. The job ids are
// the bridge's: a create's dedupe reference is the event's PlanID (the
// bridge stamps it "plane-<trigger>-<item>", the plan pipeline stamps the
// plan job's own id), falling back to the epic's item id; a schedule is
// always "plane-run_task-<item>".
func (c *Consumer) Apply(e planetask.Event) error {
	switch e.Action {
	case planetask.ActionCreate:
		return c.applyCreate(e)
	case planetask.ActionSchedule:
		return c.applySchedule(e)
	case planetask.ActionUpdate:
		return c.applyUpdate(e)
	case planetask.ActionCancel:
		return c.applyCancel(e)
	default:
		c.cfg.Log.Warn("unknown planetask action; acking", "action", string(e.Action))
		return nil
	}
}

// planJobID is the create event's job id: the PlanID when the publisher
// stamped one (it is the stable dedupe reference), else the plan job the
// bridge's old enqueue would have built from the item id.
func planJobID(e planetask.Event) string {
	if e.PlanID != "" {
		return e.PlanID
	}
	if e.ItemID != "" {
		return "plane-" + triggerPlan + "-" + e.ItemID
	}
	return ""
}

// applyCreate ingests the plan job (the old bridge's enqueue) and
// publishes it onto the plan queue. An existing entry is a log-and-skip:
// the id is the dedupe reference, and the plan pipeline's per-task create
// events land here for plan jobs that already exist.
func (c *Consumer) applyCreate(e planetask.Event) error {
	id := planJobID(e)
	if id == "" {
		return errors.New("planein: create event has no plan id and no item id")
	}
	if _, err := c.cfg.Store.Get(id); err == nil {
		c.cfg.Log.Info("plan job already exists; skipping", "job", id)
		return nil
	}
	spec := agentjob.Spec{
		ID:           id,
		Title:        e.Title,
		Instructions: e.Description,
		WantModel:    e.Model,
		Class:        agentjob.ClassBackground,
		Priority:     priorityBackground,
		Source:       sourcePlane,
		CreatedAt:    time.Now().UTC(),
	}
	// Publish first, ingest after (the old enqueue's order): a failed
	// publish is not fatal — the entry stays store-only and the loop reads
	// it from the store — while a failed ingest returns an error so the
	// delivery is retried (the duplicate queue message a retry produces is
	// harmless; the worker's ingest is idempotent).
	if c.cfg.PlanQueue != nil {
		if _, err := c.cfg.PlanQueue.PublishPlan(c.eventCtx(), queue.Message{
			ID:           spec.ID,
			Type:         queue.BackgroundQueue,
			Priority:     queue.PlanEpicPriority,
			Kind:         queue.KindAgent,
			Class:        spec.Class,
			Title:        spec.Title,
			Instructions: spec.Instructions,
			Source:       sourcePlane,
			CreatedAt:    spec.CreatedAt,
		}); err != nil {
			c.cfg.Log.Warn("plan queue publish failed; entry stays store-only", "job", id, "err", err)
		}
	}
	if _, err := c.cfg.Store.Ingest(spec); err != nil {
		return fmt.Errorf("planein: ingesting plan job %s: %w", id, err)
	}
	c.cfg.Log.Info("queued plan job", "job", id)
	return nil
}

// applySchedule is the old bridge's enqueueRun: place the card's model,
// publish the run job onto its lane, ingest the entry — with the old
// settle rules. A blocked placement settles the entry Done ("blocked:
// <reason>") and returns nil: the bridge's catch-up re-triggers the card
// (the entry is terminal, so a ready state would read as in flight and
// never re-fire). An in-flight entry is a no-op; a terminal entry on a
// still-Ready card refreshes and republishes.
func (c *Consumer) applySchedule(e planetask.Event) error {
	if e.ItemID == "" {
		return errors.New("planein: schedule event has no item id")
	}
	id := "plane-" + triggerRun + "-" + e.ItemID
	spec := agentjob.Spec{
		ID:           id,
		Title:        e.Title,
		Instructions: e.Description,
		WantModel:    e.Model,
		Class:        agentjob.ClassBackground,
		Priority:     priorityBackground,
		Source:       sourcePlane,
		CreatedAt:    time.Now().UTC(),
	}
	exists := false
	if existing, err := c.cfg.Store.Get(id); err == nil {
		exists = true
		if existing.Status != agentjob.Done &&
			existing.Status != agentjob.Failed && existing.Status != agentjob.Skipped {
			// The in-flight entry owns the card; a repeated trigger is a no-op.
			c.cfg.Log.Info("run job already in flight; skipping", "job", id)
			return nil
		}
	}
	loc, reason := c.place(spec)
	if reason != "" {
		if _, err := c.cfg.Store.Ingest(spec); err != nil {
			return fmt.Errorf("planein: settling blocked run job %s: %w", id, err)
		}
		if err := c.cfg.Store.SetStatus(id, agentjob.State{
			Status:     agentjob.Done,
			Summary:    "blocked: " + reason,
			FinishedAt: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			c.cfg.Log.Error("settling blocked run job failed", "job", id, "err", err)
		}
		if c.shouldLog("blocked:" + id) {
			c.cfg.Log.Info("run job blocked by placement", "job", id, "reason", reason)
		}
		return nil
	}
	if exists {
		// Finished entry on a Ready card: re-trigger. Refresh resets the
		// status to ready (it enforces the terminal check itself) before
		// the republish below.
		if err := c.cfg.Store.Refresh(spec); err != nil {
			return fmt.Errorf("planein: re-triggering run job %s: %w", id, err)
		}
		c.cfg.Log.Info("re-triggered finished run job", "job", id)
	}
	if err := c.publishRun(spec, loc); err != nil {
		// The entry must exist (SetStatus has no anchor otherwise) and
		// must end terminal: a ready entry would read as in flight and
		// never be re-triggered. The bridge's catch-up republishes a Ready
		// card, which lands here as a fresh schedule event.
		if _, ierr := c.cfg.Store.Ingest(spec); ierr != nil {
			return fmt.Errorf("planein: queuing run job %s: %w", id, ierr)
		}
		if serr := c.cfg.Store.SetStatus(id, agentjob.State{
			Status:     agentjob.Failed,
			Error:      "queue publish failed: " + err.Error(),
			FinishedAt: time.Now().UTC().Format(time.RFC3339),
		}); serr != nil {
			c.cfg.Log.Error("settling failed run job", "job", id, "err", serr)
		}
		c.cfg.Log.Error("run job queue publish failed; catch-up will re-trigger it", "job", id, "err", err)
		return nil
	}
	if _, err := c.cfg.Store.Ingest(spec); err != nil {
		return fmt.Errorf("planein: queuing run job %s: %w", id, err)
	}
	c.cfg.Log.Info("queued run job", "job", id, "location", string(loc))
	return nil
}

// place resolves the spec's model against the registry and places it with
// the same placement.Decide the bridge used. The event carries no run:
// override, so the override is empty; Present is nil (a nil map counts
// every location as present — loopd has no detector, and the worker
// re-checks at run time); GPUPaused stays false, deliberately, as in the
// bridge: a game-watchdog pause belongs to the queue lane, not the card.
func (c *Consumer) place(spec agentjob.Spec) (placement.Location, string) {
	modelID := spec.WantModel
	reg := c.cfg.Registry
	if modelID == "" && reg != nil {
		// The old bridge fell back to the registry's default split
		// executor for cards without a model: label.
		modelID = reg.DefaultSplitExecutor
	}
	if modelID == "" {
		return "", "no model on the event and no default_split_executor in the registry"
	}
	if reg == nil {
		return "", "model registry is not loaded"
	}
	var m *registry.Model
	for i := range reg.Models {
		if reg.Models[i].ID == modelID {
			m = &reg.Models[i]
		}
	}
	if m == nil {
		return "", fmt.Sprintf("model %q is not in the registry", modelID)
	}
	if !m.Enabled {
		return "", fmt.Sprintf("model %q is disabled", modelID)
	}
	src := c.cfg.Fit
	if src == nil {
		src = fit.Live{}
	}
	readings, err := src.Readings(c.eventCtx())
	if err != nil {
		// An unreadable ledger is "unknown", not "full": placing as if
		// the memory were free keeps the card moving, and the worker
		// re-checks placement at run time (BOX-14).
		if c.shouldLog("readings") {
			c.cfg.Log.Warn("live memory readings failed; placing without them", "err", err)
		}
		readings = fit.Readings{FreeVRAMGB: unknownFreeGB, FreeRAMGB: unknownFreeGB}
	}
	res := placement.Decide(*m, "", placement.State{
		FreeVRAMGB: readings.FreeVRAMGB,
		FreeRAMGB:  readings.FreeRAMGB,
	})
	if res.Blocked {
		return "", res.Reason
	}
	return res.Location, ""
}

// publishRun delivers the run job to the lane the placement picked. Cloud
// jobs have no cloud queue: they ride the igpu wake lane (the old
// publishRunJob's C3 rule) — the worker re-decides placement at run time.
func (c *Consumer) publishRun(spec agentjob.Spec, loc placement.Location) error {
	if c.cfg.LocationQueue == nil {
		return errors.New("no location queue publisher (broker down at loopd start)")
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
	return c.cfg.LocationQueue.PublishLocation(c.eventCtx(), string(loc), queue.Message{
		ID:           spec.ID,
		Type:         lane,
		Priority:     spec.Priority,
		Kind:         queue.KindAgent,
		Class:        spec.Class,
		Title:        spec.Title,
		Instructions: spec.Instructions,
		Source:       sourcePlane,
		CreatedAt:    spec.CreatedAt,
	})
}

// applyUpdate appends each comment to the item's job message log (the
// same shape the API's add-message handler records: a user message whose
// content is the JSON-marshaled text), then wakes the job through
// cfg.Wake — a Plane comment is the owner talking to the job, so a job
// waiting on its user must come back, not just accumulate text. A missing
// job is logged and skipped, never an error.
func (c *Consumer) applyUpdate(e planetask.Event) error {
	if len(e.Comments) == 0 {
		return nil
	}
	id := c.findJobForItem(e.ItemID)
	if id == "" {
		c.cfg.Log.Info("update for an item with no internal job; skipping", "item", e.ItemID)
		return nil
	}
	for _, text := range e.Comments {
		content, err := json.Marshal(text)
		if err != nil {
			return fmt.Errorf("planein: encoding comment for %s: %w", id, err)
		}
		if _, err := c.cfg.Store.AppendMessages(id, agentjob.LoopMessage{
			Role:    "user",
			Content: content,
		}); err != nil {
			return fmt.Errorf("planein: appending comment to %s: %w", id, err)
		}
		c.cfg.Log.Info("appended a plane comment to the job log", "job", id)
	}
	// Card C4: the comments are on the job's log, so the job hears about
	// them the way an API message does — one wake for the whole event,
	// not one per comment. A wake that fails is logged, not returned:
	// the delivery would be requeued and AppendMessages is not idempotent,
	// so retrying would store the same comment twice. The comment is
	// still in the log for the next prompt either way.
	if c.cfg.Wake != nil {
		if err := c.cfg.Wake(id); err != nil {
			c.cfg.Log.Warn("waking the job after a plane comment failed", "job", id, "err", err)
		}
	}
	return nil
}

// applyCancel takes the item's job(s) to parked — the same status
// transition the API's handleCancel stop path uses (Store.Stop first,
// then a direct SetStatus when the signal did not reach the job). The
// consumer has no Runner, so there are no ops to cancel, and plane jobs
// are flat, so there is no task-tree cascade. A missing job is logged and
// skipped.
func (c *Consumer) applyCancel(e planetask.Event) error {
	if e.ItemID == "" {
		return errors.New("planein: cancel event has no item id")
	}
	found := false
	for _, id := range c.jobIDsForItem(e.ItemID) {
		if _, err := c.cfg.Store.Get(id); err != nil {
			continue
		}
		found = true
		if err := c.cancelJob(id); err != nil {
			return fmt.Errorf("planein: cancelling %s: %w", id, err)
		}
		c.cfg.Log.Info("cancelled plane job", "job", id)
	}
	if !found {
		c.cfg.Log.Info("cancel for an item with no internal job; skipping", "item", e.ItemID)
	}
	return nil
}

// cancelJob mirrors runtime/api's cancelJob stop path for one job.
func (c *Consumer) cancelJob(id string) error {
	job, err := c.cfg.Store.Get(id)
	if err != nil {
		return err
	}
	switch job.Status {
	case agentjob.Parked, agentjob.Done, agentjob.Failed, agentjob.Skipped:
		// Already stopped or finished: the cancel changes nothing (a
		// cancel that lands after a clean finish must not touch it).
		return nil
	default:
		_ = c.cfg.Store.Stop(id)
		cur, err := c.cfg.Store.Get(id)
		if err != nil {
			return err
		}
		switch cur.Status {
		case agentjob.Parked, agentjob.Done, agentjob.Failed, agentjob.Skipped:
			return nil
		}
		st := cur.State
		st.Status = agentjob.Parked
		return c.cfg.Store.SetStatus(id, st)
	}
}

// findJobForItem resolves an item to its internal job id: the run job
// first (a Ready card's worker), then the plan and replan jobs. An item
// has at most one of them in practice; the candidates cover every id
// shape the bridge and the plan pipeline build.
func (c *Consumer) findJobForItem(itemID string) string {
	for _, id := range c.jobIDsForItem(itemID) {
		if _, err := c.cfg.Store.Get(id); err == nil {
			return id
		}
	}
	return ""
}

func (c *Consumer) jobIDsForItem(itemID string) []string {
	return []string{
		"plane-" + triggerRun + "-" + itemID,
		"plane-" + triggerPlan + "-" + itemID,
		"plane-" + triggerReplan + "-" + itemID,
	}
}

// decode unwraps a plane.inbound delivery: the queue.Event envelope the
// planetask publisher wrote, then its Data back into a planetask.Event.
func decode(body []byte) (planetask.Event, error) {
	ev, err := queue.DecodeEvent(body)
	if err != nil {
		return planetask.Event{}, fmt.Errorf("decoding envelope: %w", err)
	}
	if ev.Kind != "plane" {
		return planetask.Event{}, fmt.Errorf("plane.inbound carries kind %q, not plane", ev.Kind)
	}
	data, err := json.Marshal(ev.Data)
	if err != nil {
		return planetask.Event{}, fmt.Errorf("re-encoding event data: %w", err)
	}
	var e planetask.Event
	if err := json.Unmarshal(data, &e); err != nil {
		return planetask.Event{}, fmt.Errorf("decoding planetask event: %w", err)
	}
	return e, nil
}

func (c *Consumer) eventCtx() context.Context {
	if c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}
