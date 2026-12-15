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
	mux.HandleFunc("/webhook/github", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Read body
		body, err := io.ReadAll(r.Body)
		if err != nil {
			log.Warn("read body", "err", err, "remote", r.RemoteAddr)
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		defer r.Body.Close()

		// delivery (if present) ties a log line to the delivery entry in the
		// GitHub hooks settings page — useful when a delivery fails.
		delivery := r.Header.Get("X-GitHub-Delivery")
		remote := r.RemoteAddr

		// Verify HMAC
		signature := r.Header.Get("X-Hub-Signature-256")
		if signature == "" {
			log.Warn("missing X-Hub-Signature-256", "remote", remote, "delivery", delivery)
			http.Error(w, "missing signature", http.StatusBadRequest)
			return
		}

		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))

		if !hmac.Equal([]byte(signature), []byte(expected)) {
			log.Warn("invalid signature", "remote", remote, "delivery", delivery)
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}

		// Parse event type
		eventType := r.Header.Get("X-GitHub-Event")
		if eventType == "" {
			log.Warn("missing X-GitHub-Event header", "remote", remote, "delivery", delivery)
			http.Error(w, "missing event type", http.StatusBadRequest)
			return
		}

		// Parse payload (minimal — we just need action for pull_request)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			log.Warn("parse payload", "err", err, "remote", remote, "delivery", delivery)
			http.Error(w, "parse error", http.StatusBadRequest)
			return
		}

		// Publish to events exchange
		routingKey := "github." + eventType
		err = ch.PublishWithContext(
			r.Context(),
			"events",   // exchange
			routingKey, // routing key
			false,      // mandatory
			false,      // immediate
			amqp.Publishing{
				ContentType: "application/json",
				Body:        body,
				Timestamp:   time.Now(),
			},
		)
		if err != nil {
			log.Error("publish event", "type", eventType, "err", err, "remote", remote, "delivery", delivery)
			http.Error(w, "publish error", http.StatusInternalServerError)
			return
		}

		log.Info("published event", "type", eventType, "routing_key", routingKey, "remote", remote, "delivery", delivery)
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "ok\n")
	})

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
