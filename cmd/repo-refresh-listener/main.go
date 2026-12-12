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
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	amqp "github.com/rabbitmq/amqp091-go"
)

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

	// Connect to RabbitMQ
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

	// Declare the events exchange (idempotent)
	err = ch.ExchangeDeclare(
		"events", // name
		"topic",  // type
		true,     // durable
		false,    // auto-deleted
		false,    // internal
		false,    // no-wait
		nil,      // arguments
	)
	if err != nil {
		return fmt.Errorf("declare events exchange: %w", err)
	}

	queueName := "repo-refresh-github"
	args := amqp.Table{
		"x-dead-letter-exchange":    "", // default exchange
		"x-dead-letter-routing-key": "dead.repo-refresh-github",
	}

	_, err = ch.QueueDeclare(
		queueName, // name
		true,      // durable
		false,     // delete when unused
		false,     // exclusive
		false,     // no-wait
		args,      // arguments
	)
	if err != nil {
		return fmt.Errorf("declare queue: %w", err)
	}

	// Bind to events exchange on github.pull_request
	err = ch.QueueBind(
		queueName,             // queue name
		"github.pull_request", // routing key
		"events",              // exchange
		false,                 // no-wait
		nil,                   // arguments
	)
	if err != nil {
		return fmt.Errorf("bind queue: %w", err)
	}

	// Set prefetch to 1 (one at a time)
	err = ch.Qos(1, 0, false)
	if err != nil {
		return fmt.Errorf("qos: %w", err)
	}

	log.Info("repo-refresh-listener ready", "queue", queueName, "script", refreshScript)

	// Start consuming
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
		return fmt.Errorf("consume: %w", err)
	}

	// Graceful shutdown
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
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-msgs:
			if !ok {
				log.Error("channel closed")
				return nil
			}

			var event PullRequestEvent
			err := json.Unmarshal(d.Body, &event)
			if err != nil {
				log.Warn("parse event", "err", err)
				d.Nack(false, false) // reject, don't requeue
				continue
			}

			// Only refresh on merged PRs to main
			if event.Action != "closed" || !event.PullRequest.Merged || event.PullRequest.Base.Ref != "main" {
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