// Package queue provides an AMQP consumer that reads from the voice, fix,
// image, coding, and background queues.
package queue

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Handler is called with each delivered job message.
// Return an error to nack the message; the worker decides whether to requeue.
// Return ErrQueuePaused to leave the message unacknowledged (it stays pending
// in RabbitMQ until the queue is unpaused and the consumer reprocesses it).
type Handler func(Message) error

// ErrQueuePaused is returned by the handler when a queue is paused by the
// priority scheduler. The consumer leaves the message unacked so it remains
// pending rather than being discarded.
var ErrQueuePaused = fmt.Errorf("queue paused")

// ErrApprovalDenied is returned by the handler when a job's estimated cost
// exceeds the approval threshold. The consumer leaves the message unacked so
// it stays pending until manually approved via the dashboard or Discord.
var ErrApprovalDenied = fmt.Errorf("approval denied: estimated cost exceeds threshold")

// Consumer manages concurrent consumers on the managed queues with manual ack and QoS.
type Consumer struct {
	conn    *Conn
	handler Handler
	// running tracks whether the consumer loop is active.
	running atomic.Bool
	// deliveries holds the channels from Queue.Consume per queue.
	deliveries map[string]<-chan amqp.Delivery
	// mu serializes resubscribe: all queues share the one channel Start
	// opened, and amqp091 channels are not safe for concurrent use.
	mu sync.Mutex
}

// NewConsumer creates a consumer that will read from all managed queues.
func NewConsumer(conn *Conn, handler Handler) *Consumer {
	return &Consumer{conn: conn, handler: handler, deliveries: map[string]<-chan amqp.Delivery{}}
}

// Start declares queues, sets QoS prefetch=1, and begins consuming on each queue.
func (c *Consumer) Start() error {
	ch := c.conn.Channel()

	// Declare queues (idempotent). Args must match rabbitmq/definitions.json
	// or RabbitMQ closes the channel (PRECONDITION_FAILED → 504).
	for _, q := range AllQueues[:] {
		if _, err := ch.QueueDeclare(q, true, false, false, false, queueDeclareArgs(q)); err != nil {
			return fmt.Errorf("declare queue %s: %w", q, err)
		}
		// Bind to the tasks exchange with the appropriate routing key.
		// Synchronous (noWait=false): a noWait bind returns before the
		// broker registers the binding, so an early publish from another
		// channel of the same connection would be dropped as unroutable.
		routingKey := q + ".#"
		if err := ch.QueueBind(q, routingKey, c.conn.Exchange(), false, nil); err != nil {
			return fmt.Errorf("bind %s to %s: %w", q, c.conn.Exchange(), err)
		}
	}

	// Consume each queue with prefetch=1.
	for _, q := range AllQueues {
		if err := ch.Qos(1, 0, false); err != nil {
			return fmt.Errorf("qos on %s: %w", q, err)
		}
		dels, err := ch.Consume(q, "", false, false, false, false, nil)
		if err != nil {
			return fmt.Errorf("consume %s: %w", q, err)
		}
		c.deliveries[q] = dels
	}

	c.running.Store(true)

	// Start a goroutine per queue.
	for _, q := range AllQueues {
		go c.consumeLoop(q, c.deliveries[q])
	}

	log.Printf("consumer: listening on %s", strings.Join(AllQueues, ", "))
	return nil
}

// queueDeclareArgs matches rabbitmq/definitions.json. A declare with nil
// args against an existing x-max-priority queue fails and kills the
// worker. x-max-priority (not x-priority) is the argument that makes
// RabbitMQ treat a classic queue as a priority queue; its value is the
// highest per-message priority the queue accepts. RabbitMQ stores these
// as AMQP long (int64), not int32.
func queueDeclareArgs(name string) amqp.Table {
	switch name {
	case VoiceQueue:
		return amqp.Table{"x-max-priority": int64(10)}
	case ImageQueue:
		// 10: the image queue is a priority queue like voice — publishers
		// order pending generations (e.g. a requested avatar ahead of
		// batched bench prompts) within the queue.
		return amqp.Table{"x-max-priority": int64(10)}
	case CodingQueue:
		return amqp.Table{"x-max-priority": int64(5)}
	case BackgroundQueue:
		// 10 (not 1): B1 publishes plan_epic jobs at PlanEpicPriority (10),
		// the front of the background queue, and RabbitMQ rejects a publish
		// whose priority exceeds the queue's x-max-priority. Normal background
		// jobs still publish at priority 1, so they line up behind plans.
		return amqp.Table{"x-max-priority": int64(10)}
	default:
		return nil
	}
}

