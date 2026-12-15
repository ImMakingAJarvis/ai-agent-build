package queue

// wait_live_test.go — the doorbell wait against a real broker (card
// pgq-18). Skipped when RabbitMQ is unreachable, like the other *_live
// tests: the unit tests cover the picker's behaviour behind a fake source,
// this covers the AMQP path they hand off to.

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A hint published after the picker starts waiting ends the wait at once —
// the whole point of `next -wait`: no poll interval between the job
// becoming ready and the worker picking it up.
func TestWaitDoorbellWakesOnHint(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close()

	// A routing key no live jobsd declares: unique per run, queue dropped
	// afterwards, so this never competes with a real picker.
	key := "brain.jobq18test." + time.Now().UTC().Format("20060102T150405.000000")
	q := DispatchQueueName(key)
	t.Cleanup(func() { deleteQueue(t, conn, q) })

	declareCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if err := DeclareDispatch(declareCh, key); err != nil {
		t.Fatalf("declare: %v", err)
	}
	declareCh.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- WaitDoorbell(ctx, AMQPURL(), []string{q}) }()

	// Let the consumer register before the hint, so the hint is a real
	// wake and not a backlog read.
	time.Sleep(300 * time.Millisecond)
	pubCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("publish channel: %v", err)
	}
	err = PublishDoorbell(pubCh, key, Doorbell{
		JobID: "jobq18", Pool: "brain", Affinity: "box",
		Reason: "added", At: time.Now().UTC().Truncate(time.Millisecond),
	})
	pubCh.Close()
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WaitDoorbell: %v", err)
		}
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("WaitDoorbell did not wake on the hint")
	}
	cancel()
}

// A missing queue must not blind the wait: jobsd declares
// dispatch.<pool>.any only once an outbox row has named it, so a picker
// whose .any queue 404s still has its .<node> queue to listen on (pgq-20
// finding — one shared channel made the first 404 abort the whole wait).
func TestWaitDoorbellSkipsUndeclaredQueue(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close()

	declared := "brain.jobq20test." + time.Now().UTC().Format("20060102T150405.000000")
	q := DispatchQueueName(declared)
	t.Cleanup(func() { deleteQueue(t, conn, q) })

	declareCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if err := DeclareDispatch(declareCh, declared); err != nil {
		t.Fatalf("declare: %v", err)
	}
	declareCh.Close()

	// A queue nobody will ever declare — listed FIRST, so the old code
	// aborted here and never saw the hint below.
	missing := DispatchQueueName("brain.jobq20-missing." + time.Now().UTC().Format("20060102T150405.000000"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- WaitDoorbell(ctx, AMQPURL(), []string{missing, q}) }()

	// Let the consumer register before the hint, so the hint is a real
	// wake and not a backlog read.
	time.Sleep(300 * time.Millisecond)
	pubCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("publish channel: %v", err)
	}
	err = PublishDoorbell(pubCh, declared, Doorbell{
		JobID: "jobq20", Pool: "brain", Affinity: "box",
		Reason: "added", At: time.Now().UTC().Truncate(time.Millisecond),
	})
	pubCh.Close()
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WaitDoorbell: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WaitDoorbell did not wake on the declared queue while the other 404'd")
	}
}

// A queue nobody declared is not a dead broker: the wait says so with
// ErrQueueNotDeclared and the caller degrades to polling. This is the
// state of the box before jobsd (pgq-17) is deployed.
func TestWaitDoorbellUndeclaredQueue(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := WaitDoorbell(ctx, AMQPURL(), []string{DispatchQueueName("brain.jobq18-missing")})
	if !errors.Is(err, ErrQueueNotDeclared) {
		t.Fatalf("err = %v, want ErrQueueNotDeclared", err)
	}
}
