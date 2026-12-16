package queue

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestPluginQueueName(t *testing.T) {
	cases := map[string]string{
		"echo":        "plugin.echo",
		"review-auto": "plugin.review-auto",
		"a1":          "plugin.a1",
	}
	for id, want := range cases {
		if got := PluginQueueName(id); got != want {
			t.Errorf("PluginQueueName(%q) = %q, want %q", id, got, want)
		}
	}
	// The name shares the routing-key prefix PluginEvent publishes on, so
	// binding the queue on the manifest's pattern is all it takes to route
	// a plugin's own event to it.
	for id, queue := range cases {
		key := PluginEvent(id, "ping", nil).RoutingKey()
		if !strings.HasPrefix(key, queue+".") {
			t.Errorf("queue %q does not prefix the event key %q", queue, key)
		}
	}
}

func TestPluginBindingDiff(t *testing.T) {
	cases := []struct {
		name       string
		want       []string
		have       []string
		wantAdd    []string
		wantRemove []string
	}{
		{
			name:       "first start binds everything",
			want:       []string{"board.#", "job.voice.done"},
			have:       nil,
			wantAdd:    []string{"board.#", "job.voice.done"},
			wantRemove: nil,
		},
		{
			name:       "unchanged manifest is a no-op",
			want:       []string{"agent.*.done"},
			have:       []string{"agent.*.done"},
			wantAdd:    nil,
			wantRemove: nil,
		},
		{
			// A manifest edit: the new pattern is bound, the dropped one
			// comes back as removed so the host can unbind it.
			name:       "manifest edit adds and removes",
			want:       []string{"board.posts.comment_created", "job.voice.done"},
			have:       []string{"board.posts.comment_created", "job.legacy.done"},
			wantAdd:    []string{"job.voice.done"},
			wantRemove: []string{"job.legacy.done"},
		},
		{
			name:       "plugin that stopped listening unbinds all",
			want:       nil,
			have:       []string{"board.#", "agent.*.done"},
			wantAdd:    nil,
			wantRemove: []string{"agent.*.done", "board.#"},
		},
		{
			// Duplicates in the manifest do not produce duplicate binds,
			// and the diff is sorted so a re-run is deterministic.
			name:       "duplicates collapse and order is stable",
			want:       []string{"b.two", "a.one", "b.two"},
			have:       []string{"a.one"},
			wantAdd:    []string{"b.two"},
			wantRemove: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			add, remove := PluginBindingDiff(tc.want, tc.have)
			if !reflect.DeepEqual(add, tc.wantAdd) {
				t.Errorf("add = %v, want %v", add, tc.wantAdd)
			}
			if !reflect.DeepEqual(remove, tc.wantRemove) {
				t.Errorf("remove = %v, want %v", remove, tc.wantRemove)
			}
			// Applying the diff to the previous set lands exactly on the
			// manifest: a second start with the same manifest is a no-op.
			now := applyDiff(tc.have, add, remove)
			add2, remove2 := PluginBindingDiff(tc.want, now)
			if len(add2) != 0 || len(remove2) != 0 {
				t.Errorf("not converged after applying the diff: add=%v remove=%v", add2, remove2)
			}
		})
	}
}

// fakeRetryBroker records what the budget decided instead of talking to a
// broker: the fake never touches amqp.Delivery's ack methods (a zero
// Delivery has no channel), only the data the decision runs on.
type fakeRetryBroker struct {
	republished  []amqp.Delivery
	headers      []amqp.Table
	exchanges    []string
	keys         []string
	republishErr error
	acked        int
	requeued     int
	deads        int
}

func (f *fakeRetryBroker) republish(_ context.Context, del amqp.Delivery, headers amqp.Table, exchange, routingKey string) error {
	if f.republishErr != nil {
		return f.republishErr
	}
	f.republished = append(f.republished, del)
	f.headers = append(f.headers, headers)
	f.exchanges = append(f.exchanges, exchange)
	f.keys = append(f.keys, routingKey)
	return nil
}
func (f *fakeRetryBroker) dead(amqp.Delivery)    { f.deads++ }
func (f *fakeRetryBroker) requeue(amqp.Delivery) { f.requeued++ }
func (f *fakeRetryBroker) ack(amqp.Delivery)     { f.acked++ }

// applyDiff is what the host's broker state becomes after EnsurePluginQueue:
// the removed patterns are gone and the added ones are bound.
func applyDiff(have, add, remove []string) []string {
	out := []string{}
	for _, p := range have {
		if !containsString(remove, p) {
			out = append(out, p)
		}
	}
	return append(out, add...)
}

func deliveryWithAttempts(n int, key string) amqp.Delivery {
	d := amqp.Delivery{RoutingKey: key, Body: []byte(`{"kind":"plugin","state":"ping"}`)}
	if n > 0 {
		d.Headers = amqp.Table{AttemptHeader: int32(n)}
	}
	return d
}

