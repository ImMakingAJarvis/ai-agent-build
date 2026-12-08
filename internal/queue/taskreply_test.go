package queue

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// TestTaskReplyQueueName: the name is the per-task namespace — one
// queue per job id, and two ids give two distinct names.
func TestTaskReplyQueueName(t *testing.T) {
	if got := TaskReplyQueue("abc"); got != "taskreplies.abc" {
		t.Errorf("TaskReplyQueue(%q) = %q, want %q", "abc", got, "taskreplies.abc")
	}
	if TaskReplyQueue("job-1") == TaskReplyQueue("job-2") {
		t.Errorf("distinct job ids must give distinct queue names")
	}
}

// TestEnsureTaskReplyQueueRejectsEmptyID: "taskreplies." would never
// match a real task, so an empty job id is refused before touching the
// broker — no broker needed for either entry point.
func TestEnsureTaskReplyQueueRejectsEmptyID(t *testing.T) {
	c := &Conn{}
	if err := c.EnsureTaskReplyQueue(context.Background(), ""); err == nil {
		t.Errorf("EnsureTaskReplyQueue(\"\") = nil, want an error")
	}
	if err := c.ConsumeTaskReplies(context.Background(), "", nil); err == nil {
		t.Errorf("ConsumeTaskReplies(\"\") = nil, want an error")
	}
}

// TestConsumeTaskRepliesUndecodableDeadLetters is a broker-backed test
// (same TestMain broker as the other live tests in this package): a
// body DecodeResult rejects must be rejected WITHOUT requeue — it
// dead-letters onto the dead queue (original queue = the taskreplies
// queue, reason "rejected"), and the handler never sees it. Requeuing
// it would loop forever on the same bad body.
func TestConsumeTaskRepliesUndecodableDeadLetters(t *testing.T) {
	getBroker(t)
	conn := connect(t)

	jobID := fmt.Sprintf("tr-undec-%d", time.Now().UnixNano())
	name := TaskReplyQueue(jobID)
	if err := conn.EnsureTaskReplyQueue(context.Background(), jobID); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	defer conn.deleteQueue(t, name)

	// A capability worker publishes the Result to the queue BY NAME —
	// the default exchange with the queue name as routing key (the
	// queue is not bound to the tasks exchange).
	ch, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if err := ch.PublishWithContext(context.Background(), "", name, false, false, amqp.Publishing{
		Body:         []byte(`{not a result`),
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
	}); err != nil {
		ch.Close()
		t.Fatalf("publish poison: %v", err)
	}
	ch.Close()

	var (
		mu   sync.Mutex
		seen int
	)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- conn.ConsumeTaskReplies(ctx, jobID, func(res Result) error {
			mu.Lock()
			seen++
			mu.Unlock()
			return nil
		})
	}()

	// The poison must land on the dead queue: routing key = the queue
	// name (the default-exchange publish), original queue = name.
	dl := waitForDead(t, conn, name)
	if dl.Queue != name {
		t.Errorf("dead letter queue = %q, want %q", dl.Queue, name)
	}
	if dl.Reason != "rejected" {
		t.Errorf("dead letter reason = %q, want rejected", dl.Reason)
	}
	// Keep the (shared) dead queue tidy, as the other poison tests do.
	if err := conn.DropDead(dl.ID); err != nil {
		t.Errorf("drop: %v", err)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("ConsumeTaskReplies after cancel: %v, want nil", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen != 0 {
		t.Errorf("handler saw %d deliveries, want 0 (the body does not decode)", seen)
	}
}
