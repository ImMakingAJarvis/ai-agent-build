// repo-refresh-listener consumes GitHub pull_request events from RabbitMQ
// and triggers jarvis-repo-refresh when a PR merges into main.
//
// Environment:
//
//	RABBITMQ_URL           RabbitMQ URL (default amqp://localhost:5672)
//	REPO_REFRESH_SCRIPT   path to jarvis-repo-refresh (default /usr/local/bin/jarvis-repo-refresh)
//
// This listener watches for github.pull_request events with action=closed
// and merged=true on the base branch "main", then executes the repo-refresh
// script. This replaces the unconditional 5-minute timer with event-driven
// refreshes — the stores only update when something actually merged.
//
// A dead broker connection is re-subscribed in-process (reconnectLoop below):
// the unit runs Restart=on-failure, so a clean exit on a closed channel left
// the service dead until a human restarted it (2026-12-21: dead from 06:58 to
// 12:52). The same lesson is recorded in internal/queue/consumer.go.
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
		Merged bool   `json:"merged"`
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

	// Set prefetch to 1 (one at a time)
	if err := ch.Qos(1, 0, false); err != nil {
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

// consume drains deliveries until the context is cancelled (returns nil — a
// graceful stop) or the broker closes the channel (returns an error, so the
// caller re-subscribes). It never returns nil for a closed channel: that clean
// exit is what used to leave the service dead under Restart=on-failure.
func consume(ctx context.Context, msgs <-chan amqp.Delivery, refreshScript string, log *slog.Logger) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-msgs:
			if !ok {
				return errors.New("deliveries channel closed (broker connection lost)")
			}

			var event PullRequestEvent
			if err := json.Unmarshal(d.Body, &event); err != nil {
				log.Warn("parse event", "err", err)
				d.Nack(false, false) // reject, don't requeue
				continue
			}

			// Only refresh on merged PRs to main
			if !shouldRefresh(event) {
				d.Ack(false)
				continue
			}

			log.Info("merge detected, triggering refresh",
				"pr", event.Number,
				"title", event.PullRequest.Title,
				"repo", event.Repository.FullName,
			)

			// Execute the refresh script
			cmd := exec.CommandContext(ctx, refreshScript)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr

			if err := cmd.Run(); err != nil {
				log.Error("refresh script failed", "err", err)
				d.Nack(false, true) // requeue on failure
			} else {
				log.Info("refresh complete")
				d.Ack(false)
			}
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