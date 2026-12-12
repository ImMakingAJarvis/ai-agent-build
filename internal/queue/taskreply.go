// The per-task reply queue (taskreplies.<job-id>) is the per-task result
// channel of a loop task's capability ops (ELR-1, M6.4a): a capability
// worker publishes the Result to the task's own queue directly (the
// request's reply_to property), so it lands on the task's own loopd
// consumer instead of a switchboard flow queue (flow.go), which the
// task would only see after a wake and a round.
//
// Unlike flow and cap queues the queue is never bound to the tasks
// exchange: it is reachable only by name (a publish on the default
// exchange with the queue name as routing key), so only the task's own
// consumer sees it. It is durable and carries the dead-letter args
// (dlx.go) like every other queue in this package: a message that is
// rejected, or fails past the delivery budget, lands on the dead queue
// with a reason instead of vanishing.
package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// TaskReplyQueue is the per-task reply queue: "taskreplies.<job-id>". Capability workers publish the Result to it directly (the reply_to property); the queue is never bound to the tasks exchange — only the task's own consumer sees it.
func TaskReplyQueue(jobID string) string { return "taskreplies." + jobID }

// EnsureTaskReplyQueue declares the task's reply queue (durable, with
// the dead-letter args — see dlx.go) but WITHOUT a QueueBind: a
// capability worker publishes the Result to the queue by name, so an
// exchange binding would only expose it to other consumers. An empty
// jobID is an error — the name "taskreplies." would never match a real
// task, so it is refused before touching the broker. Re-declaring with
// identical args is a no-op, safe to call on every publish; a queue
// declared with different args is migrated by declareWithDLX when it
// holds nothing.
func (c *Conn) EnsureTaskReplyQueue(ctx context.Context, jobID string) error {
	if jobID == "" {
		return errors.New("taskreplies: empty job id")
	}
	name := TaskReplyQueue(jobID)
	if err := c.EnsureDLX(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := c.declareWithDLX(name); err != nil {
		return fmt.Errorf("%s: declare: %w", name, err)
	}
	return nil
}

// ConsumeTaskReplies consumes the task's reply queue with manual ack
// and prefetch 1, the exact contract of ConsumeLoopEvents (loopevents.go):
// for each delivery it decodes the body with DecodeResult — a body that
// does not decode is rejected without requeue (it dead-letters with a
// reason; requeuing it would loop forever on the same bad body) — and
// calls handle. When handle returns nil the delivery is acked; when it
// returns an error the shared delivery budget (dlx.go) decides, the
// same way the cap worker does: under MaxAttempts the copy is
// republished with the x-attempts header bumped — confirmed by the
// broker before the failed delivery is acked, so the message cannot be
// lost — and at the budget the delivery is rejected without requeue,
// which dead-letters it (reason "rejected"). It returns nil when ctx is
// done, an error when the delivery channel closes (the queue is durable,
// the caller reconnects).
func (c *Conn) ConsumeTaskReplies(ctx context.Context, jobID string, handle func(Result) error) error {
	if jobID == "" {
		return errors.New("taskreplies: empty job id")
	}
	name := TaskReplyQueue(jobID)
	if err := c.EnsureTaskReplyQueue(ctx, jobID); err != nil {
		return err
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("%s: consume: %w", name, err)
	}
	defer ch.Close()
	if err := ch.Qos(1, 0, true); err != nil {
		return fmt.Errorf("%s: qos: %w", name, err)
	}
	tag := fmt.Sprintf("taskreplies-%d", time.Now().UnixNano())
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
			c.handleTaskReply(ctx, del, handle)
		}
	}
}

// handleTaskReply applies the delivery contract to one taskreplies
// message: decode (an undecodable body is rejected without requeue),
// then the handler — nil acks the delivery, an error burns an attempt.
func (c *Conn) handleTaskReply(ctx context.Context, del amqp.Delivery, handle func(Result) error) {
	res, err := DecodeResult(del.Body)
	if err != nil {
		del.Nack(false, false) // undecodable: reject without requeue -> DLX
		return
	}
	if err := handle(res); err != nil {
		c.retryOrDeadLetter(ctx, del, err)
		return
	}
	del.Ack(false)
}
