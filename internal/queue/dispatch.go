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
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ErrQueueNotDeclared says the broker is up but has no such dispatch
// queue: jobsd (pgq-17) declares them, so before it runs — or after a
// vhost reset — a consumer on dispatch.<pool>.<affinity> gets 404
// NOT_FOUND. A picker treats this as "degrade to polling", not as a dead
// broker, and says which it is.
var ErrQueueNotDeclared = errors.New("queue: dispatch queue not declared")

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

// WaitDoorbell blocks until one dispatch hint arrives on any of queues and
// returns nil, or an error when the broker cannot be reached or the link
// drops first. queues are queue names (DispatchQueueName of the routing
// keys this picker cares about: "dispatch.<pool>.any" and
// "dispatch.<pool>.<node>" for every pool it serves).
//
// The call is the picker's doorbell wait (card pgq-18): one short-lived
// connection, one channel, prefetch 1, and a consumer on each queue. The
// first delivery is acked before the function returns — the hint is a nudge
// to look at the jobs table, never the work, so nothing is lost by acking
// it unread. ctx ends the wait (the caller's deadline); a closed link
// answers as an error so the caller can fall back to polling.
//
// A shared queue means one hint wakes one consumer: the other pickers on
// the same pool learn of the work on their next poll, which is why the
// picker keeps polling whatever the broker does (docs/agent-lanes.md).
//
// url is the broker URL; empty means AMQPURL().
func WaitDoorbell(ctx context.Context, url string, queues []string) error {
	if len(queues) == 0 {
		return fmt.Errorf("queue: WaitDoorbell: no dispatch queues to consume")
	}
	if url == "" {
		url = AMQPURL()
	}
	opts := DialOpts{URL: url}
	tlsCfg, tuned, err := opts.tlsConfig()
	if err != nil {
		return fmt.Errorf("queue: dispatch tls: %w", err)
	}
	var conn *amqp.Connection
	if tuned {
		conn, err = amqp.DialConfig(url, amqp.Config{TLSClientConfig: tlsCfg})
	} else {
		conn, err = amqp.Dial(url)
	}
	if err != nil {
		return fmt.Errorf("queue: dispatch dial: %w", err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("queue: dispatch channel: %w", err)
	}
	defer ch.Close()
	// prefetch 1: one unacked hint at a time, so a picker that is busy
	// picking does not sit on hints the next picker could use.
	if err := ch.Qos(1, 0, false); err != nil {
		return fmt.Errorf("queue: dispatch qos: %w", err)
	}
	closes := ch.NotifyClose(make(chan *amqp.Error, 1))
	merged := make(chan amqp.Delivery)
	for _, q := range queues {
		// The queue is declared by jobsd (DeclareDispatch); a consumer on a
		// queue that does not exist yet is an error the broker reports on
		// the channel, which NotifyClose turns into a link error and the
		// caller's poll fallback covers.
		deliveries, err := ch.Consume(q, "", false, false, false, false, nil)
		if err != nil {
			var aerr *amqp.Error
			if errors.As(err, &aerr) && aerr.Code == 404 {
				return fmt.Errorf("%w: %s: %w", ErrQueueNotDeclared, q, err)
			}
			return fmt.Errorf("queue: consume %s: %w", q, err)
		}
		go func(deliveries <-chan amqp.Delivery) {
			for d := range deliveries {
				select {
				case merged <- d:
					return
				case <-ctx.Done():
					return
				}
			}
		}(deliveries)
	}
	select {
	case d := <-merged:
		// Ack before returning: the hint has served its purpose.
		_ = d.Ack(false)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case err := <-closes:
		if err != nil {
			return fmt.Errorf("queue: dispatch link closed: %s", err)
		}
		return fmt.Errorf("queue: dispatch link closed")
	}
}
