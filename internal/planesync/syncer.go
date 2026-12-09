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
	"fmt"
	"log/slog"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// Config configures a Syncer.
type Config struct {
	// Conn is the broker connection (plane.sync is declared and consumed
	// through it).
	Conn *queue.Conn
	// Plane is the client the items are written through.
	Plane *plane.Client
	// Project is the Plane project (UUID) the items are created in.
	Project string
	// EpicItem is the default parent (the epic's work item); a
	// task.submitted payload's "epic" field, when present, overrides it.
	EpicItem string
	// MapPath is where the job-to-item map is kept
	// (~/.local/share/jarvis/plane-sync/map.json).
	MapPath string
	// Log is optional (nil = quiet).
	Log *slog.Logger
}

// Syncer applies loop events to Plane. One Syncer consumes plane.sync;
// Apply is safe to call directly (tests).
type Syncer struct {
	cfg Config
	m   *Map
}

// New builds a Syncer from cfg, loading the job-to-item map from
// cfg.MapPath (a missing file is an empty map). A map that cannot be
// read or parsed is logged and started empty — a duplicate item for a
// re-published task.submitted is visible and fixable, a listener that
// cannot start is not.
func New(cfg Config) *Syncer {
	m, err := LoadMap(cfg.MapPath)
	if err != nil {
		if cfg.Log != nil {
			cfg.Log.Error("planesync: cannot load the map; starting empty", "error", err, "path", cfg.MapPath)
		}
		m = &Map{Items: map[string]string{}, Applied: map[string][]string{}}
	}
	return &Syncer{cfg: cfg, m: m}
}

// Apply applies one loop event to Plane (card m9-2b): a task.submitted
// creates the item for a job that has no item yet — Name is the
// payload's title (or "job <id>"), Parent the payload's epic (or
// Config.EpicItem), description_html the payload's summary — and
// records the mapping, saving the map before returning nil. Every other
// event type is a no-op (m9-2c..e add the rest).
func (s *Syncer) Apply(ev queue.LoopEvent) error {
	if ev.Type != queue.EvTaskSubmitted {
		return nil
	}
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
	// transport timeout bounds the call, and a 429 rides out its
	// Retry-After inside the client.
	item, err := s.cfg.Plane.CreateWorkItem(context.Background(), s.cfg.Project, plane.WorkItemCreate{
		Name:            name,
		DescriptionHTML: p.Summary,
		Parent:          parent,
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
			return nil
		}
		return s.Apply(ev)
	})
}
