// capresult_test.go covers the per-task capability result router (card
// m6-4b): the waiter per op, the delivery by correlation id (the op
// id), the per-op deadline, the delivered-once guarantee, and the cancel
// path. Pure — no broker: the tests deliver Results through
// deliverCapResults the way the taskreplies consumer would.
package loop

import (
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// TestCapResultGoesToItsWaiter: two ops of one job wait, and a Result
// with CorrelationID "op-2" reaches only op-2's channel.
func TestCapResultGoesToItsWaiter(t *testing.T) {
	l := New(Deps{})
	ch1, c1 := l.AttachCapResult("job-1", "op-1", time.Time{})
	defer c1()
	ch2, c2 := l.AttachCapResult("job-1", "op-2", time.Time{})
	defer c2()

	errc := make(chan error, 1)
	go func() { errc <- l.deliverCapResults("job-1", queue.Result{CorrelationID: "op-2", Status: queue.ResultOK}) }()
	select {
	case r := <-ch2:
		if r.CorrelationID != "op-2" || r.Status != queue.ResultOK {
			t.Fatalf("op-2 received %q/%q, want op-2/%s", r.CorrelationID, r.Status, queue.ResultOK)
		}
	case <-time.After(time.Second):
		t.Fatal("op-2 never received its Result")
	}
	if err := <-errc; err != nil {
		t.Fatalf("deliverCapResults: %v", err)
	}
	select {
	case r := <-ch1:
		t.Fatalf("op-1 received a Result addressed to op-2: %q", r.CorrelationID)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestCapResultNoWaiterDrops: a Result for an unknown correlation id is
// dropped — nil is returned (the delivery is acked), nothing panics, and
// nothing is received. The jobID namespaces the waiters too: the same op
// id in another job has no waiter here either.
func TestCapResultNoWaiterDrops(t *testing.T) {
	l := New(Deps{})
	if err := l.deliverCapResults("job-1", queue.Result{CorrelationID: "unknown", Status: queue.ResultOK}); err != nil {
		t.Fatalf("delivery for an unknown op: %v", err)
	}
	ch, cancel := l.AttachCapResult("job-1", "op-1", time.Time{})
	defer cancel()
	if err := l.deliverCapResults("job-2", queue.Result{CorrelationID: "op-1", Status: queue.ResultOK}); err != nil {
		t.Fatalf("delivery to the wrong job: %v", err)
	}
	select {
	case <-ch:
		t.Fatal("job-1's waiter received a Result delivered to job-2")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestCapResultDeadline: with a 100 ms deadline and no delivery, the
// channel receives the timeout Result.
func TestCapResultDeadline(t *testing.T) {
	l := New(Deps{})
	ch, cancel := l.AttachCapResult("job-1", "op-1", time.Now().Add(100*time.Millisecond))
	defer cancel()
	select {
	case r := <-ch:
		if r.Status != queue.ResultTimeout {
			t.Fatalf("status %q, want %q", r.Status, queue.ResultTimeout)
		}
		if r.CorrelationID != "op-1" {
			t.Fatalf("correlation id %q, want op-1", r.CorrelationID)
		}
		if r.Error != "capability deadline passed" {
			t.Fatalf("error %q, want %q", r.Error, "capability deadline passed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the deadline passed and no timeout Result arrived")
	}
}

// TestCapResultDeliveredOnce: after the first receive, a second Result
// for the same op is dropped — the registration is gone, so the delivery
// returns nil and the channel receives nothing more.
func TestCapResultDeliveredOnce(t *testing.T) {
	l := New(Deps{})
	ch, cancel := l.AttachCapResult("job-1", "op-1", time.Time{})
	defer cancel()

	errc := make(chan error, 1)
	go func() { errc <- l.deliverCapResults("job-1", queue.Result{CorrelationID: "op-1", Status: queue.ResultOK}) }()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("the first Result was not delivered")
	}
	if err := <-errc; err != nil {
		t.Fatalf("first delivery: %v", err)
	}
	if err := l.deliverCapResults("job-1", queue.Result{CorrelationID: "op-1", Status: queue.ResultOK}); err != nil {
		t.Fatalf("second delivery: %v", err)
	}
	select {
	case <-ch:
		t.Fatal("the waiter received a second Result for the same op")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestAttachCapResultCancel: the returned cancel removes the waiter — a
// later delivery for the op is dropped. Cancel is idempotent, and a late
// cancel cannot remove a waiter that replaced this one (card m6-4e
// defers the cancel across a restart re-attach).
func TestAttachCapResultCancel(t *testing.T) {
	l := New(Deps{})
	ch, cancel := l.AttachCapResult("job-1", "op-1", time.Time{})
	cancel()
	if err := l.deliverCapResults("job-1", queue.Result{CorrelationID: "op-1", Status: queue.ResultOK}); err != nil {
		t.Fatalf("delivery after cancel: %v", err)
	}
	select {
	case <-ch:
		t.Fatal("a cancelled waiter received a Result")
	case <-time.After(100 * time.Millisecond):
	}

	cancel() // idempotent
	ch2, cancel2 := l.AttachCapResult("job-1", "op-1", time.Time{})
	defer cancel2()
	cancel() // late: this waiter is gone, the re-attached one must survive
	errc := make(chan error, 1)
	go func() { errc <- l.deliverCapResults("job-1", queue.Result{CorrelationID: "op-1", Status: queue.ResultOK}) }()
	select {
	case <-ch2:
	case <-time.After(time.Second):
		t.Fatal("a late cancel removed the re-attached waiter")
	}
	if err := <-errc; err != nil {
		t.Fatalf("delivery to the re-attached waiter: %v", err)
	}
}
