// repo-refresh-listener consumes GitHub pull_request events from RabbitMQ
// and triggers jarvis-repo-refresh when a PR merges into main.
//
// Environment:
//
//	RABBITMQ_URL           RabbitMQ URL (default amqp://localhost:5672)
//	REPO_REFRESH_SCRIPT   path to jarvis-repo-refresh (default /usr/local/bin/jarvis-repo-refresh)
//
// This listener watches for github.pull_request events with action=closed
// and merged=true on the base branch "main". The queue is drained per run:
// when a merge arrives it waits until no new event has arrived for
// REFRESH_SETTLE (default 30s, at most REFRESH_SETTLE_MAX, default 5m),
// takes every event queued meanwhile, and runs the refresh script ONCE for
// the whole batch. The script deploys everything up to origin/main, so one
// run covers every merge in the batch. The 5-minute jarvis-repo-refresh
// timer keeps running as the backstop.
//
// A dead broker connection is re-subscribed in-process: the unit runs
// Restart=on-failure, so a clean exit on a closed channel left the service
// dead until a human restarted it (2026-12-21: dead from 06:58 to 12:52).
//
//	REFRESH_SETTLE        quiet time before a batch runs (Go duration, default 30s)
//	REFRESH_SETTLE_MAX    longest a batch waits after its first event (default 5m)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// reconnectBackoff is how long a failed subscribe or a lost subscription waits
// before trying again — the same 5 s internal/queue uses, so a broker restart
// costs one missed delivery window at most (the queue is durable, so the
// events wait in it rather than being lost).
const reconnectBackoff = 5 * time.Second

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

