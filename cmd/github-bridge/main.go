// github-bridge receives GitHub webhook events and publishes them to
// the RabbitMQ "events" exchange for event-driven repo refreshes.
//
// Environment:
//
//	GITHUB_BRIDGE_LISTEN      listen address (default ":8103")
//	GITHUB_BRIDGE_SECRET_FILE webhook HMAC secret file (required)
//	RABBITMQ_URL              RabbitMQ URL (default amqp://localhost:5672)
//
// The bridge publishes every webhook event it receives with routing key
// "github.<event_type>" (e.g. github.pull_request, github.push). Downstream
// consumers filter for what they need (e.g. repo-refresh-listener watches
// github.pull_request with action=closed and merged=true for repo refreshes).
//
// Publishes are persistent (broker-queued) and confirm-waited, and carry the
// webhook's X-GitHub-Delivery id as the AMQP MessageId so consumers can
// dedupe redeliveries. The routing key and the raw payload body are the wire
// contract with repo-refresh, review-sweep and the plugin queues: they must
// not change.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "github-bridge")

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	listen := envOr("GITHUB_BRIDGE_LISTEN", ":8103")
	secretFile := envOr("GITHUB_BRIDGE_SECRET_FILE", "/home/agent/.config/jarvis/github-webhook-secret")
	rabbitURL := envOr("RABBITMQ_URL", "amqp://localhost:5672")

	// Load webhook secret
	secret, err := os.ReadFile(secretFile)
	if err != nil {
		return fmt.Errorf("read webhook secret %s: %w", secretFile, err)
	}
	secret = []byte(strings.TrimSpace(string(secret)))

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

	log.Info("github-bridge ready", "listen", listen, "exchange", "events")

	mux := http.NewServeMux()
	mux.HandleFunc("/webhook/github", githubWebhook(log, secret, amqpPublisher{conn: conn}))

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "ok\n")
	})

	// Start server
	server := &http.Server{
		Addr:         listen,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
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

	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "err", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Warn("shutdown", "err", err)
	}

	return nil
}

// eventPublisher publishes one webhook event to the events exchange. The
// amqp implementation waits for the broker's confirm; the test fake records
// what was published.
type eventPublisher interface {
	publish(ctx context.Context, routingKey string, pub amqp.Publishing) error
}

// amqpPublisher publishes on a dedicated channel per event in confirm mode
// and blocks until the broker acks (or the 10s ceiling / ctx fires) — the
// same pattern as queue.PublishLoopEvent. A github event that the broker did
// not take must not be reported as delivered, so publish returns an error and
// the handler answers 500 (GitHub retries the webhook).
type amqpPublisher struct {
	conn *amqp.Connection
}

func (p amqpPublisher) publish(ctx context.Context, routingKey string, pub amqp.Publishing) error {
	ch, err := p.conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	defer ch.Close()
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("confirm mode: %w", err)
	}
	confirms := make(chan amqp.Confirmation, 1)
	ch.NotifyPublish(confirms)
	if err := ch.PublishWithContext(ctx, "events", routingKey, false, false, pub); err != nil {
		return fmt.Errorf("publish %s: %w", routingKey, err)
	}
	select {
	case cf := <-confirms:
		if !cf.Ack {
			return fmt.Errorf("broker nacked %s", routingKey)
		}
	case <-time.After(10 * time.Second):
		return fmt.Errorf("timed out waiting for confirm of %s", routingKey)
	case <-ctx.Done():
		return fmt.Errorf("waiting for confirm of %s: %w", routingKey, ctx.Err())
	}
	return nil
}

// githubWebhook is the POST /webhook/github handler: verify the HMAC, then
// publish the raw payload to the events exchange under routing key
// github.<event_type>, with persistent delivery and the webhook's
// X-GitHub-Delivery id as the AMQP MessageId so redeliveries are dedupable.
// The routing key and the body are the wire contract with the downstream
// consumers (repo-refresh-listener, review-sweep, the plugin queues) and must
// stay exactly as they are.
func githubWebhook(log *slog.Logger, secret []byte, pub eventPublisher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Read body
		body, err := io.ReadAll(r.Body)
		if err != nil {
			log.Warn("read body", "err", err)
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		defer r.Body.Close()

		// Verify HMAC
		signature := r.Header.Get("X-Hub-Signature-256")
		if signature == "" {
			log.Warn("missing X-Hub-Signature-256")
			http.Error(w, "missing signature", http.StatusBadRequest)
			return
		}

		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))

		if !hmac.Equal([]byte(signature), []byte(expected)) {
			log.Warn("invalid signature")
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}

		// Parse event type
		eventType := r.Header.Get("X-GitHub-Event")
		if eventType == "" {
			log.Warn("missing X-GitHub-Event header")
			http.Error(w, "missing event type", http.StatusBadRequest)
			return
		}

		// Parse payload (minimal — validate the JSON, the body itself is
		// published verbatim)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			log.Warn("parse payload", "err", err)
			http.Error(w, "parse error", http.StatusBadRequest)
			return
		}

		// Publish to the events exchange: persistent, confirm-waited, with
		// the delivery id as the message id.
		routingKey := "github." + eventType
		deliveryID := r.Header.Get("X-GitHub-Delivery")
		err = pub.publish(r.Context(), routingKey, amqp.Publishing{
			ContentType:  "application/json",
			Body:         body,
			DeliveryMode: amqp.Persistent,
			MessageId:    deliveryID,
			Timestamp:    time.Now(),
		})
		if err != nil {
			log.Error("publish event", "type", eventType, "err", err)
			http.Error(w, "publish error", http.StatusInternalServerError)
			return
		}

		log.Info("published event", "type", eventType, "routing_key", routingKey, "delivery_id", deliveryID)
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "ok\n")
	}
}