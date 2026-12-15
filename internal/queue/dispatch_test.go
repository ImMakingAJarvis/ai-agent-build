package queue

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// fakeDoorbellChannel records what the doorbell helpers asked the broker to
// do, so the contract — queue args, routing-key format, message-id format,
// persistence — can be asserted without a running RabbitMQ. *amqp.Channel
// satisfies doorbellChannel; this is the test double.
type fakeDoorbellChannel struct {
	declaredName string
	declaredArgs amqp.Table

	boundName     string
	boundKey      string
	boundExchange string

	publishedExchange string
	publishedKey      string
	published         amqp.Publishing

	consumedQueue string

	consumeErr error
	dels       chan amqp.Delivery
}

func (f *fakeDoorbellChannel) QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error) {
	f.declaredName = name
	f.declaredArgs = args
	return amqp.Queue{Name: name}, nil
}

func (f *fakeDoorbellChannel) QueueBind(name, key, exchange string, noWait bool, args amqp.Table) error {
	f.boundName = name
	f.boundKey = key
	f.boundExchange = exchange
	return nil
}

func (f *fakeDoorbellChannel) PublishWithContext(_ context.Context, exchange, key string, _, _ bool, msg amqp.Publishing) error {
	f.publishedExchange = exchange
	f.publishedKey = key
	f.published = msg
	return nil
}

func (f *fakeDoorbellChannel) ConsumeWithContext(_ context.Context, queue, _ string, _, _, _, _ bool, _ amqp.Table) (<-chan amqp.Delivery, error) {
	f.consumedQueue = queue
	if f.consumeErr != nil {
		return nil, f.consumeErr
	}
	if f.dels != nil {
		return f.dels, nil
	}
	// No deliveries queued: return a channel that stays open so the
	// caller's select falls through to its timeout.
	return make(chan amqp.Delivery), nil
}

// TestDispatchNaming pins the pure naming helpers: the queue-name prefix,
// the "<pool>.<affinity>" doorbell key and the "jobq-<outboxID>" message id.
func TestDispatchNaming(t *testing.T) {
	if got, want := QueueName("brain.gpu"), "dispatch.brain.gpu"; got != want {
		t.Errorf("QueueName = %q, want %q", got, want)
	}
	if got, want := DoorbellKey("brain", "gpu"), "brain.gpu"; got != want {
		t.Errorf("DoorbellKey = %q, want %q", got, want)
	}
	if got, want := DoorbellMessageID(42), "jobq-42"; got != want {
		t.Errorf("DoorbellMessageID = %q, want %q", got, want)
	}
	if got, want := DoorbellMessageID(0), "jobq-0"; got != want {
		t.Errorf("DoorbellMessageID(0) = %q, want %q", got, want)
	}
}

// TestDispatchDeclareContract asserts DeclareDoorbellQueue declares the queue
// with the exact drop-head / TTL arguments and binds it to DispatchExchange
// with the doorbell key as routing key, returning the namespaced queue name.
func TestDispatchDeclareContract(t *testing.T) {
	f := &fakeDoorbellChannel{}
	name, err := declareDoorbellQueue(f, "brain.gpu")
	if err != nil {
		t.Fatalf("declareDoorbellQueue: %v", err)
	}

	if want := QueueName("brain.gpu"); name != want {
		t.Errorf("returned queue name = %q, want %q", name, want)
	}
	if f.declaredName != name {
		t.Errorf("declared queue %q, want %q", f.declaredName, name)
	}

	// The arguments are the whole point: a backlog must not grow unbounded.
	args := f.declaredArgs
	if args == nil {
		t.Fatal("declared with nil args, want drop-head/TTL args")
	}
	if got := args["x-max-length"]; got != int64(100) {
		t.Errorf("x-max-length = %v (%T), want int64(100)", got, got)
	}
	if got := args["x-overflow"]; got != "drop-head" {
		t.Errorf("x-overflow = %v, want drop-head", got)
	}
	if got := args["x-message-ttl"]; got != int64(3600000) {
		t.Errorf("x-message-ttl = %v (%T), want int64(3600000)", got, got)
	}

	if f.boundName != name {
		t.Errorf("bound queue = %q, want %q", f.boundName, name)
	}
	if f.boundKey != "brain.gpu" {
		t.Errorf("bound routing key = %q, want %q", f.boundKey, "brain.gpu")
	}
	if f.boundExchange != DispatchExchange {
		t.Errorf("bound exchange = %q, want %q", f.boundExchange, DispatchExchange)
	}
}

