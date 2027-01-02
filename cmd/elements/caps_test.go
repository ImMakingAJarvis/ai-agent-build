package elements

import (
	"context"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"log/slog"
)

type fakeAcknowledger struct {
	acks     int
	nacks    int
	requeues int
	events   []string
}

func (a *fakeAcknowledger) Ack(uint64, bool) error {
	a.acks++
	a.events = append(a.events, "ack")
	return nil
}

func (a *fakeAcknowledger) Nack(_ uint64, _ bool, requeue bool) error {
	a.nacks++
	if requeue {
		a.requeues++
	}
	a.events = append(a.events, "nack")
	return nil
}

func (a *fakeAcknowledger) Reject(uint64, bool) error { return nil }

type fakeCapBroker struct {
	published   []queue.Message
	routingKeys []string
	queues      map[string][]delivery
	ack         *fakeAcknowledger
	onPublish   func(queue.Message)
	deleted     []string
	getAutoAck  []bool
}

func newFakeCapBroker() *fakeCapBroker {
	return &fakeCapBroker{
		queues: make(map[string][]delivery),
		ack:    &fakeAcknowledger{},
	}
}

func (f *fakeCapBroker) EnsureCapQueue(name string) error {
	if _, ok := f.queues[name]; !ok {
		f.queues[name] = nil
	}
	return nil
}

func (f *fakeCapBroker) EnsureFlowQueue(name string) error {
	if _, ok := f.queues[name]; !ok {
		f.queues[name] = nil
	}
	return nil
}

func (f *fakeCapBroker) Publish(msg queue.Message, routingKey string) error {
	f.published = append(f.published, msg)
	f.routingKeys = append(f.routingKeys, routingKey)
	if f.onPublish != nil {
		f.onPublish(msg)
	}
	return nil
}

func (f *fakeCapBroker) Get(name string, autoAck bool) (delivery, bool, error) {
	f.getAutoAck = append(f.getAutoAck, autoAck)
	if len(f.queues[name]) == 0 {
		return delivery{}, false, nil
	}
	del := f.queues[name][0]
	f.queues[name] = f.queues[name][1:]
	return del, true, nil
}

// DeleteFlow is intentionally optional in capBroker; the production adapter
// implements it, and this fake records the cleanup as well.
func (f *fakeCapBroker) DeleteFlow(name string) error {
	f.deleted = append(f.deleted, name)
	delete(f.queues, name)
	return nil
}

func (f *fakeCapBroker) enqueueResult(msg queue.Message, status, corr string) {
	body, err := queue.EncodeResult(queue.Result{
		CorrelationID: corr,
		Capability:    msg.Capability,
		Status:        status,
		Summary:       "fake result",
	})
	if err != nil {
		panic(err)
	}
	f.queues[msg.ReplyTo] = append(f.queues[msg.ReplyTo], delivery{
		Body:         body,
		Acknowledger: f.ack,
		DeliveryTag:  1,
	})
}

func testCaps(f *fakeCapBroker) *Caps {
	return &Caps{
		broker:       f,
		source:       "elements-test",
		log:          slog.New(slog.DiscardHandler),
		pollInterval: time.Millisecond,
		logInterval:  time.Hour,
	}
}

