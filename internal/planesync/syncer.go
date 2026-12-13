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
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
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
		m = &Map{Items: map[string]string{}, Applied: map[string][]string{}}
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

// applyTaskSubmitted (card m9-2b) creates the item for a job that has no
// item yet — Name is the payload's title (or "job <id>"), Parent the
// payload's epic (or Config.EpicItem), description_html the payload's
// summary — and records the mapping, saving the map before returning nil.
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
	var p struct {
		Title   string `json:"title"`
		Epic    string `json:"epic"`
		Summary string `json:"summary"`
	}
	if len(ev.Payload) > 0 {
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return fmt.Errorf("planesync: event %s: decode payload: %w", ev.ID, err)
		}
	}
	name := p.Title
	if name == "" {
		name = "job " + jobID
	}
	parent := p.Epic
	if parent == "" {
		parent = s.cfg.EpicItem
	}
	// Apply has no ctx (the card's signature); the plane client's
	// transport timeout bounds a call, and a 429 rides out its
	// Retry-After in the Syncer's bounded backoff (m9-2d).
	var item *plane.WorkItem
	err := s.retryPlane(func() error {
		var callErr error
		item, callErr = s.cfg.Plane.CreateWorkItem(context.Background(), s.cfg.Project, plane.WorkItemCreate{
			Name:            name,
			DescriptionHTML: p.Summary,
			Parent:          parent,
		})
		return callErr
	})
	if err != nil {
		return fmt.Errorf("planesync: create item for job %s: %w", jobID, err)
	}
	s.m.Set(jobID, item.ID)
	// The map is durable before the delivery is acked: a redelivery of
	// an already-created item is a no-op (the Get above), and a crash
	// in between cannot lose the mapping.
	if err := s.m.Save(s.cfg.MapPath); err != nil {
		return fmt.Errorf("planesync: save map: %w", err)
	}
	if s.cfg.Log != nil {
		s.cfg.Log.Info("planesync: created Plane item", "job", jobID, "item", item.ID, "name", name)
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
	switch ev.Type {
	case queue.EvTaskReady:
		stateID, err := s.stateID(ctx, stateInProgress)
		if err != nil {
			return fmt.Errorf("planesync: job %s: resolve In Progress: %w", jobID, err)
		}
		err = s.retryPlane(func() error {
			_, callErr := s.cfg.Plane.SetState(ctx, s.cfg.Project, item, stateID)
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
			_, callErr := s.cfg.Plane.AddComment(ctx, s.cfg.Project, item, CommentPrefix+p.Text)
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
			_, callErr := s.cfg.Plane.AddComment(ctx, s.cfg.Project, item, CommentPrefix+p.Summary)
			return callErr
		})
		if err != nil {
			return fmt.Errorf("planesync: job %s: comment task.done: %w", jobID, err)
		}
		stateName := stateDone
		if p.Status == statusFailed {
			stateName = stateBlocked
		}
		stateID, err := s.stateID(ctx, stateName)
		if err != nil {
			return fmt.Errorf("planesync: job %s: resolve %s: %w", jobID, stateName, err)
		}
		err = s.retryPlane(func() error {
			_, callErr := s.cfg.Plane.SetState(ctx, s.cfg.Project, item, stateID)
			return callErr
		})
		if err != nil {
			return fmt.Errorf("planesync: job %s: set %s: %w", jobID, stateName, err)
		}
	}
	return nil
}

// stateID resolves a project state name to its id via StateByName, caching
// the answer per name (a project's states do not move, so the id is
// stable for the Syncer's life).
func (s *Syncer) stateID(ctx context.Context, name string) (string, error) {
	if s.states == nil {
		s.states = map[string]string{}
	}
	if id, ok := s.states[name]; ok {
		return id, nil
	}
	var st *plane.State
	err := s.retryPlane(func() error {
		var callErr error
		st, callErr = s.cfg.Plane.StateByName(ctx, s.cfg.Project, name)
		return callErr
	})
	if err != nil {
		return "", err
	}
	s.states[name] = st.ID
	return st.ID, nil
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
