// question.merges is the switchboard's durable copy of the GitHub pull
// request events (published by cmd/github-poller): the merge of a PR settles
// the job questions that wait for it (agentjob.Store.PRMerged). One queue
// serves every waiting job; what each waits for is in its question file, so
// a settled question leaves nothing on the broker to clean up.
package queue

import (
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"
)

// QuestionMergesQueue is bound to the events exchange on github.pull_request.
const QuestionMergesQueue = "question.merges"

// EnsureQuestionMergesQueue declares and binds the queue; repeating it is a
// no-op.
func (c *Conn) EnsureQuestionMergesQueue() error {
	if err := c.EnsureDLX(); err != nil {
		return fmt.Errorf("question.merges: %w", err)
	}
	if err := c.declareWithDLX(QuestionMergesQueue); err != nil {
		return fmt.Errorf("question.merges: declare: %w", err)
	}
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("question.merges: %w", err)
	}
	defer ch.Close()
	// The publisher may not have started yet on a new broker.
	if err := ch.ExchangeDeclare(EventsExchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("question.merges: declare exchange: %w", err)
	}
	if err := ch.QueueBind(QuestionMergesQueue, "github.pull_request", EventsExchange, false, nil); err != nil {
		return fmt.Errorf("question.merges: bind: %w", err)
	}
	return nil
}

// DrainQuestionMerges hands every queued event to handle and acks it. The
// first handle error puts that event back and ends the pass, so the next
// pass retries it.
func (c *Conn) DrainQuestionMerges(handle func(d amqp.Delivery) error) error {
	ch, err := c.NewChannel()
	if err != nil {
		return fmt.Errorf("question.merges: %w", err)
	}
	defer ch.Close()
	for {
		d, ok, err := ch.Get(QuestionMergesQueue, false)
		if err != nil {
			return fmt.Errorf("question.merges: get: %w", err)
		}
		if !ok {
			return nil
		}
		if err := handle(d); err != nil {
			d.Nack(false, true)
			return err
		}
		if err := d.Ack(false); err != nil {
			return fmt.Errorf("question.merges: ack: %w", err)
		}
	}
}
