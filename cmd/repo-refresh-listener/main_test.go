package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// fakeAck records acks and nacks per delivery tag.
type fakeAck struct{ acked, nacked, requeued []uint64 }

func (f *fakeAck) Ack(tag uint64, multiple bool) error { f.acked = append(f.acked, tag); return nil }
func (f *fakeAck) Nack(tag uint64, multiple, requeue bool) error {
	f.nacked = append(f.nacked, tag)
	if requeue {
		f.requeued = append(f.requeued, tag)
	}
	return nil
}
func (f *fakeAck) Reject(tag uint64, requeue bool) error { return f.Nack(tag, false, requeue) }

func merged(n int) []byte {
	return []byte(fmt.Sprintf(`{"action":"closed","number":%d,"pull_request":{"merged":true,"base":{"ref":"main"}}}`, n))
}

func del(f *fakeAck, tag uint64, body []byte) amqp.Delivery {
	return amqp.Delivery{Acknowledger: f, DeliveryTag: tag, Body: body}
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// Three merges plus noise in one batch run the refresh once and ack all.
func TestHandleBatchRunsRefreshOnce(t *testing.T) {
	f := &fakeAck{}
	batch := []amqp.Delivery{
		del(f, 1, merged(10)),
		del(f, 2, []byte(`{"action":"opened","number":11,"pull_request":{"base":{"ref":"main"}}}`)),
		del(f, 3, merged(12)),
		del(f, 4, []byte(`not json`)),
		del(f, 5, merged(13)),
	}
	calls := 0
	runs := handleBatch(context.Background(), quiet, batch, func() error { calls++; return nil })
	if calls != 1 || runs != 1 {
		t.Fatalf("refresh ran %d times (runs %d), want 1", calls, runs)
	}
	if len(f.acked) != 4 || len(f.nacked) != 1 || len(f.requeued) != 0 {
		t.Fatalf("acked %v nacked %v requeued %v", f.acked, f.nacked, f.requeued)
	}
}

func TestHandleBatchNoMergeNoRefresh(t *testing.T) {
	f := &fakeAck{}
	calls := 0
	handleBatch(context.Background(), quiet, []amqp.Delivery{
		del(f, 1, []byte(`{"action":"closed","pull_request":{"merged":false,"base":{"ref":"main"}}}`)),
		del(f, 2, []byte(`{"action":"closed","pull_request":{"merged":true,"base":{"ref":"dev"}}}`)),
	}, func() error { calls++; return nil })
	if calls != 0 || len(f.acked) != 2 {
		t.Fatalf("calls %d acked %v", calls, f.acked)
	}
}

func TestHandleBatchFailureRequeuesMerges(t *testing.T) {
	f := &fakeAck{}
	handleBatch(context.Background(), quiet, []amqp.Delivery{del(f, 1, merged(1)), del(f, 2, merged(2))},
		func() error { return errors.New("boom") })
	if len(f.requeued) != 2 || len(f.acked) != 0 {
		t.Fatalf("requeued %v acked %v", f.requeued, f.acked)
	}
}

// collect takes everything that arrives within the settle window, then stops.
func TestCollectDrainsUntilQuiet(t *testing.T) {
	f := &fakeAck{}
	msgs := make(chan amqp.Delivery, 10)
	for i := 2; i <= 4; i++ {
		msgs <- del(f, uint64(i), merged(i))
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		msgs <- del(f, 5, merged(5)) // arrives inside the window: same batch
	}()
	batch, open := collect(context.Background(), del(f, 1, merged(1)), msgs, 60*time.Millisecond, time.Second)
	if !open || len(batch) != 5 {
		t.Fatalf("batch %d open %v, want 5 true", len(batch), open)
	}
}

// settleMax caps a batch even while events keep arriving.
func TestCollectStopsAtMax(t *testing.T) {
	f := &fakeAck{}
	msgs := make(chan amqp.Delivery)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for i := uint64(2); ; i++ {
			select {
			case <-stop:
				return
			case msgs <- del(f, i, merged(int(i))):
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	start := time.Now()
	collect(context.Background(), del(f, 1, merged(1)), msgs, 50*time.Millisecond, 120*time.Millisecond)
	if el := time.Since(start); el > 400*time.Millisecond {
		t.Fatalf("collect took %v, want ~120ms cap", el)
	}
}

func event(action string, merged bool, base string) PullRequestEvent {
	var e PullRequestEvent
	e.Action = action
	e.PullRequest.Merged = merged
	e.PullRequest.Base.Ref = base
	return e
}

func TestShouldRefresh(t *testing.T) {
	cases := []struct {
		name string
		ev   PullRequestEvent
		want bool
	}{
		{"merged into main", event("closed", true, "main"), true},
		{"merged into another branch", event("closed", true, "phase-1-x"), false},
		{"closed unmerged", event("closed", false, "main"), false},
		{"opened", event("opened", true, "main"), false},
		{"synchronize", event("synchronize", false, "main"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shouldRefresh(c.ev); got != c.want {
				t.Fatalf("shouldRefresh(%s) = %v, want %v", c.name, got, c.want)
			}
		})
	}
}

// A cancelled context must end sleepCtx immediately rather than blocking the
// reconnect backoff: that is what keeps `systemctl stop` prompt while the
// broker is down.
func TestSleepCtxStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if ok := sleepCtx(ctx, time.Hour); ok {
		t.Fatal("sleepCtx returned true after cancel")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("sleepCtx blocked for %v instead of returning on cancel", elapsed)
	}
}

func TestSleepCtxWaitsOutItsDuration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !sleepCtx(ctx, 10*time.Millisecond) {
		t.Fatal("sleepCtx returned false before its duration elapsed")
	}
}