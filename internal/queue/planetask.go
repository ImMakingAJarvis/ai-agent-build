// plane.inbound is the runtime consumer's durable queue of planetask
// events (ELR-1, M9.2f): plane-bridge's webhooks and the plan pipeline
// publish planetask events onto the "events" topic exchange (routing key
// plane.<item-or-plan>.<action>, see internal/planetask), and the
// runtime's planein consumer applies them to the internal task. Like
// plane.sync (planesync.go) and loop.events (loopevents.go), the queue is
// durable and dead-lettered with the same args (see dlx.go): an event the
// runtime must see is held on the broker until it is consumed, and a
// rejected message dead-letters with a reason instead of vanishing.
package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// PlanetaskInboundQueue is the runtime consumer's durable queue, bound to
// the events exchange on plane.#.
const PlanetaskInboundQueue = "plane.inbound"

// EnsurePlanetaskInboundQueue declares the plane.inbound queue (durable,
// with the dead-letter args — the same args as EnsurePlaneSyncQueue) and
// binds it to the events exchange (topic) on plane.#, so a message
// published before the consumer starts is held on the broker until it is
// consumed or dead-letters with a reason. Re-declaring with identical
// args is a no-op, which is what makes this safe to call on every start.
func (c *Conn) EnsurePlanetaskInboundQueue() error {
	if err := c.EnsureDLX(); err != nil {
		return fmt.Errorf("plane.inbound: %w", err)
	}
	if err := c.declareWithDLX(PlanetaskInboundQueue); err != nil {
		return fmt.Errorf("plane.inbound: declare: %w", err)
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("plane.inbound: %w", err)
	}
	defer ch.Close()
	// Synchronous bind — see EnsureFlowQueue: a noWait bind returns
	// before the broker has registered the binding, and a publish on
	// another channel of the same connection can race ahead of it.
	if err := ch.QueueBind(PlanetaskInboundQueue, "plane.#", EventsExchange, false, nil); err != nil {
		return fmt.Errorf("plane.inbound: bind: %w", err)
	}
	return nil
}

// ConsumePlanetaskInbound consumes plane.inbound with manual ack and
// prefetch 1, mirroring ConsumePlaneSync: for each delivery it calls
// handle — a nil return acks the delivery, an error nacks it with requeue
// (the handler is expected to be idempotent — it dedupes on the stable
// job id plane-<trigger>-<item> — so a redelivered event is safe to apply
// again; the queue is durable and dead-lettered, so nothing is lost while
// it is retried). It returns when ctx is done (nil), or when the delivery
// channel closes (an error: the queue is durable, the caller reconnects).
func (c *Conn) ConsumePlanetaskInbound(ctx context.Context, handle func(d amqp.Delivery) error) error {
	if err := c.EnsurePlanetaskInboundQueue(); err != nil {
		return err
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("plane.inbound: consume: %w", err)
	}
	defer ch.Close()
	if err := ch.Qos(1, 0, true); err != nil {
		return fmt.Errorf("plane.inbound: qos: %w", err)
	}
	tag := fmt.Sprintf("plane-inbound-%d", time.Now().UnixNano())
	dels, err := ch.Consume(PlanetaskInboundQueue, tag, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("plane.inbound: consume: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case del, ok := <-dels:
			if !ok {
				return errors.New("plane.inbound: delivery channel closed")
			}
			if err := handle(del); err != nil {
				del.Nack(false, true)
				continue
			}
			del.Ack(false)
		}
	}
}
