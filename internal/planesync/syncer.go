// Package planesync is the outward plane-sync listener (ELR-1, M9.2):
// it consumes the loop's task lifecycle events on its own durable
// plane.sync queue (bound loop.events.#, queue/planesync.go) and writes
// them to Plane — Plane is an event-synced UI, not the source of truth
// and not on the hot path. This card (m9-2b) is the first of the series:
// the queue, the job-to-item map, and creating the item on
// task.submitted.
package planesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planeepic"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// CommentPrefix marks every comment the listener posts on Plane, so the
// plane-bridge inbound filter skips it (echo guard: the listener writes as
// the bot, and its comments carry this prefix). The constant lives in
// internal/planetask (m9-2j) so the bridge and the listener share one
// literal; this alias keeps the package's existing references working.
const CommentPrefix = planetask.CommentPrefix

// Plane state names the listener moves items to (card m9-2c), and the
// task.done payload status value that means the task failed (anything else
// is a success → Done).
const (
	stateInProgress = "In Progress"
	stateDone       = "Done"
	stateBlocked    = "Blocked"
	statusFailed    = "failed"

	// The two states the mirror opens an item in (pf-5): the epic item
	// starts in Planning (the board's "the planner is working on it"),
	// a task item in Plan review (the owner has not approved it yet).
	statePlanning   = "Planning"
	statePlanReview = "Plan review"
)

// Config configures a Syncer.
type Config struct {
	// Conn is the broker connection (plane.sync is declared and consumed
	// through it).
	Conn *queue.Conn
	// Plane is the client the items are written through. Built with
	// MaxRateAttempts 1: a 429 surfaces at once as *plane.APIError and
	// the Syncer's own bounded backoff (retryPlane, m9-2d) rides it out.
	Plane *plane.Client
	// Project is the Plane project (UUID) the items are created in.
	Project string
	// EpicItem is the default parent (the epic's work item); a
	// task.submitted payload's "epic" field, when present, overrides it.
	EpicItem string
	// MapPath is where the job-to-item map is kept
	// (~/.local/share/jarvis/plane-sync/map.json).
	MapPath string
	// Sleep waits out one retry pause (m9-2d); default time.Sleep. Tests
	// inject a recorder so the backoff is asserted, not waited.
	Sleep func(time.Duration)
	// Log is optional (nil = quiet).
	Log *slog.Logger
	// OnDeadLetter, when set, is called with the reason and body of a
	// delivery rejected without requeue (a write parked in dead letters),
	// so the error queue can report it. Optional.
	OnDeadLetter func(reason string, body []byte)
}

// Syncer applies loop events to Plane. One Syncer consumes plane.sync;
// Apply is safe to call directly (tests).
type Syncer struct {
	cfg    Config
	m      *Map
	states map[string]string // state name -> state id, cached per project
}

// New builds a Syncer from cfg, loading the job-to-item map from
// cfg.MapPath (a missing file is an empty map). A map that cannot be
// read or parsed is logged and started empty — a duplicate item for a
// re-published task.submitted is visible and fixable, a listener that
// cannot start is not.
func New(cfg Config) *Syncer {
	if cfg.Sleep == nil {
		cfg.Sleep = time.Sleep
	}
	m, err := LoadMap(cfg.MapPath)
	if err != nil {
		if cfg.Log != nil {
			cfg.Log.Error("planesync: cannot load the map; starting empty", "error", err, "path", cfg.MapPath)
		}
		m = &Map{Items: map[string]string{}, Applied: map[string][]string{}, Projects: map[string]string{}}
	}
	return &Syncer{cfg: cfg, m: m}
}