// Stop signals the consumer to shut down.
func (c *Consumer) Stop() {
	c.running.Store(false)
}

func (c *Consumer) consumeLoop(queueName string, dels <-chan amqp.Delivery) {
	log.Printf("consumer: goroutine started for %s", queueName)
	for {
		if !c.running.Load() {
			log.Printf("consumer: goroutine stopping for %s", queueName)
			return
		}
		del, ok := <-dels
		if !ok {
			// A closed deliveries channel means the broker connection died
			// (restart, network drop) — or Stop ran. Without re-subscribing
			// the consumer goes silent and the queue is never consumed again
			// (2026-11-22: RabbitMQ restarted, the five goroutines exited,
			// and a background job sat undelivered for a week).
			if !c.running.Load() {
				log.Printf("consumer: goroutine stopping for %s", queueName)
				return
			}
			log.Printf("consumer: deliveries channel closed for %s", queueName)
			if nd := c.resubscribe(queueName); nd != nil {
				dels = nd
				continue
			}
			time.Sleep(reconnectBackoff)
			continue
		}
		if err := c.handleOne(queueName, del); err != nil {
			log.Printf("consumer: %s: %v", queueName, err)
		}
	}
}

// resubscribe re-establishes this queue's subscription after the broker
// connection died. It returns the new deliveries channel, or nil while the
// broker is still down (the caller backs off and retries). Serialized on
// c.mu: all queues share the one channel Start opened (the broker-wide
// prefetch=1 is the point), so five goroutines re-declaring on it at once
// would interleave frames and trip the AMQP protocol.
func (c *Consumer) resubscribe(queueName string) <-chan amqp.Delivery {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running.Load() {
		return nil
	}
	if err := c.conn.Reconnect(); err != nil {
		log.Printf("consumer: %s: reconnect failed: %v", queueName, err)
		return nil
	}
	ch := c.conn.Channel()
	if ch == nil || ch.IsClosed() {
		log.Printf("consumer: %s: no channel after reconnect", queueName)
		return nil
	}
	if _, err := ch.QueueDeclare(queueName, true, false, false, false, queueDeclareArgs(queueName)); err != nil {
		log.Printf("consumer: %s: declare after reconnect: %v", queueName, err)
		return nil
	}
	if err := ch.QueueBind(queueName, queueName+".#", c.conn.Exchange(), false, nil); err != nil {
		log.Printf("consumer: %s: bind after reconnect: %v", queueName, err)
		return nil
	}
	if err := ch.Qos(1, 0, false); err != nil {
		log.Printf("consumer: %s: qos after reconnect: %v", queueName, err)
		return nil
	}
	dels, err := ch.Consume(queueName, "", false, false, false, false, nil)
	if err != nil {
		log.Printf("consumer: %s: consume after reconnect: %v", queueName, err)
		return nil
	}
	c.deliveries[queueName] = dels
	log.Printf("consumer: %s: re-subscribed after reconnect", queueName)
	return dels
}

func (c *Consumer) handleOne(queueName string, del amqp.Delivery) error {
	msg, err := DecodeMessage(del.Body)
	if err != nil {
		del.Nack(false, false)
		return fmt.Errorf("decode from %s: %w", queueName, err)
	}

	log.Printf("consumer: %s → job %s (type=%s, source=%s)", queueName, msg.ID, msg.Type, msg.Source)

	if err := c.handler(msg); err != nil {
		if err == ErrQueuePaused {
			// Leave unacked — message stays pending in RabbitMQ.
			return nil
		}
		if err == ErrApprovalDenied {
			// Leave unacked — message stays pending for manual approval.
			return nil
		}
		del.Nack(false, false) // do not requeue on handler error
		return fmt.Errorf("job %s: %w", msg.ID, err)
	}

	del.Ack(false)
	log.Printf("consumer: job %s acknowledged", msg.ID)
	return nil
}
