// The plugin queues (plan-plugins plan part 1): every plugin gets its own
// durable queue on the events exchange, bound to the routing-key patterns
// its manifest declares (plugin.Manifest.Listens), with the same
// dead-lettering and the same delivery budget as loop.events. One queue
// per plugin means a slow or broken plugin backs up its own messages and
// nothing else: the loop.events queue, the cap queues and the events
// exchange stay clear of it.
//
// The queues are created on demand (EnsurePluginQueue), exactly like the
// loop.events queue (loopevents.go) and a flow queue (flow.go); the
// patterns are re-synced on every start so a manifest edit reaches the
// broker without a manual rabbitmqctl.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// pluginQueuePrefix is the first routing-key/queue segment of a plugin's
// own queue. PluginEvent already publishes to plugin.<id>.<pattern>, so
// the queue name and the routing key share a prefix and a binding on
// "plugin.<id>.#" would catch every plugin — the per-plugin pattern binds
// are what keep the queues apart.
const pluginQueuePrefix = "plugin."

// PluginQueueName is the queue a plugin's deliveries land on: "plugin."+id.
func PluginQueueName(id string) string { return pluginQueuePrefix + id }

// PluginBindingDiff splits the patterns a plugin wants (its manifest)
// against the patterns bound on the previous start. add is what to bind
// now, remove what to unbind now. Both sides are de-duplicated and sorted
// so the diff is stable across runs — the broker holds no list of a
// queue's bindings (AMQP has no such method), so the previous set has to
// be remembered by the host and handed back in.
func PluginBindingDiff(want, have []string) (add, remove []string) {
	for _, p := range dedupeSorted(want) {
		if !containsString(have, p) {
			add = append(add, p)
		}
	}
	for _, p := range dedupeSorted(have) {
		if !containsString(want, p) {
			remove = append(remove, p)
		}
	}
	return add, remove
}

func dedupeSorted(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// EnsurePluginQueue declares the plugin's queue (durable, with the
// dead-letter args — see dlx.go) and binds it to the events exchange on
// every pattern in the manifest. have is the pattern set bound on the
// plugin's previous start (empty on the first): the missing ones are
// bound, the ones the manifest no longer lists are unbound, and they are
// returned as removed so the host can see what went away (unbinding an
// already-removed binding is a no-op, so re-unbinding is safe).
//
// The binds are synchronous, for the same reason as EnsureLoopEventsQueue:
// a noWait bind returns before the broker has registered it, and a
// publish on another channel can race ahead of it.
func (c *Conn) EnsurePluginQueue(id string, patterns, have []string) (removed []string, err error) {
	name := PluginQueueName(id)
	if err := c.EnsureDLX(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := c.declareWithDLX(name); err != nil {
		return nil, fmt.Errorf("%s: declare: %w", name, err)
	}
	add, removed := PluginBindingDiff(patterns, have)
	ch, err := c.NewChannel()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer ch.Close()
	for _, p := range add {
		if err := ch.QueueBind(name, p, EventsExchange, false, nil); err != nil {
			return removed, fmt.Errorf("%s: bind %s: %w", name, p, err)
		}
	}
	for _, p := range removed {
		if err := ch.QueueUnbind(name, p, EventsExchange, nil); err != nil {
			return removed, fmt.Errorf("%s: unbind %s: %w", name, p, err)
		}
	}
	return removed, nil
}

// PublishEventConfirmed publishes e to the events exchange, persistent,
// and returns only once the broker has confirmed it (confirm mode on a
// dedicated channel, a 10s ceiling or ctx, whichever comes first).
//
// EventPublisher.Publish is fire-and-forget by design — a lifecycle event
// that cannot be delivered is logged and dropped. The publishers that must
// not lose an event (board posts, agent events, github-bridge) use this
// instead: an error here means the broker did not take the message, so the
// caller can retry or fail its own operation rather than report success.
func (c *Conn) PublishEventConfirmed(ctx context.Context, e Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("events: marshal: %w", err)
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("events: %w", err)
	}
	defer ch.Close()
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("events: confirm mode: %w", err)
	}
	confirms := make(chan amqp.Confirmation, 1)
	ch.NotifyPublish(confirms)
	pub := amqp.Publishing{
		ContentType:  "application/json",
		Body:         body,
		DeliveryMode: amqp.Persistent,
		Timestamp:    time.Now(),
	}
	key := e.RoutingKey()
	if err := ch.PublishWithContext(ctx, EventsExchange, key, false, false, pub); err != nil {
		return fmt.Errorf("events: publish %s: %w", key, err)
	}
	select {
	case cf := <-confirms:
		if !cf.Ack {
			return fmt.Errorf("events: broker nacked %s", key)
		}
	case <-time.After(10 * time.Second):
		return fmt.Errorf("events: timed out waiting for confirm of %s", key)
	case <-ctx.Done():
		return fmt.Errorf("events: waiting for confirm of %s: %w", key, ctx.Err())
	}
	return nil
}