// Apply applies one loop event to Plane. A task.submitted (m9-2b) creates
// the item for a job that has no item yet. The state and comment events
// (m9-2c) move the item's state and post comments: task.ready → In
// Progress; task.done → a CommentPrefix-prefixed summary comment then Done,
// or Blocked when the payload status is failed; user.message → a prefixed
// comment. Every other event type is a no-op.
//
// The state and comment events need the job's item, so a job created
// before this service existed (no mapping) is logged and skipped. Each is
// idempotent in its event id: a redelivery of an already-applied id makes
// no second comment or move (see the Applied record).
func (s *Syncer) Apply(ev queue.LoopEvent) error {
	if ev.Type == queue.EvTaskSubmitted {
		return s.applyTaskSubmitted(ev)
	}
	switch ev.Type {
	case queue.EvTaskReady, queue.EvTaskDone, queue.EvUserMessage:
	default:
		return nil
	}
	jobID := ev.JobID
	if jobID == "" {
		if s.cfg.Log != nil {
			s.cfg.Log.Warn("planesync: event without a job id; skipping", "type", ev.Type, "event", ev.ID)
		}
		return nil
	}
	if s.m.AppliedContains(jobID, ev.ID) {
		// The effect already happened: a redelivery must not double
		// comment or double move.
		return nil
	}
	item, ok := s.m.Get(jobID)
	if !ok {
		// The job predates this service: it has no Plane item to move
		// or comment on. Nothing to apply (and no effect to record).
		if s.cfg.Log != nil {
			s.cfg.Log.Info("planesync: no Plane item for job; skipping", "type", ev.Type, "job", jobID, "event", ev.ID)
		}
		return nil
	}
	if err := s.applyEffect(ev, jobID, item); err != nil {
		return err
	}
	// Record the applied event id and persist it before returning, so a
	// redelivery (the queue is durable and retries on error) is skipped
	// by the AppliedContains check above.
	s.m.MarkApplied(jobID, ev.ID)
	if err := s.m.Save(s.cfg.MapPath); err != nil {
		return fmt.Errorf("planesync: save map: %w", err)
	}
	return nil
}

// applyTaskSubmitted (card m9-2b, extended by pf-5) creates the Plane
// item for a job that has no item yet, and records the mapping, saving
// the map before returning nil.
//
// Two shapes, told apart by the payload's epic_record flag:
//
//   - an **epic record** scaffolds its own project (planeepic: the
//     standard states, the epic label, the workspace members as editors)
//     and creates the epic item in it — one project per epic, the board
//     standard. The project is found by name or identifier first, so a
//     re-run cannot build a second board for the same epic.
//   - a **task job** creates a sub-item of its epic: the parent is the
//     item mapped to the payload's parent_job (the internal epic
//     record), else the payload's epic (the hand-made-card path, where
//     the epic item already exists and no internal record does), else
//     Config.EpicItem.
//
// Every item's description ends with the jarvis-job marker (pf-5's loop
// guard): plane-bridge reads it to skip the item's webhooks, so a
// mirrored card can never feed back into the queue.
func (s *Syncer) applyTaskSubmitted(ev queue.LoopEvent) error {
	jobID := ev.JobID
	if jobID == "" {
		// No job to key the map by; there is nothing to create.
		if s.cfg.Log != nil {
			s.cfg.Log.Warn("planesync: task.submitted without a job id; skipping", "event", ev.ID)
		}
		return nil
	}
	if _, ok := s.m.Get(jobID); ok {
		// The job already has its item: a re-published
		// task.submitted (a re-queue) must not create a second one.
		return nil
	}
	var p queue.TaskPayload
	if len(ev.Payload) > 0 {
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return fmt.Errorf("planesync: event %s: decode payload: %w", ev.ID, err)
		}
	}
	name := p.Title
	if name == "" {
		name = "job " + jobID
	}
	desc := p.Summary
	if desc != "" {
		desc += "\n"
	}
	desc += queue.JobMarker(jobID)

	if p.EpicRecord {
		return s.createEpic(ev, jobID, name, desc, &p)
	}
	return s.createTaskItem(ev, jobID, name, desc, &p)
}

