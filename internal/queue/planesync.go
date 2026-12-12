// plane.sync is the plane-sync listener's own durable queue of loop
// events (ELR-1, M9.2b): the listener that writes task state to Plane
// consumes its own copy of the loop.events fan-out, so it never steals
// deliveries from the loop's own loop.events queue (the tasks exchange
// delivers one copy per binding) and keeps working while the loop is
// busy. Like loop.events the queue is durable and dead-lettered (the
// same args, see dlx.go): an event Plane must see is held on the broker
// until it is consumed, and a rejected message dead-letters with a
// reason instead of vanishing.
package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// PlaneSyncQueue is the plane-sync listener's own durable queue, bound
// to the tasks exchange on loop.events.#.
const PlaneSyncQueue = "plane.sync"

// EnsurePlaneSyncQueue declares the plane.sync queue (durable, with the
// dead-letter args — the same args as EnsureLoopEventsQueue) and binds
// it to the tasks exchange on loop.events.#, so a message published
// before the listener starts is held on the broker until it is consumed
// or dead-letters with a reason. Re-declaring with identical args is a
// no-op, which is what makes this safe to call on every start.
func (c *Conn) EnsurePlaneSyncQueue() error {
	if err := c.EnsureDLX(); err != nil {
		return fmt.Errorf("plane.sync: %w", err)
	}
	if err := c.declareWithDLX(PlaneSyncQueue); err != nil {
		return fmt.Errorf("plane.sync: declare: %w", err)
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("plane.sync: %w", err)
	}
	defer ch.Close()
	// Synchronous bind — see EnsureFlowQueue: a noWait bind returns
	// before the broker has registered the binding, and a publish on
	// another channel of the same connection can race ahead of it.
	if err := ch.QueueBind(PlaneSyncQueue, "loop.events.#", c.Exchange(), false, nil); err != nil {
		return fmt.Errorf("plane.sync: bind: %w", err)
	}
	return nil
}

// ConsumePlaneSync consumes plane.sync with manual ack and prefetch 1,
// mirroring ConsumeLoopEvents: for each delivery it calls handle — a nil
// return acks the delivery, an error nacks it with requeue (the handler
// is expected to be idempotent, so a redelivered event is safe to apply
// again; the queue is durable and dead-lettered, so nothing is lost
// while it is retried). It returns when ctx is done (nil), or when the
// delivery channel closes (an error: the queue is durable, the caller
// reconnects).
func (c *Conn) ConsumePlaneSync(ctx context.Context, handle func(d amqp.Delivery) error) error {
	if err := c.EnsurePlaneSyncQueue(); err != nil {
		return err
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("plane.sync: consume: %w", err)
	}
	defer ch.Close()
	if err := ch.Qos(1, 0, true); err != nil {
		return fmt.Errorf("plane.sync: qos: %w", err)
	}
	tag := fmt.Sprintf("plane-sync-%d", time.Now().UnixNano())
	dels, err := ch.Consume(PlaneSyncQueue, tag, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("plane.sync: consume: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case del, ok := <-dels:
			if !ok {
				return errors.New("plane.sync: delivery channel closed")
			}
			if err := handle(del); err != nil {
				del.Nack(false, true)
				continue
			}
			del.Ack(false)
		}
	}
}