func TestCaps(t *testing.T) {
	t.Run("publishes request and returns matching result", func(t *testing.T) {
		f := newFakeCapBroker()
		f.onPublish = func(msg queue.Message) {
			f.enqueueResult(msg, queue.ResultOK, msg.CorrelationID)
		}
		input := map[string]any{"prompt": "a lighthouse", "width": 1024}
		refs := []string{"/tmp/elements/reference.png"}
		c := testCaps(f)
		before := time.Now()
		res, err := c.Call(context.Background(), "image.generate", input, refs, "/tmp/elements/out", 100*time.Millisecond)
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		if res == nil || res.CorrelationID == "" {
			t.Fatalf("Call returned %+v, want a correlated Result", res)
		}
		if len(f.published) != 1 {
			t.Fatalf("published %d messages, want 1", len(f.published))
		}
		msg := f.published[0]
		if got, want := f.routingKeys[0], queue.CapQueueName("image.generate")+".default"; got != want {
			t.Errorf("routing key = %q, want %q", got, want)
		}
		if msg.Type != "capability" || msg.SchemaVersion != 2 || msg.Capability != "image.generate" {
			t.Errorf("request envelope = %+v", msg)
		}
		if msg.Source != "elements-test" || !reflect.DeepEqual(msg.Input, input) {
			t.Errorf("source/input = %q/%+v", msg.Source, msg.Input)
		}
		if !reflect.DeepEqual(msg.InputRefs, refs) || msg.OutDir != "/tmp/elements/out" {
			t.Errorf("refs/outDir = %+v/%q", msg.InputRefs, msg.OutDir)
		}
		replyPattern := regexp.MustCompile(`^flow\.elements-image\.generate-[0-9a-f]{8}-[0-9]+$`)
		if !replyPattern.MatchString(msg.ReplyTo) {
			t.Errorf("ReplyTo = %q, want elements flow with 8 hex chars and unix milli", msg.ReplyTo)
		}
		if msg.CorrelationID == "" || res.CorrelationID != msg.CorrelationID {
			t.Errorf("correlation = %q, result = %q", msg.CorrelationID, res.CorrelationID)
		}
		if msg.Deadline == nil {
			t.Fatal("request has no deadline")
		}
		if msg.Deadline.Before(before) || msg.Deadline.After(time.Now().Add(100*time.Millisecond)) {
			t.Errorf("deadline = %s, want approximately now + 100ms", msg.Deadline)
		}
		if len(f.getAutoAck) == 0 || f.getAutoAck[0] != false {
			t.Errorf("Get autoAck = %v, want false", f.getAutoAck)
		}
		if f.ack.acks != 1 {
			t.Errorf("acked %d deliveries, want 1", f.ack.acks)
		}
		if len(f.deleted) != 1 || f.deleted[0] != msg.ReplyTo {
			t.Errorf("deleted queues = %v, want %q", f.deleted, msg.ReplyTo)
		}
	})

	t.Run("foreign result is requeued and wait continues", func(t *testing.T) {
		f := newFakeCapBroker()
		f.onPublish = func(msg queue.Message) {
			f.enqueueResult(msg, queue.ResultOK, "some-other-correlation")
			f.enqueueResult(msg, queue.ResultOK, msg.CorrelationID)
		}
		c := testCaps(f)
		res, err := c.Call(context.Background(), "echo", map[string]any{"text": "hello"}, nil, "", 100*time.Millisecond)
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		if res == nil || res.CorrelationID != f.published[0].CorrelationID {
			t.Fatalf("Call returned %+v, want the matching Result", res)
		}
		if f.ack.nacks != 1 || f.ack.requeues != 1 || f.ack.acks != 1 {
			t.Errorf("acks=%d nacks=%d requeues=%d, want one of each", f.ack.acks, f.ack.nacks, f.ack.requeues)
		}
		if !reflect.DeepEqual(f.ack.events, []string{"nack", "ack"}) {
			t.Errorf("ack events = %v, want foreign nack before matching ack", f.ack.events)
		}
	})

	t.Run("non-OK result is returned without an error", func(t *testing.T) {
		f := newFakeCapBroker()
		f.onPublish = func(msg queue.Message) {
			f.enqueueResult(msg, queue.ResultError, msg.CorrelationID)
		}
		c := testCaps(f)
		res, err := c.Call(context.Background(), "echo", nil, nil, "", 100*time.Millisecond)
		if err != nil {
			t.Fatalf("Call returned error for a worker Result: %v", err)
		}
		if res == nil || res.Status != queue.ResultError {
			t.Fatalf("Call returned %+v, want an error-status Result", res)
		}
	})

	t.Run("deadline returns a timeout error", func(t *testing.T) {
		f := newFakeCapBroker()
		c := testCaps(f)
		_, err := c.Call(context.Background(), "echo", nil, nil, "", 15*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("Call error = %v, want a timeout", err)
		}
		if len(f.published) != 1 {
			t.Errorf("published %d messages, want 1", len(f.published))
		}
		if f.ack.acks != 0 || f.ack.nacks != 0 {
			t.Errorf("timeout acknowledged %d and nacked %d deliveries", f.ack.acks, f.ack.nacks)
		}
	})
}
