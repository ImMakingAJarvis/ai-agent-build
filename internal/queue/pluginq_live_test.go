package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestPluginMessageDeadLettersInsteadOfLooping is a live test (RabbitMQ on
// RABBITMQ_URL, default localhost:5672 — same guard as the other *_live
// tests, so `go test ./...` stays green off this machine). It proves the
// plugin budget ends: a delivery whose handler always fails is retried
// exactly MaxAttempts times and then dead-letters onto the dead queue,
// instead of being requeued forever by a consumer that keeps rejecting it.
//
// Everything on the way is the real path: EnsurePluginQueue declares the
// queue with the dead-letter args and binds the manifest pattern on the
// events exchange, PublishEventConfirmed publishes it with a broker
// confirm, ConsumePlugin consumes it with a failing handler, and the retry
// republishes on the original routing key.
func TestPluginMessageDeadLettersInsteadOfLooping(t *testing.T) {
	c, err := NewConn()
	if err != nil {
		t.Skipf("RabbitMQ unavailable: %v", err)
	}
	defer c.Close()

	id := fmt.Sprintf("dlxtest-%d", time.Now().UnixNano())
	const pattern = "ping"
	queue := PluginQueueName(id)
	bind := queue + "." + pattern
	if _, err := c.EnsurePluginQueue(id, []string{bind}, nil); err != nil {
		t.Fatalf("ensure plugin queue: %v", err)
	}
	defer func() {
		ch, err := c.NewChannel()
		if err != nil {
			return
		}
		defer ch.Close()
		ch.QueueDelete(queue, false, false, false)
	}()

	marker := "dead-letter-probe-" + id
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got := make(chan Event, 8)
	go func() {
		if err := c.ConsumePlugin(ctx, nil, id, 1, func(ev Event) error {
			got <- ev
			return errors.New("handler always fails")
		}); err != nil {
			t.Errorf("consume: %v", err)
		}
	}()

	ev := PluginEvent(id, pattern, map[string]any{"marker": marker})
	if err := c.PublishEventConfirmed(ctx, ev); err != nil {
		t.Fatalf("publish: %v", err)
	}

	// The handler sees the message MaxAttempts times and then stops.
	deadline := time.Now().Add(30 * time.Second)
	attempts := 0
	for attempts < MaxAttempts && time.Now().Before(deadline) {
		select {
		case <-got:
			attempts++
		case <-time.After(time.Until(deadline)):
		}
	}
	if attempts != MaxAttempts {
		t.Fatalf("handler saw %d deliveries, want %d", attempts, MaxAttempts)
	}

	// No further attempt: the message left the queue for good.
	time.Sleep(3 * time.Second)
	select {
	case extra := <-got:
		t.Errorf("a %dth delivery arrived after the budget: %+v", attempts+1, extra)
	default:
	}

	// It is on the dead queue, attributed to this plugin's queue. ListDead
	// peeks the oldest max entries of the shared dead queue — on a box with
	// a full dead queue (real records the owner has not cleared) a fresh
	// probe lands behind them, so the limit has to clear the pile, not be
	// the 200 the dashboard page shows.
	dead, err := c.ListDead(5000)
	if err != nil {
		t.Fatalf("list dead: %v", err)
	}
	var found *DeadLetter
	for i := range dead {
		if dead[i].Queue == queue && strings.Contains(dead[i].Preview, marker) {
			found = &dead[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("no dead letter for %s on the dead queue (%d dead letters listed)", queue, len(dead))
	}
	if found.Reason != "rejected" {
		t.Errorf("dead letter reason = %q, want %q", found.Reason, "rejected")
	}
	if found.RoutingKey != bind {
		t.Errorf("dead letter routing key = %q, want %q", found.RoutingKey, bind)
	}
	// The count is the number of deaths recorded in x-death; the message
	// was rejected once, so one death is the expected shape.
	if found.Count < 1 {
		t.Errorf("dead letter count = %d, want at least 1", found.Count)
	}
	// Leave the shared dead queue as we found it.
	if err := c.DropDead(found.ID); err != nil {
		t.Errorf("drop dead letter: %v", err)
	}
	cancel()
}