// TestDispatchPublishContract asserts PublishDoorbell publishes a persistent
// message to DispatchExchange with routing key "<key>" and message id
// "jobq-<outboxID>", carrying the job id in the body.
func TestDispatchPublishContract(t *testing.T) {
	f := &fakeDoorbellChannel{}
	if err := publishDoorbell(context.Background(), f, "cap.image", 7, "job-abc"); err != nil {
		t.Fatalf("publishDoorbell: %v", err)
	}

	if f.publishedExchange != DispatchExchange {
		t.Errorf("published exchange = %q, want %q", f.publishedExchange, DispatchExchange)
	}
	if f.publishedKey != "cap.image" {
		t.Errorf("published routing key = %q, want %q", f.publishedKey, "cap.image")
	}
	if got, want := f.published.MessageId, DoorbellMessageID(7); got != want {
		t.Errorf("message id = %q, want %q", got, want)
	}
	if f.published.DeliveryMode != amqp.Persistent {
		t.Errorf("delivery mode = %d, want persistent (%d)", f.published.DeliveryMode, amqp.Persistent)
	}

	var p doorbellPayload
	if err := json.Unmarshal(f.published.Body, &p); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if p.JobID != "job-abc" {
		t.Errorf("body job_id = %q, want %q", p.JobID, "job-abc")
	}
	if p.OutboxID != 7 {
		t.Errorf("body outbox_id = %d, want 7", p.OutboxID)
	}
}

// TestDispatchWaitReturnsMessageId asserts WaitDoorbell returns the delivered
// message's id.
func TestDispatchWaitReturnsMessageId(t *testing.T) {
	f := &fakeDoorbellChannel{dels: make(chan amqp.Delivery, 1)}
	f.dels <- amqp.Delivery{MessageId: "jobq-99"}

	id, err := waitDoorbell(context.Background(), f, QueueName("brain.gpu"))
	if err != nil {
		t.Fatalf("waitDoorbell: %v", err)
	}
	if id != "jobq-99" {
		t.Errorf("waitDoorbell id = %q, want %q", id, "jobq-99")
	}
	if f.consumedQueue != QueueName("brain.gpu") {
		t.Errorf("consumed queue = %q, want %q", f.consumedQueue, QueueName("brain.gpu"))
	}
}

// TestDispatchWaitTimeout asserts WaitDoorbell returns ErrDoorbellTimeout when
// nothing arrives within the deadline.
func TestDispatchWaitTimeout(t *testing.T) {
	f := &fakeDoorbellChannel{} // open channel, no deliveries
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	id, err := waitDoorbell(ctx, f, QueueName("brain.gpu"))
	if !errors.Is(err, ErrDoorbellTimeout) {
		t.Fatalf("waitDoorbell err = %v, want ErrDoorbellTimeout", err)
	}
	if id != "" {
		t.Errorf("waitDoorbell id = %q, want empty on timeout", id)
	}
}

// TestDispatchWaitConsumeError asserts a consume failure is surfaced, not
// swallowed.
func TestDispatchWaitConsumeError(t *testing.T) {
	f := &fakeDoorbellChannel{consumeErr: errors.New("boom")}
	_, err := waitDoorbell(context.Background(), f, QueueName("brain.gpu"))
	if err == nil || err.Error() == "" {
		t.Fatalf("waitDoorbell err = %v, want a consume error", err)
	}
}

// TestDispatchLive is a live round-trip (RabbitMQ on RABBITMQ_URL, default
// localhost:5672): declare a throwaway doorbell, publish one, and consume it
// back, checking the queue args survived the broker and the message id round
// -trips. It skips when no broker is reachable, so `go test ./...` stays
// green off this machine.
func TestDispatchLive(t *testing.T) {
	c, err := NewConn()
	if err != nil {
		t.Skipf("RabbitMQ unavailable: %v", err)
	}
	defer c.Close()

	ch, err := c.NewChannel()
	if err != nil {
		t.Skipf("channel: %v", err)
	}
	defer ch.Close()

	if err := EnsureDispatchExchange(ch); err != nil {
		t.Fatalf("ensure exchange: %v", err)
	}

	key := DoorbellKey("dispatch-test", t.Name())
	name, err := DeclareDoorbellQueue(ch, key)
	if err != nil {
		t.Fatalf("declare: %v", err)
	}
	defer func() {
		dch, err := c.NewChannel()
		if err != nil {
			return
		}
		defer dch.Close()
		dch.QueueDelete(name, false, false, false)
	}()

	const outboxID = int64(1234)
	jobID := "job-live"
	if err := PublishDoorbell(ch, key, outboxID, jobID); err != nil {
		t.Fatalf("publish: %v", err)
	}

	id, err := WaitDoorbell(ch, name, 5*time.Second)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if want := DoorbellMessageID(outboxID); id != want {
		t.Errorf("doorbell message id = %q, want %q", id, want)
	}
}
