// Dispatch is the shared AMQP contract between the relay (the process
// that turns a queued agent job into a wake) and every consumer that
// waits for work. It is deliberately small so the two sides cannot drift:
// one topic exchange ("dispatch"), one queue per doorbell key, and a
// message whose id is the outbox row that produced it.
//
// A doorbell is a pure signal, not a work queue. The relay publishes one
// persistent message when a job becomes runnable; the consumer parks on
// WaitDoorbell and, on the wake, goes and reads the real work from the
// job store. Because the queues are drop-head with a hard length cap and a
// TTL, a backlog that no consumer is draining can never grow without
// bound — the oldest signals are shed first, and a signal nobody claims
// within the TTL expires on its own. That is the whole point: the doorbell
// tells a consumer "something changed, go look"; it never carries the
// thing that changed, so losing one costs at most a late wake, never a
// lost job.
//
// Idempotency is carried by the message id: every doorbell for an outbox
// row is published with message id "jobq-<outboxID>". A redelivery of the
// same row therefore carries the same id, and a consumer that has already
// acted on that row can recognise the duplicate and drop it.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// DispatchExchange is the topic exchange every doorbell is published
	// to. Durable so a broker restart does not orphan the bindings.
	DispatchExchange = "dispatch"

	// dispatchQueuePrefix namespaces the per-doorbell queues.
	dispatchQueuePrefix = "dispatch."

	// doorbellMessageIDPrefix tags a doorbell's message id so a consumer
	// can tell a doorbell from other traffic and derive the outbox row.
	doorbellMessageIDPrefix = "jobq-"

	// doorbellMaxLen caps a doorbell queue. drop-head sheds the oldest
	// signal when it is full: a wake that has not been consumed in time is
	// the least valuable one, and the consumer re-reads the job store on
	// its next poll anyway.
	doorbellMaxLen = 100

	// doorbellTTL is how long an unconsumed doorbell survives (ms). After
	// this the signal expires rather than piling up behind the consumer.
	doorbellTTL = 3600000
)

// ErrDoorbellTimeout is returned by WaitDoorbell when no doorbell arrives
// within the timeout. It is a sentinel so callers can errors.Is it without
// matching on message text.
var ErrDoorbellTimeout = errors.New("dispatch: doorbell wait timed out")

// QueueName returns the dispatch queue name for a key. Every doorbell
// queue is namespaced under "dispatch." so the whole set is visible at a
// glance in the broker and can be policy-scoped as one group.
func QueueName(key string) string { return dispatchQueuePrefix + key }

// DoorbellKey builds the routing/queue key for a doorbell: "<pool>.<affinity>".
// The pool names the worker class (e.g. "brain", "cap"); the affinity names
// what the job is bound to (e.g. a location, a device, an agent). Callers
// pass the two halves separately so the dot separator lives in exactly one
// place.
func DoorbellKey(pool, affinity string) string { return pool + "." + affinity }

// DoorbellMessageID returns the message id for a doorbell produced by
// outbox row outboxID: "jobq-<outboxID>". Two publishes for the same row
// carry the same id, which is what makes redelivery idempotent.
func DoorbellMessageID(outboxID int64) string {
	return doorbellMessageIDPrefix + fmt.Sprintf("%d", outboxID)
}

// doorbellPayload is the body of a doorbell message. It is intentionally
// minimal — enough for a consumer to log which row woke it and to dedupe —
// never the job itself.
type doorbellPayload struct {
	JobID    string `json:"job_id"`
	OutboxID int64  `json:"outbox_id"`
}

// doorbellChannel is the slice of *amqp.Channel the doorbell helpers use.
// *amqp.Channel satisfies it, so the exported functions below take the
// concrete type the rest of the package passes around; the unexported
// cores take this interface so the contract can be tested without a broker.
type doorbellChannel interface {
	QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error)
	QueueBind(name, key, exchange string, noWait bool, args amqp.Table) error
	PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error
	ConsumeWithContext(ctx context.Context, queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error)
}