// createEpic scaffolds the epic's project and creates the epic item in
// it, then records the mapping.
func (s *Syncer) createEpic(ev queue.LoopEvent, jobID, name, desc string, p *queue.TaskPayload) error {
	// Apply has no ctx (the card's signature); the plane client's
	// transport timeout bounds a call, and a 429 rides out its
	// Retry-After in the Syncer's bounded backoff (m9-2d).
	ctx := context.Background()
	projName, want := name, ""
	if p.Project != nil {
		if p.Project.Name != "" {
			projName = p.Project.Name
		}
		want = p.Project.Identifier
	}
	var proj *plane.Project
	if err := s.retryPlane(func() error {
		var callErr error
		proj, callErr = planeepic.EnsureProjectFor(ctx, s.cfg.Plane, projName, want)
		return callErr
	}); err != nil {
		return fmt.Errorf("planesync: project for epic %s: %w", jobID, err)
	}
	if err := s.retryPlane(func() error {
		return planeepic.EnsureBoard(ctx, s.cfg.Plane, proj.ID)
	}); err != nil {
		return fmt.Errorf("planesync: board for epic %s: %w", jobID, err)
	}
	// The members are an affordance, not the work: a failure here is
	// logged and the epic is still created (the owner can be added by
	// hand, and plane-epic's SyncMembers repairs it later).
	if _, _, err := planeepic.EnsureAllMembers(ctx, s.cfg.Plane, proj.ID); err != nil {
		if s.cfg.Log != nil {
			s.cfg.Log.Warn("planesync: adding the workspace members failed; continuing",
				"project", proj.Identifier, "error", err)
		}
	}
	labelID, err := s.labelID(ctx, proj.ID, planeepic.EpicLabelName)
	if err != nil {
		return fmt.Errorf("planesync: epic label for %s: %w", jobID, err)
	}
	stateID, err := s.stateID(ctx, proj.ID, statePlanning)
	if err != nil {
		return fmt.Errorf("planesync: resolve %s: %w", statePlanning, err)
	}
	item, err := s.createItem(ctx, proj.ID, plane.WorkItemCreate{
		Name:            name,
		DescriptionHTML: desc,
		State:           stateID,
		Labels:          []string{labelID},
	})
	if err != nil {
		return fmt.Errorf("planesync: create epic item for job %s: %w", jobID, err)
	}
	// The project is recorded with the mapping: the epic's lifecycle
	// writes (its state, its comments) name this project, not the
	// listener's default one.
	return s.remember(jobID, item.ID, proj.ID, name)
}

// createTaskItem creates one sub-item under its epic.
func (s *Syncer) createTaskItem(ev queue.LoopEvent, jobID, name, desc string, p *queue.TaskPayload) error {
	ctx := context.Background()
	project := s.cfg.Project
	parent := p.Epic
	if p.ParentJob != "" {
		// The internal epic record's item: the map is the only place that
		// knows it. A task whose epic was never mirrored falls back to the
		// payload's epic item, and lands unparented when there is none
		// (visible, fixable).
		if itemID, ok := s.m.Get(p.ParentJob); ok {
			parent = itemID
		} else if s.cfg.Log != nil {
			s.cfg.Log.Warn("planesync: parent job has no Plane item yet",
				"job", jobID, "parent_job", p.ParentJob)
		}
	}
	if parent == "" {
		parent = s.cfg.EpicItem
	}
	stateName := p.State
	if stateName == "" {
		stateName = statePlanReview
	}
	var stateID string
	if err := s.retryPlane(func() error {
		var callErr error
		stateID, callErr = s.stateID(ctx, project, stateName)
		return callErr
	}); err != nil {
		return fmt.Errorf("planesync: job %s: resolve %s: %w", jobID, stateName, err)
	}
	item, err := s.createItem(ctx, project, plane.WorkItemCreate{
		Name:            name,
		DescriptionHTML: desc,
		Parent:          parent,
		State:           stateID,
	})
	if err != nil {
		return fmt.Errorf("planesync: create item for job %s: %w", jobID, err)
	}
	return s.remember(jobID, item.ID, project, name)
}