// ConsumePlugin consumes the plugin's queue with manual ack and the given
// prefetch (0 → 1), calling handle for each event. ch is the channel to
// consume on — the plugin host owns it and closes it when the plugin is
// stopped; nil opens a channel of its own, closed when ctx is done.
//
// The delivery contract is the loop-events one (loopevents.go): an
// undecodable body is rejected without requeue (it dead-letters with the
// reason — requeuing the same bad body would loop forever), handle
// returning nil acks the delivery, and an error burns an attempt through
// the shared budget below: republished with the attempt header bumped
// until MaxAttempts, then dead-lettered. The prefetch is per-consumer
// (not global) so N plugin hosts on one connection do not multiply
// against each other.
func (c *Conn) ConsumePlugin(ctx context.Context, ch *amqp.Channel, id string, prefetch int, handle func(Event) error) error {
	name := PluginQueueName(id)
	if prefetch <= 0 {
		prefetch = 1
	}
	own := ch == nil
	if own {
		var err error
		ch, err = c.NewChannel()
		if err != nil {
			return fmt.Errorf("%s: consume: %w", name, err)
		}
		defer ch.Close()
	}
	if err := ch.Qos(prefetch, 0, false); err != nil {
		return fmt.Errorf("%s: qos: %w", name, err)
	}
	tag := fmt.Sprintf("%s-%d", name, time.Now().UnixNano())
	dels, err := ch.Consume(name, tag, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("%s: consume: %w", name, err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case del, ok := <-dels:
			if !ok {
				return errors.New(name + ": delivery channel closed")
			}
			c.handlePluginDelivery(ctx, del, handle)
		}
	}
}

// handlePluginDelivery applies the delivery contract to one plugin
// delivery: decode (an undecodable body is rejected without requeue),
// then the handler — nil acks, an error burns an attempt.
func (c *Conn) handlePluginDelivery(ctx context.Context, del amqp.Delivery, handle func(Event) error) {
	var ev Event
	if err := json.Unmarshal(del.Body, &ev); err != nil {
		del.Nack(false, false) // undecodable: reject without requeue -> DLX
		return
	}
	if err := handle(ev); err != nil {
		c.RetryOrDeadLetterPlugin(ctx, del)
		return
	}
	del.Ack(false)
}

// RetryOrDeadLetterPlugin burns an attempt on a plugin delivery that the
// handler rejected (the shared delivery budget, dlx.go): under the budget
// the delivery is republished on the plugin's own queue with the attempt
// header bumped — the copy is confirmed by the broker before the failed
// delivery is acked, so the event cannot be lost — and at the budget
// (AttemptCount+1 == MaxAttempts) it is rejected without requeue, which
// dead-letters it (reason "rejected") onto the dead queue instead of
// looping forever. The handler's error is not an input: the budget counts
// attempts, not reasons (a plugin that cannot parse a body and one that
// is down get the same three tries).
func (c *Conn) RetryOrDeadLetterPlugin(ctx context.Context, del amqp.Delivery) {
	// Back on the key it arrived on: that is the pattern this queue is
	// bound for, so the copy comes back to this queue (and to no other
	// plugin's). A delivery with no routing key cannot be re-routed; the
	// confirmed copy is dropped and the original acked rather than lost
	// in a requeue loop.
	c.retryOrDeadLetterOn(ctx, del, EventsExchange, del.RoutingKey)
}