// doorbellArgs are the queue arguments that bound a doorbell queue: a hard
// length cap with drop-head overflow and a message TTL. Kept as one function
// so the declare path and the test assert the exact same table.
func doorbellArgs() amqp.Table {
	return amqp.Table{
		"x-max-length":  int64(doorbellMaxLen),
		"x-overflow":    "drop-head",
		"x-message-ttl": int64(doorbellTTL),
	}
}

// DeclareDoorbellQueue declares the drop-head doorbell queue for key and
// binds it to DispatchExchange with routing key "<key>", returning the queue
// name. The queue is durable (a broker restart must not lose the binding),
// non-exclusive and non-auto-deleted, and carries the x-max-length /
// x-overflow=drop-head / x-message-ttl arguments so a backlog can never grow
// without bound. DispatchExchange must already exist (see
// EnsureDispatchExchange).
func DeclareDoorbellQueue(ch *amqp.Channel, key string) (string, error) {
	return declareDoorbellQueue(ch, key)
}

func declareDoorbellQueue(ch doorbellChannel, key string) (string, error) {
	name := QueueName(key)
	if _, err := ch.QueueDeclare(name, true, false, false, false, doorbellArgs()); err != nil {
		return "", fmt.Errorf("dispatch: declare %s: %w", name, err)
	}
	// Synchronous bind (noWait=false): a doorbell published before the bind
	// is registered would be unroutable and silently dropped.
	if err := ch.QueueBind(name, key, DispatchExchange, false, nil); err != nil {
		return "", fmt.Errorf("dispatch: bind %s: %w", name, err)
	}
	return name, nil
}

// EnsureDispatchExchange declares DispatchExchange as a durable topic
// exchange (idempotent). The relay calls this once at start-up; consumers
// that only bind to an existing exchange need not.
func EnsureDispatchExchange(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(DispatchExchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("dispatch: declare exchange: %w", err)
	}
	return nil
}

// PublishDoorbell publishes one persistent doorbell for key with routing
// key "<key>" and message id "jobq-<outboxID>", so a redelivery of the same
// outbox row is idempotent. The body carries the job id and outbox id — the
// signal, not the work. It does not wait for a broker confirm: a doorbell is
// a hint, and the consumer re-reads the job store on its next poll if this
// one is ever lost.
func PublishDoorbell(ch *amqp.Channel, key string, outboxID int64, jobID string) error {
	return publishDoorbell(context.Background(), ch, key, outboxID, jobID)
}

func publishDoorbell(ctx context.Context, ch doorbellChannel, key string, outboxID int64, jobID string) error {
	body, err := json.Marshal(doorbellPayload{JobID: jobID, OutboxID: outboxID})
	if err != nil {
		return fmt.Errorf("dispatch: marshal %s: %w", key, err)
	}
	msg := amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    DoorbellMessageID(outboxID),
		Body:         body,
	}
	if err := ch.PublishWithContext(ctx, DispatchExchange, key, false, false, msg); err != nil {
		return fmt.Errorf("dispatch: publish %s: %w", key, err)
	}
	return nil
}

// WaitDoorbell consumes exactly one message from queue and returns its
// message id ("jobq-<outboxID>"), or ErrDoorbellTimeout if none arrives
// within timeout. The consumer is set up with autoAck and noWait so a
// delivered doorbell is acknowledged immediately — the signal is a hint, and
// the consumer fetches the real work from the job store. A timeout closes the
// consumer so the channel does not leak a subscription.
func WaitDoorbell(ch *amqp.Channel, queue string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return waitDoorbell(ctx, ch, queue)
}

func waitDoorbell(ctx context.Context, ch doorbellChannel, queue string) (string, error) {
	dels, err := ch.ConsumeWithContext(ctx, queue, "", true, false, false, false, nil)
	if err != nil {
		return "", fmt.Errorf("dispatch: consume %s: %w", queue, err)
	}
	select {
	case d, ok := <-dels:
		if !ok {
			// Consumer channel closed (broker dropped it): treat as a miss
			// rather than a spurious success.
			return "", ErrDoorbellTimeout
		}
		return d.MessageId, nil
	case <-ctx.Done():
		return "", ErrDoorbellTimeout
	}
}