// createItem is one CreateWorkItem behind the bounded retry.
func (s *Syncer) createItem(ctx context.Context, project string, wi plane.WorkItemCreate) (*plane.WorkItem, error) {
	var item *plane.WorkItem
	err := s.retryPlane(func() error {
		var callErr error
		item, callErr = s.cfg.Plane.CreateWorkItem(ctx, project, wi)
		return callErr
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

// remember records the job→item (and job→project) mapping and saves the
// map before returning, so a crash cannot lose it and a redelivery of the
// same task.submitted is a no-op (the Get in applyTaskSubmitted).
func (s *Syncer) remember(jobID, itemID, project, name string) error {
	s.m.Set(jobID, itemID)
	s.m.SetProject(jobID, project)
	if err := s.m.Save(s.cfg.MapPath); err != nil {
		return fmt.Errorf("planesync: save map: %w", err)
	}
	if s.cfg.Log != nil {
		s.cfg.Log.Info("planesync: created Plane item", "job", jobID, "item", itemID, "name", name)
	}
	return nil
}

// applyEffect makes the Plane write(s) for one state or comment event
// (task.ready, task.done, user.message) on the job's item. It returns
// before the applied id is recorded (Apply does that once this succeeds).
func (s *Syncer) applyEffect(ev queue.LoopEvent, jobID, item string) error {
	// Apply has no ctx (the card's signature); the plane client's
	// transport timeout bounds a call, and a 429 rides out its
	// Retry-After in the Syncer's bounded backoff (m9-2d).
	ctx := context.Background()
	project := s.projectFor(jobID)
	switch ev.Type {
	case queue.EvTaskReady:
		stateID, err := s.stateID(ctx, project, stateInProgress)
		if err != nil {
			return fmt.Errorf("planesync: job %s: resolve In Progress: %w", jobID, err)
		}
		err = s.retryPlane(func() error {
			_, callErr := s.cfg.Plane.SetState(ctx, project, item, stateID)
			return callErr
		})
		if err != nil {
			return fmt.Errorf("planesync: job %s: set In Progress: %w", jobID, err)
		}
	case queue.EvUserMessage:
		var p struct {
			Text string `json:"text"`
		}
		if len(ev.Payload) > 0 {
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return fmt.Errorf("planesync: event %s: decode payload: %w", ev.ID, err)
			}
		}
		err := s.retryPlane(func() error {
			_, callErr := s.cfg.Plane.AddComment(ctx, project, item, CommentPrefix+p.Text)
			return callErr
		})
		if err != nil {
			return fmt.Errorf("planesync: job %s: comment user message: %w", jobID, err)
		}
	case queue.EvTaskDone:
		var p struct {
			Status  string `json:"status"`
			Summary string `json:"summary"`
		}
		if len(ev.Payload) > 0 {
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return fmt.Errorf("planesync: event %s: decode payload: %w", ev.ID, err)
			}
		}
		err := s.retryPlane(func() error {
			_, callErr := s.cfg.Plane.AddComment(ctx, project, item, CommentPrefix+p.Summary)
			return callErr
		})
		if err != nil {
			return fmt.Errorf("planesync: job %s: comment task.done: %w", jobID, err)
		}
		stateName := stateDone
		if p.Status == statusFailed {
			stateName = stateBlocked
		}
		stateID, err := s.stateID(ctx, project, stateName)
		if err != nil {
			return fmt.Errorf("planesync: job %s: resolve %s: %w", jobID, stateName, err)
		}
		err = s.retryPlane(func() error {
			_, callErr := s.cfg.Plane.SetState(ctx, project, item, stateID)
			return callErr
		})
		if err != nil {
			return fmt.Errorf("planesync: job %s: set %s: %w", jobID, stateName, err)
		}
	}
	return nil
}

// stateID resolves a project state name to its id via StateByName, caching
// the answer per project+name (a project's states do not move, so the id
// is stable for the Syncer's life). Since pf-5 items live in more than one
// project — every epic has its own — the project is part of the key.
func (s *Syncer) stateID(ctx context.Context, project, name string) (string, error) {
	if s.states == nil {
		s.states = map[string]string{}
	}
	key := project + "\x00" + name
	if id, ok := s.states[key]; ok {
		return id, nil
	}
	var st *plane.State
	err := s.retryPlane(func() error {
		var callErr error
		st, callErr = s.cfg.Plane.StateByName(ctx, project, name)
		return callErr
	})
	if err != nil {
		return "", err
	}
	s.states[key] = st.ID
	return st.ID, nil
}

// labelID resolves a project label name to its id (case-insensitive),
// creating it when it is missing. EnsureBoard already makes the epic
// label, so the create is the safety net for a project the scaffold did
// not reach.
func (s *Syncer) labelID(ctx context.Context, project, name string) (string, error) {
	var labels []plane.Label
	err := s.retryPlane(func() error {
		var callErr error
		labels, callErr = s.cfg.Plane.ListLabels(ctx, project)
		return callErr
	})
	if err != nil {
		return "", err
	}
	for i := range labels {
		if strings.EqualFold(labels[i].Name, name) {
			return labels[i].ID, nil
		}
	}
	var l *plane.Label
	err = s.retryPlane(func() error {
		var callErr error
		l, callErr = s.cfg.Plane.CreateLabel(ctx, project, name, "")
		return callErr
	})
	if err != nil {
		return "", err
	}
	return l.ID, nil
}

// projectFor returns the Plane project an event's writes name: the one
// recorded for the job (an epic's own project), else the listener's
// default.
func (s *Syncer) projectFor(jobID string) string {
	if p, ok := s.m.Project(jobID); ok && p != "" {
		return p
	}
	return s.cfg.Project
}

// Retry bounds for the Syncer's plane calls (m9-2d): a 429 from Plane
// never loses an event (Run nacks + requeues on the error, the queue's
// DLX args dead-letter the delivery after the broker's max requeue) and
// never holds the consumer past a bound (both the attempt count and the
// sleeps are capped).
const (
	planeRetryAttempts = 5                // total attempts per plane call
	rateWaitCap        = 60 * time.Second // a 429's Retry-After sleep, capped
	backoffBase        = 2 * time.Second  // first pause after a non-429 error
)

// retryPlane runs one plane call with bounded retry: a *plane.APIError
// with Status 429 sleeps min(RetryAfter, rateWaitCap) and retries; any
// other error backs off backoffBase, doubled per attempt, capped at
// rateWaitCap. After planeRetryAttempts total attempts the last error is
// returned — Apply hands it to Run, which nacks + requeues, so nothing is
// lost (the queue is durable and the Applied record is written only on
// success).
func (s *Syncer) retryPlane(call func() error) error {
	backoff := backoffBase
	var err error
	for attempt := 1; attempt <= planeRetryAttempts; attempt++ {
		if err = call(); err == nil {
			return nil
		}
		if attempt == planeRetryAttempts {
			break
		}
		var apiErr *plane.APIError
		if errors.As(err, &apiErr) && apiErr.IsStatus(http.StatusTooManyRequests) {
			s.cfg.Sleep(min(apiErr.RetryAfter, rateWaitCap))
		} else {
			s.cfg.Sleep(backoff)
			if backoff = backoff * 2; backoff > rateWaitCap {
				backoff = rateWaitCap
			}
		}
	}
	return err
}

// Run consumes plane.sync for the lifetime of ctx: Apply each event,
// acking only when Apply returns nil and nacking with requeue on error
// (Apply is idempotent in the job id, so a redelivery is safe; the
// queue is durable, so nothing is lost while it is retried). It returns
// when ctx is done (nil) or the delivery channel closes (an error: the
// caller reconnects).
func (s *Syncer) Run(ctx context.Context) error {
	if err := s.cfg.Conn.EnsurePlaneSyncQueue(); err != nil {
		return err
	}
	return s.cfg.Conn.ConsumePlaneSync(ctx, func(d amqp.Delivery) error {
		ev, err := queue.DecodeLoopEvent(d.Body)
		if err != nil {
			// A body that does not decode would loop forever if
			// requeued; reject it without requeue so it dead-letters
			// with a reason (the same contract as ConsumeLoopEvents).
			// The explicit nack is final — ConsumePlaneSync's ack of
			// the returned-nil delivery is a no-op on the rejected
			// tag.
			d.Nack(false, false)
			if s.cfg.OnDeadLetter != nil {
				s.cfg.OnDeadLetter("undecodable loop event: "+err.Error(), d.Body)
			}
			return nil
		}
		return s.Apply(ev)
	})
}
