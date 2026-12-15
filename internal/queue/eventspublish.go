// PublishEventConfirmed sends an event with broker confirmation (plan §3.4, plg-8).
// Unlike EventPublisher.Publish (fire-and-forget), this waits up to 5 seconds
// for the broker to ack the publish. Board posts and agent lifecycle events use
// this to ensure delivery before the round ends.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// PublishEventConfirmed publishes e to the events exchange and waits for
// the broker's ack (up to 5 seconds). It returns an error if the broker
// nacks, times out, or the channel fails. Use this for events that must
// be delivered (agent lifecycle, board posts); use Publish for
// fire-and-forget events (heartbeats, metrics).
func (c *Conn) PublishEventConfirmed(ctx context.Context, e Event) error {
	if e.Source == "" {
		e.Source = "jarvis-jobs"
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	body, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("events: marshal: %w", err)
	}
	pub := amqp.Publishing{
		ContentType:  "application/json",
		Body:         body,
		DeliveryMode: amqp.Persistent,
		Timestamp:    time.Now(),
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil || c.closed {
		return errors.New("events: connection closed")
	}
	// Use a dedicated channel for this publish (same pattern as PlanPublisher).
	ch, err := c.conn.Channel()
	if err != nil {
		return fmt.Errorf("events: channel: %w", err)
	}
	defer ch.Close()
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("events: confirm mode: %w", err)
	}
	// Ensure the exchange exists (idempotent).
	if err := ch.ExchangeDeclare(EventsExchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("events: declare exchange: %w", err)
	}
	confirms := make(chan amqp.Confirmation, 1)
	ch.NotifyPublish(confirms)
	if err := ch.PublishWithContext(ctx, EventsExchange, e.RoutingKey(), false, false, pub); err != nil {
		return fmt.Errorf("events: publish: %w", err)
	}
	// Wait for the broker's ack.
	select {
	case c := <-confirms:
		if !c.Ack {
			return errors.New("events: broker nacked the message")
		}
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("events: timed out waiting for confirm")
	case <-ctx.Done():
		return fmt.Errorf("events: waiting for confirm: %w", ctx.Err())
	}
}