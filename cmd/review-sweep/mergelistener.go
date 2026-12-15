package main

// The merge listener: review-sweep also watches the GitHub merge events
// (the same github.pull_request stream cmd/repo-refresh-listener consumes,
// published by cmd/github-bridge onto the "events" exchange). When a PR
// merges into main, the merge counts as the review approval
// (Nathan, 2026-12-12): internal/reviewmerge settles the PR's review
// record and wakes any author job parked on the PR's review corr, so a
// merge without a review response triggers exactly what the response
// would have.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewmerge"
)

// mergeQueue is the listener's durable queue on the events exchange.
const mergeQueue = "review-merge-github"

// runMergeListener blocks consuming merge events until ctx is done. It
// follows cmd/repo-refresh-listener's wiring: declare the exchange, one
// queue bound to github.pull_request, prefetch 1, ack on success, requeue
// on a settle failure, reject unparseable bodies.
func runMergeListener(ctx context.Context, settler reviewmerge.Settler) error {
	rabbitURL := envOr("RABBITMQ_URL", "amqp://localhost:5672")
	conn, err := amqp.Dial(rabbitURL)
	if err != nil {
		return fmt.Errorf("dial rabbitmq: %w", err)
	}
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	defer ch.Close()

	if err := ch.ExchangeDeclare("events", "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare events exchange: %w", err)
	}
	args := amqp.Table{
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": "dead." + mergeQueue,
	}
	if _, err := ch.QueueDeclare(mergeQueue, true, false, false, false, args); err != nil {
		return fmt.Errorf("declare queue: %w", err)
	}
	if err := ch.QueueBind(mergeQueue, "github.pull_request", "events", false, nil); err != nil {
		return fmt.Errorf("bind queue: %w", err)
	}
	if err := ch.Qos(1, 0, false); err != nil {
		return fmt.Errorf("qos: %w", err)
	}
	msgs, err := ch.Consume(mergeQueue, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume: %w", err)
	}

	log.Printf("review-sweep: merge listener ready (queue %s): a merge counts as the review approval", mergeQueue)
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-msgs:
			if !ok {
				log.Println("review-sweep: merge listener: channel closed")
				return nil
			}
			var e reviewmerge.Event
			if err := json.Unmarshal(d.Body, &e); err != nil {
				log.Printf("review-sweep: merge listener: parse event: %v", err)
				d.Nack(false, false) // reject, don't requeue
				continue
			}
			if !reviewmerge.ShouldSettle(e) {
				d.Ack(false)
				continue
			}
			out, err := settler.Settle(e.Number)
			if err != nil {
				log.Printf("review-sweep: merge listener: settle PR %d: %v", e.Number, err)
				// Bad PR number (<=0) is a malformed event, not a transient
				// failure — reject it instead of requeueing to avoid an
				// infinite loop. Transient failures (I/O, store errors) still
				// requeue.
				if e.Number <= 0 {
					d.Nack(false, false) // reject, don't requeue
				} else {
					d.Nack(false, true) // requeue on failure
				}
				continue
			}
			log.Printf("review-sweep: merge listener: PR %d merged — review settled (record: settled=%v already=%v), results %v, woken %v",
				e.Number, out.RecordSettled, out.RecordAlready, out.Results, out.Woken)
			d.Ack(false)
		}
	}
}