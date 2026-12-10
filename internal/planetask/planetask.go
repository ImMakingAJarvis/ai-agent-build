// planetask is the inbound event family shared by plane-bridge (M9.2g),
// the runtime consumer (M9.2h) and the plan pipeline (M9.2i) (ELR-1,
// M9.2f). Every inbound Plane change — a webhook turned into an event by
// plane-bridge, or a plan task from the plan pipeline — is one Event,
// published onto the "events" topic exchange under the routing key
// plane.<item-or-plan>.<action>. The runtime's planein consumer (queue
// ConsumePlanetaskInbound on queue.PlanetaskInboundQueue, bound to
// plane.#) applies the event to the internal task. Plane is an
// event-synced UI, not the source of truth: the internal task is the
// truth, and these events only carry changes in.
package planetask

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// Action is a planetask event's action — the routing key's third
// segment, plane.<item-or-plan>.<action>.
type Action string

// The action family.
const (
	ActionCreate   Action = "create"
	ActionSchedule Action = "schedule"
	ActionUpdate   Action = "update"
	ActionCancel   Action = "cancel"
)

// CommentPrefix marks every comment the plane-sync listener posts on
// Plane (M9.2j, the echo guard). The listener writes as the bot, so the
// bridge's isBot drops its write webhooks; the prefix is the second layer
// — the bridge's comment-webhook filter and replanComments skip prefixed
// comments — and the consumer's plane-<trigger>-<item> job-id dedupe is
// the third. It lives here so the bridge (internal/bridge) and the
// listener (internal/planesync) share one literal.
const CommentPrefix = "plane-sync: "

// Event is one planetask event: one Plane change, or one plan task.
// ItemID names the Plane item the event is about; when it is empty the
// event is a plan task (PlanID set) and publishes under the subject
// "plan".
type Event struct {
	Action      Action    `json:"action"`
	ItemID      string    `json:"item_id,omitempty"`
	PlanID      string    `json:"plan_id,omitempty"`
	EpicID      string    `json:"epic_id,omitempty"`
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	Model       string    `json:"model,omitempty"`
	Comments    []string  `json:"comments,omitempty"`
	At          time.Time `json:"at"`
}

// Publisher publishes planetask events onto the event bus.
type Publisher interface {
	PublishPlaneTask(ctx context.Context, e Event) error
}

// eventPublisher is the surface of queue.EventPublisher that
// QueuePublisher needs. *queue.EventPublisher satisfies it, and a test
// substitutes a stub that records events instead of publishing.
type eventPublisher interface {
	Publish(ctx context.Context, e queue.Event) error
}

// QueuePublisher publishes planetask events as queue lifecycle events:
// each Event becomes a queue.Event with Kind "plane", Subject the item
// id ("plan" when ItemID is empty), State the action, and Data the
// event's JSON — the routing key is plane.<item-or-plan>.<action>, which
// plane.inbound picks up through its plane.# binding on the events
// exchange.
type QueuePublisher struct {
	events eventPublisher
}

// NewQueuePublisher wraps an event publisher (a *queue.EventPublisher on
// the events exchange in production) as a planetask Publisher.
func NewQueuePublisher(e *queue.EventPublisher) *QueuePublisher {
	return &QueuePublisher{events: e}
}

var _ Publisher = (*QueuePublisher)(nil)

// PublishPlaneTask sends e as a plane.<item-or-plan>.<action> event. A
// zero At is stamped with now in UTC, the way queue.EventPublisher.
// Publish stamps the outer queue.Event.At.
func (p *QueuePublisher) PublishPlaneTask(ctx context.Context, e Event) error {
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	data, err := eventToData(e)
	if err != nil {
		return fmt.Errorf("planetask: event to data: %w", err)
	}
	subject := e.ItemID
	if subject == "" {
		subject = "plan"
	}
	return p.events.Publish(ctx, queue.Event{
		Kind:    "plane",
		Subject: subject,
		State:   string(e.Action),
		Data:    data,
	})
}

// eventToData is the JSON of e as a map — the shape queue.Event.Data
// holds, so the event round-trips through the event bus body.
func eventToData(e Event) (map[string]any, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}
