package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The drain runs before the first subscribe, so a doorbell that was
// published and lost while this worker was busy can never strand its job:
// with work ready the loop hands it out and never parks at all.
func TestNextWaitDrainsBeforeWaiting(t *testing.T) {
	var order []string
	rec := &order
	ready := []*jobOut{{ID: "j1", Title: "first"}}

	d := nextWaitDeps{
		drain: func() (*jobOut, error) {
			*rec = append(*rec, "drain")
			if len(ready) == 0 {
				return nil, nil
			}
			j := ready[0]
			ready = ready[1:]
			return j, nil
		},
		park: func(ctx context.Context) (<-chan struct{}, error) {
			*rec = append(*rec, "park")
			return make(chan struct{}), nil
		},
		tick: make(<-chan time.Time),
		logf: func(string, ...any) {},
	}

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := nextWaitLoop(ctx, d, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "j1\tfirst\n"; got != want {
		t.Fatalf("output: got %q, want %q", got, want)
	}
	if len(*rec) != 1 || (*rec)[0] != "drain" {
		t.Fatalf("work was ready: got %v, want a drain and no park", *rec)
	}
}

// With nothing ready the worker drains first and only then subscribes —
// the order is the guarantee, so the record must read drain, park.
func TestNextWaitDrainsThenParks(t *testing.T) {
	var order []string
	woke := make(chan struct{}, 1)
	drains := 0

	d := nextWaitDeps{
		drain: func() (*jobOut, error) {
			order = append(order, "drain")
			drains++
			if drains < 2 {
				return nil, nil
			}
			return &jobOut{ID: "j2", Title: "after a doorbell"}, nil
		},
		park: func(ctx context.Context) (<-chan struct{}, error) {
			order = append(order, "park")
			go func() { woke <- struct{}{} }()
			return woke, nil
		},
		tick: make(<-chan time.Time),
		logf: func(string, ...any) {},
	}

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := nextWaitLoop(ctx, d, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "j2\tafter a doorbell\n"; got != want {
		t.Fatalf("output: got %q, want %q", got, want)
	}
	want := []string{"drain", "park", "drain"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order: got %v, want %v", order, want)
	}
}

// A dead broker is not a failed round: the worker says so once, with the
// credentials redacted, and keeps serving the queue on the poll timer.
func TestNextWaitPollsWhenBrokerDown(t *testing.T) {
	var logs []string
	ticks := make(chan time.Time, 1)
	drains := 0

	d := nextWaitDeps{
		drain: func() (*jobOut, error) {
			drains++
			if drains < 2 {
				return nil, nil
			}
			return &jobOut{ID: "j3", Title: "served by the poll"}, nil
		},
		park: func(ctx context.Context) (<-chan struct{}, error) {
			return nil, errors.New("queue: connect: dial tcp 127.0.0.1:5672: amqp://jarvis:sup3rs3cret@rabbit: connection refused")
		},
		tick: ticks,
		logf: func(format string, a ...any) {
			logs = append(logs, fmt.Sprintf(format, a...))
		},
	}

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() { ticks <- time.Now() }()
	if err := nextWaitLoop(ctx, d, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "j3\tserved by the poll\n"; got != want {
		t.Fatalf("output: got %q, want %q", got, want)
	}
	if len(logs) != 1 {
		t.Fatalf("notices: got %d, want 1 (once per streak): %v", len(logs), logs)
	}
	if strings.Contains(logs[0], "sup3rs3cret") {
		t.Fatalf("the broker error leaked a credential: %q", logs[0])
	}
	if !strings.Contains(logs[0], "REDACTED") {
		t.Fatalf("the broker error was not redacted: %q", logs[0])
	}
}

// A subscription that goes quiet is not a failed round: the poll timer
// runs beside it, so a worker whose broker connection died mid-wait still
// serves the queue. (Found live 2026-12-15: with the timer only on the
// broker-down path, `next -wait` blocked forever on a live-but-deaf
// connection.)
func TestNextWaitPollsBesideALiveSubscription(t *testing.T) {
	var order []string
	never := make(chan struct{}) // subscribed, and nothing will ever fire it
	ticks := make(chan time.Time)
	drains := 0

	d := nextWaitDeps{
		drain: func() (*jobOut, error) {
			order = append(order, "drain")
			drains++
			if drains < 2 {
				return nil, nil
			}
			return &jobOut{ID: "j4", Title: "found by the poll"}, nil
		},
		park: func(ctx context.Context) (<-chan struct{}, error) {
			order = append(order, "park")
			return never, nil
		},
		tick: ticks,
		logf: func(string, ...any) { t.Fatal("a live subscription must not report the broker down") },
	}

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// One tick, and nothing on the subscription: the loop must wake on the
	// timer and find the job on the next drain.
	go func() {
		select {
		case ticks <- time.Now():
		case <-ctx.Done():
		}
	}()
	if err := nextWaitLoop(ctx, d, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "j4\tfound by the poll\n"; got != want {
		t.Fatalf("output: got %q, want %q", got, want)
	}
	if want := []string{"drain", "park", "drain"}; strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order: got %v, want %v", order, want)
	}
}

// A drain error is the caller's to report: the worker does not swallow a
// store failure and keep pretending the queue is empty.
func TestNextWaitReportsDrainError(t *testing.T) {
	boom := errors.New("store unreadable")
	d := nextWaitDeps{
		drain: func() (*jobOut, error) { return nil, boom },
		park: func(ctx context.Context) (<-chan struct{}, error) {
			t.Fatal("parked after a drain error")
			return nil, nil
		},
		tick: make(<-chan time.Time),
		logf: func(string, ...any) {},
	}
	err := nextWaitLoop(context.Background(), d, &bytes.Buffer{})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v, want the drain error", err)
	}
}