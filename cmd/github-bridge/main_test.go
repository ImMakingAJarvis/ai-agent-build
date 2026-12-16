package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func testLogger(t *testing.T) *slog.Logger {
	t.Helper()
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakePublisher records what the handler published; it never touches a broker.
type fakePublisher struct {
	calls int
	key   string
	pub   amqp.Publishing
	err   error
}

func (f *fakePublisher) publish(ctx context.Context, routingKey string, pub amqp.Publishing) error {
	f.calls++
	f.key = routingKey
	f.pub = pub
	return f.err
}

func signature(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func post(t *testing.T, h http.HandlerFunc, secret []byte, eventType, deliveryID string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/webhook/github", bytes.NewReader(body))
	if eventType != "" {
		req.Header.Set("X-GitHub-Event", eventType)
	}
	if deliveryID != "" {
		req.Header.Set("X-GitHub-Delivery", deliveryID)
	}
	req.Header.Set("X-Hub-Signature-256", signature(secret, body))
	rr := httptest.NewRecorder()
	h(rr, req)
	return rr
}

// The publish must be persistent (broker-queued) and carry the webhook's
// X-GitHub-Delivery id as the AMQP MessageId, so redeliveries are dedupable.
func TestPublishIsPersistentWithDeliveryID(t *testing.T) {
	secret := []byte("test-secret")
	body := []byte(`{"action":"closed","number":1,"pull_request":{"number":1,"merged":true}}`)
	f := &fakePublisher{}
	h := githubWebhook(testLogger(t), secret, f)

	rr := post(t, h, secret, "pull_request", "abc-123-delivery-id", body)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rr.Code, rr.Body.String())
	}
	if f.calls != 1 {
		t.Fatalf("publish calls = %d, want 1", f.calls)
	}
	if f.pub.DeliveryMode != amqp.Persistent {
		t.Errorf("DeliveryMode = %d, want %d (persistent)", f.pub.DeliveryMode, amqp.Persistent)
	}
	if f.pub.MessageId != "abc-123-delivery-id" {
		t.Errorf("MessageId = %q, want the X-GitHub-Delivery value", f.pub.MessageId)
	}
	if f.pub.ContentType != "application/json" {
		t.Errorf("ContentType = %q, want application/json", f.pub.ContentType)
	}
}

// The routing key and the body are the wire contract with repo-refresh,
// review-sweep and the plugin queues: they must stay exactly as they are —
// "github.<event>" and the raw webhook payload, verbatim.
func TestRoutingKeyAndBodyUnchanged(t *testing.T) {
	secret := []byte("test-secret")
	tests := []struct {
		eventType string
		body      string
		wantKey   string
	}{
		{"pull_request", `{"action":"opened","pull_request":{"number":7}}`, "github.pull_request"},
		{"push", `{"ref":"refs/heads/main","after":"deadbeef"}`, "github.push"},
		{"pull_request_review", `{"action":"submitted","review":{"state":"changes_requested"}}`, "github.pull_request_review"},
	}
	for _, tt := range tests {
		t.Run(tt.eventType, func(t *testing.T) {
			body := []byte(tt.body)
			f := &fakePublisher{}
			h := githubWebhook(testLogger(t), secret, f)

			rr := post(t, h, secret, tt.eventType, "delivery-"+tt.eventType, body)

			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rr.Code)
			}
			if f.calls != 1 {
				t.Fatalf("publish calls = %d, want 1", f.calls)
			}
			if f.key != tt.wantKey {
				t.Errorf("routing key = %q, want %q", f.key, tt.wantKey)
			}
			if !bytes.Equal(f.pub.Body, body) {
				t.Errorf("body = %q, want the raw payload %q", f.pub.Body, body)
			}
			if f.pub.MessageId != "delivery-"+tt.eventType {
				t.Errorf("MessageId = %q, want %q", f.pub.MessageId, "delivery-"+tt.eventType)
			}
		})
	}
}

// A missing X-GitHub-Delivery header must not change behaviour: the event is
// still published, just without a message id.
func TestMissingDeliveryHeaderStillPublishes(t *testing.T) {
	secret := []byte("test-secret")
	body := []byte(`{"action":"opened"}`)
	f := &fakePublisher{}
	h := githubWebhook(testLogger(t), secret, f)

	rr := post(t, h, secret, "pull_request", "", body)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if f.calls != 1 {
		t.Fatalf("publish calls = %d, want 1", f.calls)
	}
	if f.pub.MessageId != "" {
		t.Errorf("MessageId = %q, want empty when the header is absent", f.pub.MessageId)
	}
	if f.key != "github.pull_request" {
		t.Errorf("routing key = %q, want github.pull_request", f.key)
	}
}

// A publish the broker did not confirm returns 500 so GitHub retries; the
// event is never reported as delivered when the confirm failed.
func TestPublishErrorReturns500(t *testing.T) {
	secret := []byte("test-secret")
	body := []byte(`{"action":"opened"}`)
	f := &fakePublisher{err: errors.New("broker nacked github.pull_request")}
	h := githubWebhook(testLogger(t), secret, f)

	rr := post(t, h, secret, "pull_request", "delivery-1", body)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
	if f.calls != 1 {
		t.Fatalf("publish calls = %d, want 1", f.calls)
	}
}

// Signature verification is unchanged: an invalid signature is rejected
// before anything is published.
func TestInvalidSignatureRejected(t *testing.T) {
	secret := []byte("test-secret")
	body := []byte(`{"action":"opened"}`)
	f := &fakePublisher{}
	h := githubWebhook(testLogger(t), secret, f)

	req := httptest.NewRequest(http.MethodPost, "/webhook/github", bytes.NewReader(body))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	rr := httptest.NewRecorder()
	h(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
	if f.calls != 0 {
		t.Errorf("publish calls = %d, want 0", f.calls)
	}
}