// TestRetryBudgetDeadLettersExactlyAtMaxAttempts is the budget the plugin
// queues and loop.events share: a message is retried until it has been
// delivered MaxAttempts times and then dead-letters — never a fourth
// attempt, never an early death.
func TestRetryBudgetDeadLettersExactlyAtMaxAttempts(t *testing.T) {
	ctx := context.Background()
	const key = "plugin.echo.ping"
	del := deliveryWithAttempts(0, key)

	// Attempts 1..MaxAttempts-1 are retried; the copy carries the bumped
	// header and goes back on the key it arrived on.
	for n := 0; n < MaxAttempts-1; n++ {
		f := &fakeRetryBroker{}
		applyRetryBudget(ctx, f, del, EventsExchange, key)
		if f.deads != 0 || f.requeued != 0 || f.acked != 1 || len(f.republished) != 1 {
			t.Fatalf("attempt %d: dead=%d requeued=%d acked=%d republished=%d, want one retry",
				n+1, f.deads, f.requeued, f.acked, len(f.republished))
		}
		if got, _ := f.headers[0][AttemptHeader]; toIntVal(got) != n+1 {
			t.Errorf("attempt %d: republished with %s=%v, want %d", n+1, AttemptHeader, got, n+2)
		}
		if f.exchanges[0] != EventsExchange || f.keys[0] != key {
			t.Errorf("attempt %d: republished to %q/%q, want %q/%q",
				n+1, f.exchanges[0], f.keys[0], EventsExchange, key)
		}
		// The next delivery carries the bumped count.
		del.Headers = f.headers[0]
	}

	// At the budget: dead-lettered, and nothing is republished.
	f := &fakeRetryBroker{}
	applyRetryBudget(ctx, f, del, EventsExchange, key)
	if f.deads != 1 {
		t.Errorf("at MaxAttempts: dead = %d, want 1", f.deads)
	}
	if len(f.republished) != 0 || f.acked != 0 || f.requeued != 0 {
		t.Errorf("at MaxAttempts: republished=%d acked=%d requeued=%d, want only the dead letter",
			len(f.republished), f.acked, f.requeued)
	}
	if AttemptCount(del) != MaxAttempts-1 {
		t.Errorf("delivered %d times before the dead letter, want %d", AttemptCount(del), MaxAttempts-1)
	}
}

func TestRetryBudgetRepublishFailureRequeues(t *testing.T) {
	ctx := context.Background()
	f := &fakeRetryBroker{republishErr: errors.New("broker down")}
	applyRetryBudget(ctx, f, deliveryWithAttempts(0, "plugin.echo.ping"), EventsExchange, "plugin.echo.ping")
	if f.requeued != 1 || f.acked != 0 || f.deads != 0 {
		t.Errorf("unconfirmed republish: requeued=%d acked=%d dead=%d, want requeue only",
			f.requeued, f.acked, f.deads)
	}

	// A context that is already done leaves the delivery unacked: the
	// broker requeues it when the channel closes, which is the retry.
	f = &fakeRetryBroker{republishErr: errLeaveUnacked}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	applyRetryBudget(cancelled, f, deliveryWithAttempts(0, "plugin.echo.ping"), EventsExchange, "plugin.echo.ping")
	cancel()
	if f.requeued != 0 || f.acked != 0 || f.deads != 0 {
		t.Errorf("cancelled ctx: requeued=%d acked=%d dead=%d, want the delivery left unacked",
			f.requeued, f.acked, f.deads)
	}
}

// TestRetryBudgetBumpsAttemptHeaderOnly pins what the bump preserves: the
// body and the other headers survive, so a republished event is the same
// event one attempt older.
func TestRetryBudgetBumpsAttemptHeaderOnly(t *testing.T) {
	f := &fakeRetryBroker{}
	del := amqp.Delivery{
		RoutingKey:    "plugin.echo.ping",
		Body:          []byte(`{"kind":"plugin","state":"ping","data":{"n":1}}`),
		ContentType:   "application/json",
		CorrelationId: "corr-1",
		ReplyTo:       "flow.job-1",
		Headers:       amqp.Table{"x-other": "keep", AttemptHeader: int32(1)},
	}
	applyRetryBudget(context.Background(), f, del, EventsExchange, del.RoutingKey)
	if len(f.headers) != 1 {
		t.Fatalf("headers = %v, want one republish", f.headers)
	}
	if got, _ := f.headers[0][AttemptHeader]; toIntVal(got) != 2 {
		t.Errorf("%s = %v, want 2", AttemptHeader, got)
	}
	if f.headers[0]["x-other"] != "keep" {
		t.Errorf("bump dropped other headers: %v", f.headers[0])
	}
	if string(f.republished[0].Body) != string(del.Body) {
		t.Errorf("body changed on republish: %s", f.republished[0].Body)
	}
}

// TestPluginEventRoutesToPluginQueue pins the wiring the bindings depend
// on: a PluginEvent's routing key starts with the plugin's own queue name,
// so binding the queue on the manifest's pattern is enough to route it
// there and to no other plugin's queue.
func TestPluginEventRoutesToPluginQueue(t *testing.T) {
	ev := PluginEvent("echo", "ping", map[string]any{"n": 1})
	key := ev.RoutingKey()
	if key != "plugin.echo.ping" {
		t.Errorf("routing key = %q", key)
	}
	if !strings.HasPrefix(key, PluginQueueName("echo")+".") {
		t.Errorf("key %q does not start with %q", key, PluginQueueName("echo"))
	}
	if kind, subject, _, err := ParseEventRoutingKey(key); err != nil || kind != PluginKind || subject != "echo" {
		t.Errorf("parse %q = kind %q subject %q err %v", key, kind, subject, err)
	}
	// Another plugin's queue is not on this key.
	if strings.HasPrefix(PluginQueueName("review-auto")+".", key) {
		t.Errorf("queue %q would receive %q", PluginQueueName("review-auto"), key)
	}
}
