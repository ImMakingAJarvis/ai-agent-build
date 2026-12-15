// The dispatch doorbells (card pgq-17): jobsd relays the transactional
// outbox into one small hint per pending row — "pool <pool> affinity
// <affinity> has runnable work" — published to the dispatch exchange on
// the row's routing key. The hint is not the work: the truth is the jobs
// table, and a doorbell lost to overflow or TTL costs the picker one poll
// interval, not a job. That is why the dispatch.* queues are exempt from
// invariant 9 (the dead-letter guarantee, docs/event-driven.md): they
// bound themselves (x-max-length, drop-head, x-message-ttl) instead of
// dead-lettering, and the outbox row stays pending until the broker has
// confirmed its doorbell.
package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// DispatchExchange carries every doorbell. Topic kind, one durable
// exchange; each routing key ("<pool>.<affinity>") gets its own queue.
const DispatchExchange = "dispatch"

// dispatchConfirmTimeout bounds a publish that the broker never confirms.
// Same bound as the flow and location publishers: a hung confirm is a
// failed publish, and the outbox row stays pending for the next pass.
const dispatchConfirmTimeout = 10 * time.Second

// Doorbell is the payload of one dispatch message: the hint a picker
// reads to know where to look. JobID names the job the row was written
// for (a group-slot or dependant doorbell names one of many); Pool and
// Affinity say where runnable work waits; Reason is the outbox rule that
// fired (requeued, backoff_over, dep_unblocked, ...); OutboxID is the
// job_outbox row the doorbell answers, and doubles as the message id so
// a redelivery is dedupable.
type Doorbell struct {
	JobID    string    `json:"job_id"`
	Pool     string    `json:"pool"`
	Affinity string    `json:"affinity"`
	Reason   string    `json:"reason"`
	OutboxID int64     `json:"outbox_id"`
	At       time.Time `json:"at"`
}

// DispatchArgs bounds a dispatch queue: at most 100 hints, oldest dropped
// first, nothing older than an hour. A backlog of hints is worthless —
// every one of them says "look at the jobs table", and the picker does
// that on its own poll anyway — so the queue sheds instead of dead-letter.
func DispatchArgs() amqp.Table {
	return amqp.Table{
		"x-max-length":  100,
		"x-overflow":    "drop-head",
		"x-message-ttl": 3600000,
	}
}

// DispatchQueueName is the queue that receives one routing key's
// doorbells: "dispatch." + key.
func DispatchQueueName(key string) string { return "dispatch." + key }

// DeclareDispatch declares the exchange, the queue for one routing key
// and the binding between them. Idempotent — re-declaring with the same
// arguments is a no-op on the broker — so jobsd may call it per pass; the
// relay still remembers the keys it has declared to skip the round trip.
// The queue's arguments must match DispatchArgs exactly: a mismatch is a
// PRECONDITION_FAILED the broker closes the channel on.
func DeclareDispatch(ch *amqp.Channel, key string) error {
	if key == "" {
		return fmt.Errorf("queue: DeclareDispatch: routing key is required")
	}
	if err := ch.ExchangeDeclare(DispatchExchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("queue: declare %s exchange: %w", DispatchExchange, err)
	}
	name := DispatchQueueName(key)
	if _, err := ch.QueueDeclare(name, true, false, false, false, DispatchArgs()); err != nil {
		return fmt.Errorf("queue: declare %s: %w", name, err)
	}
	if err := ch.QueueBind(name, key, DispatchExchange, false, nil); err != nil {
		return fmt.Errorf("queue: bind %s to %s: %w", name, DispatchExchange, err)
	}
	return nil
}

// PublishDoorbell publishes one doorbell for a routing key, with
// publisher confirms and mandatory set: the call returns only once the
// broker has acked (or nacked) the message, and an unroutable one comes
// back through NotifyReturn instead of vanishing into the exchange. The
// message id is "jobq-<outbox_id>" so a consumer can dedupe a
// redelivery, and the body is the Doorbell as JSON.
//
// ch must be FRESH for each call — the one-channel-per-publish pattern
// this package already uses (flow.go, locationpub.go): the call turns
// confirm mode on and registers its own one-shot listener, and a channel
// that accumulates listeners would deliver every confirmation to stale
// ones. The caller owns ch and closes it.
func PublishDoorbell(ch *amqp.Channel, key string, d Doorbell) error {
	body, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("queue: marshal doorbell %s: %w", d.JobID, err)
	}
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("queue: confirm select on doorbell channel: %w", err)
	}
	confirms := make(chan amqp.Confirmation, 1)
	ch.NotifyPublish(confirms)
	returns := make(chan amqp.Return, 1)
	ch.NotifyReturn(returns)

	pub := amqp.Publishing{
		ContentType:  "application/json",
		Body:         body,
		MessageId:    fmt.Sprintf("jobq-%d", d.OutboxID),
		DeliveryMode: amqp.Persistent,
		Timestamp:    time.Now(),
	}
	// mandatory=true (the fourth argument): an unroutable doorbell comes
	// back through NotifyReturn instead of vanishing; immediate stays
	// false — RabbitMQ has not honoured it since 3.x.
	if err := ch.PublishWithContext(context.Background(), DispatchExchange, key, true, false, pub); err != nil {
		return fmt.Errorf("queue: publish doorbell %s on %s: %w", d.JobID, key, err)
	}
	select {
	case c := <-confirms:
		if c.Ack {
			return nil
		}
		return fmt.Errorf("queue: broker nacked doorbell %s on %s", d.JobID, key)
	case r := <-returns:
		return fmt.Errorf("queue: doorbell %s returned unroutable (%s -> %s)", d.JobID, r.Exchange, r.RoutingKey)
	case <-time.After(dispatchConfirmTimeout):
		return fmt.Errorf("queue: doorbell %s on %s: no confirm in %s", d.JobID, key, dispatchConfirmTimeout)
	}
}