// errLeaveUnacked tells applyRetryBudget that the delivery must be left
// unacked on purpose: the channel closes and the broker requeues it, which
// is the retry we want when the caller's context is already done.
var errLeaveUnacked = errors.New("queue: left unacked")

// retryBroker is the broker-facing seam the shared delivery budget goes
// through, so the budget itself (when a message is dead-lettered and what
// the attempt header becomes) is testable without a broker. connRetry is
// the real implementation; the tests use a recording fake.
type retryBroker interface {
	// republish puts a copy of del back on exchange/routingKey with
	// headers and returns nil only once the broker confirmed it.
	republish(ctx context.Context, del amqp.Delivery, headers amqp.Table, exchange, routingKey string) error
	dead(del amqp.Delivery)    // nack without requeue -> dead-lettered
	requeue(del amqp.Delivery) // nack with requeue -> redelivered here
	ack(del amqp.Delivery)
}

// retryOrDeadLetterOn runs the shared budget for one failed delivery back
// on exchange/routingKey. Both consumers come through here (the plugin
// one above, the loop-events one in loopevents.go).
func (c *Conn) retryOrDeadLetterOn(ctx context.Context, del amqp.Delivery, exchange, routingKey string) {
	applyRetryBudget(ctx, connRetry{c}, del, exchange, routingKey)
}

// applyRetryBudget is the one delivery budget in the package: shared by
// the loop-events consumer (loopevents.go) and the plugin consumers
// (pluginq.go), and the same shape the cap worker has always used.
//
//	AttemptCount(del)+1 >= MaxAttempts -> dead-letter, no republish
//	otherwise                          -> republish with the bumped header
//
// …and a republish that cannot be confirmed requeues the delivery, while
// a context that is already done leaves it unacked (the broker requeues
// it when the channel closes). The error from the handler is not part of
// the decision — the budget counts attempts, not reasons.
func applyRetryBudget(ctx context.Context, b retryBroker, del amqp.Delivery, exchange, routingKey string) {
	if AttemptCount(del)+1 >= MaxAttempts {
		b.dead(del)
		return
	}
	err := b.republish(ctx, del, BumpAttempt(del), exchange, routingKey)
	switch {
	case errors.Is(err, errLeaveUnacked):
		// Leave the delivery unacked: the channel close requeues it.
	case err != nil:
		b.requeue(del)
	default:
		b.ack(del)
	}
}

// connRetry is the retryBroker that talks to the broker: one confirmed
// channel per republish, the same 10s ceiling the flow/loop-event
// publishers use.
type connRetry struct{ c *Conn }

func (r connRetry) republish(ctx context.Context, del amqp.Delivery, headers amqp.Table, exchange, routingKey string) error {
	ch, err := r.c.NewChannel()
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := ch.Confirm(false); err != nil {
		return err
	}
	confirms := make(chan amqp.Confirmation, 1)
	ch.NotifyPublish(confirms)
	pub := amqp.Publishing{
		Body:          del.Body,
		ContentType:   del.ContentType,
		CorrelationId: del.CorrelationId,
		ReplyTo:       del.ReplyTo,
		DeliveryMode:  amqp.Persistent,
		Timestamp:     time.Now(),
		Headers:       headers,
	}
	if err := ch.PublishWithContext(ctx, exchange, routingKey, false, false, pub); err != nil {
		return err
	}
	select {
	case cf := <-confirms:
		if !cf.Ack {
			return errors.New("broker nacked the republish")
		}
	case <-time.After(10 * time.Second):
		return errors.New("timed out waiting for republish confirm")
	case <-ctx.Done():
		return errLeaveUnacked
	}
	return nil
}

func (r connRetry) dead(del amqp.Delivery)    { del.Nack(false, false) }
func (r connRetry) requeue(del amqp.Delivery) { del.Nack(false, true) }
func (r connRetry) ack(del amqp.Delivery)     { del.Ack(false) }