type PullRequestEvent struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	PullRequest struct {
		Merged bool `json:"merged"`
		Base   struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Title string `json:"title"`
	} `json:"pull_request"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// shouldRefresh reports whether an event is a merged PR into main — the only
// events worth a refresh. Everything else is acked and dropped.
func shouldRefresh(e PullRequestEvent) bool {
	return e.Action == "closed" && e.PullRequest.Merged && e.PullRequest.Base.Ref == "main"
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "repo-refresh-listener")

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	rabbitURL := envOr("RABBITMQ_URL", "amqp://localhost:5672")
	refreshScript := envOr("REPO_REFRESH_SCRIPT", "/usr/local/bin/jarvis-repo-refresh")
	queueName := "repo-refresh-github"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		log.Info("shutting down")
		cancel()
	}()

	for {
		msgs, closeConn, err := subscribe(rabbitURL, queueName, refreshScript, log)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Warn("subscribe failed, retrying", "err", err, "retry_in", reconnectBackoff)
			if !sleepCtx(ctx, reconnectBackoff) {
				return nil
			}
			continue
		}

		err = consume(ctx, msgs, refreshScript, log)
		closeConn()
		if ctx.Err() != nil {
			log.Info("stopped")
			return nil
		}
		if err != nil {
			log.Warn("subscription lost, reconnecting", "err", err, "retry_in", reconnectBackoff)
			if !sleepCtx(ctx, reconnectBackoff) {
				return nil
			}
		}
	}
}

// subscribe dials the broker and sets up the queue, returning the delivery
// channel and the closure that tears the connection down. The exchange, queue
// and binding are declared idempotently on every attempt, so a reconnect after
// a broker restart lands on the same durable queue.
func subscribe(rabbitURL, queueName, refreshScript string, log *slog.Logger) (<-chan amqp.Delivery, func(), error) {
	noop := func() {}
	conn, err := amqp.Dial(rabbitURL)
	if err != nil {
		return nil, noop, fmt.Errorf("dial rabbitmq: %w", err)
	}
	var closed bool
	closeConn := func() {
		if !closed {
			closed = true
			conn.Close()
		}
	}

	ch, err := conn.Channel()
	if err != nil {
		closeConn()
		return nil, noop, fmt.Errorf("open channel: %w", err)
	}

	// Declare the events exchange (idempotent)
	if err := ch.ExchangeDeclare(
		"events", // name
		"topic",  // type
		true,     // durable
		false,    // auto-deleted
		false,    // internal
		false,    // no-wait
		nil,      // arguments
	); err != nil {
		closeConn()
		return nil, noop, fmt.Errorf("declare events exchange: %w", err)
	}

	args := amqp.Table{
		"x-dead-letter-exchange":    "", // default exchange
		"x-dead-letter-routing-key": "dead.repo-refresh-github",
	}
	if _, err := ch.QueueDeclare(
		queueName, // name
		true,      // durable
		false,     // delete when unused
		false,     // exclusive
		false,     // no-wait
		args,      // arguments
	); err != nil {
		closeConn()
		return nil, noop, fmt.Errorf("declare queue: %w", err)
	}

	// Bind to events exchange on github.pull_request
	if err := ch.QueueBind(
		queueName,             // queue name
		"github.pull_request", // routing key
		"events",              // exchange
		false,                 // no-wait
		nil,                   // arguments
	); err != nil {
		closeConn()
		return nil, noop, fmt.Errorf("bind queue: %w", err)
	}

	// Prefetch a whole batch: the drain takes every queued event at once.
	if err := ch.Qos(batchPrefetch, 0, false); err != nil {
		closeConn()
		return nil, noop, fmt.Errorf("qos: %w", err)
	}

	msgs, err := ch.Consume(
		queueName, // queue
		"",        // consumer tag (auto-generated)
		false,     // auto-ack
		false,     // exclusive
		false,     // no-local
		false,     // no-wait
		nil,       // arguments
	)
	if err != nil {
		closeConn()
		return nil, noop, fmt.Errorf("consume: %w", err)
	}

	log.Info("repo-refresh-listener ready", "queue", queueName, "script", refreshScript)
	return msgs, closeConn, nil
}

// consume drains deliveries in batches until the context is cancelled
// (returns nil, a graceful stop) or the broker closes the channel (returns an
// error, so the caller re-subscribes).
func consume(ctx context.Context, msgs <-chan amqp.Delivery, refreshScript string, log *slog.Logger) error {
	lost := errors.New("deliveries channel closed (broker connection lost)")
	settle := durEnv("REFRESH_SETTLE", 30*time.Second)
	settleMax := durEnv("REFRESH_SETTLE_MAX", 5*time.Minute)
	for {
		var first amqp.Delivery
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-msgs:
			if !ok {
				return lost
			}
			first = d
		}
		batch, open := collect(ctx, first, msgs, settle, settleMax)
		handleBatch(ctx, log, batch, func() error {
			cmd := exec.CommandContext(ctx, refreshScript)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		})
		if !open {
			return lost
		}
	}
}

// sleepCtx waits d or until ctx is cancelled, reporting whether the wait
// finished (false means the listener is shutting down and should stop).
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// batchPrefetch is how many unacked events one batch may hold.
const batchPrefetch = 200

func durEnv(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	return def
}

// collect returns first plus every delivery that arrives before the queue
// has been quiet for settle, capped at settleMax after first (and at
// batchPrefetch deliveries). open is false when msgs closed meanwhile.
func collect(ctx context.Context, first amqp.Delivery, msgs <-chan amqp.Delivery, settle, settleMax time.Duration) (batch []amqp.Delivery, open bool) {
	batch = []amqp.Delivery{first}
	deadline := time.NewTimer(settleMax)
	defer deadline.Stop()
	quiet := time.NewTimer(settle)
	defer quiet.Stop()
	for len(batch) < batchPrefetch {
		select {
		case <-ctx.Done():
			return batch, true
		case <-deadline.C:
			return batch, true
		case <-quiet.C:
			return batch, true
		case d, ok := <-msgs:
			if !ok {
				return batch, false
			}
			batch = append(batch, d)
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet.Reset(settle)
		}
	}
	return batch, true
}

// classify parses one event: merge is true for a PR merged into main; err
// is set for a body that is not a pull_request event.
func classify(body []byte) (ev PullRequestEvent, merge bool, err error) {
	if err = json.Unmarshal(body, &ev); err != nil {
		return ev, false, err
	}
	return ev, shouldRefresh(ev), nil
}

// handleBatch empties one batch: unparsable events are dead-lettered,
// non-merge events acked, and when the batch holds at least one merge the
// refresh runs once for all of them. A failed refresh requeues the merge
// events (the next batch retries them together).
func handleBatch(ctx context.Context, log *slog.Logger, batch []amqp.Delivery, refresh func() error) (runs int) {
	var merges []amqp.Delivery
	var prs []int
	for _, d := range batch {
		ev, merge, err := classify(d.Body)
		switch {
		case err != nil:
			log.Warn("parse event", "err", err)
			d.Nack(false, false) // reject, don't requeue
		case !merge:
			d.Ack(false)
		default:
			merges = append(merges, d)
			prs = append(prs, ev.Number)
		}
	}
	if len(merges) == 0 {
		return 0
	}
	log.Info("merges detected, triggering one refresh", "prs", prs, "events", len(batch))
	err := refresh()
	for _, d := range merges {
		if err != nil {
			d.Nack(false, true)
		} else {
			d.Ack(false)
		}
	}
	if err != nil {
		log.Error("refresh script failed", "err", err, "prs", prs)
	} else {
		log.Info("refresh complete", "prs", prs)
	}
	return 1
}
