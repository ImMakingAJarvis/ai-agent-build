package api

import (
	"fmt"
	"testing"
	"time"
)

func TestPublishAssignsIncreasingIDs(t *testing.T) {
	b := NewBroker(16)
	_, ch, cancel := b.Subscribe()
	defer cancel()
	for i := 0; i < 5; i++ {
		b.Publish(Event{Type: "tick", JobID: "j1"})
	}
	for i := 0; i < 5; i++ {
		select {
		case e := <-ch:
			if e.ID != int64(i+1) {
				t.Fatalf("event %d: ID = %d, want %d", i, e.ID, i+1)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for event %d", i)
		}
	}
}

// TestSlowSubscriberDroppedNotBlocking pins the contract a publisher
// relies on: Publish must never block on a full subscriber channel, and
// the events the slow subscriber loses are dropped, not queued.
func TestSlowSubscriberDroppedNotBlocking(t *testing.T) {
	b := NewBroker(1)
	_, ch, cancel := b.Subscribe()
	defer cancel()
	done := make(chan struct{})
	go func() {
		b.Publish(Event{Type: "a"})
		b.Publish(Event{Type: "b"})
		b.Publish(Event{Type: "c"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on a full subscriber channel")
	}
	// Exactly the buffered event survives.
	select {
	case e := <-ch:
		if e.Type != "a" {
			t.Fatalf("first event = %q, want %q", e.Type, "a")
		}
	case <-time.After(time.Second):
		t.Fatal("expected the buffered event")
	}
	// And the channel is now empty: b and c were dropped.
	select {
	case e := <-ch:
		t.Fatalf("unexpected event %q", e.Type)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestUnsubscribeClosesChannel(t *testing.T) {
	b := NewBroker(1)
	_, ch, cancel := b.Subscribe()
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("channel was not closed by unsubscribe")
		}
	case <-time.After(time.Second):
		t.Fatal("unsubscribe did not close the channel")
	}
	// A second unsubscribe must be a no-op, not a double close.
	cancel()
	// A publish after the unsubscribe must not resurrect the channel.
	b.Publish(Event{Type: "x"})
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("closed channel delivered an event")
		}
	case <-time.After(50 * time.Millisecond):
	}
}

// TestCloseEndsSubscribers covers the other way a stream ends: the
// broker closes and every subscriber's channel closes with it.
func TestCloseEndsSubscribers(t *testing.T) {
	b := NewBroker(1)
	_, ch, cancel := b.Subscribe()
	b.Close()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("Close did not close the subscriber channel")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not close the subscriber channel")
	}
	cancel() // must stay safe after Close
	// A publish after Close is a no-op and does not panic.
	b.Publish(Event{Type: "after-close"})
	// A subscribe after Close gets an already-closed channel.
	_, ch2, cancel2 := b.Subscribe()
	defer cancel2()
	select {
	case _, ok := <-ch2:
		if ok {
			t.Fatal("post-Close channel was not closed")
		}
	case <-time.After(time.Second):
		t.Fatal("post-Close channel was not closed")
	}
}

// TestSubscriberIdentity covers card m9-6b: a new subscriber appears in
// Subs with its counter id and an RFC3339 Since; a Publish bumps its
// Events and sets LastEvent to "<Type>/<event id>".
func TestBrokerSubsIdentity(t *testing.T) {
	b := NewBroker(16)
	if got := b.Subs(); got != nil {
		t.Fatalf("Subs() with no subscribers = %+v, want nil", got)
	}
	sub1, ch1, cancel1 := b.Subscribe()
	_, _, cancel2 := b.Subscribe()
	defer cancel1()
	defer cancel2()
	if sub1.ID != "s1" || sub1.Since == "" {
		t.Fatalf("first subscriber = %+v, want id s1 and a non-empty Since", sub1)
	}
	if _, err := time.Parse(time.RFC3339, sub1.Since); err != nil {
		t.Fatalf("Since %q is not RFC3339: %v", sub1.Since, err)
	}
	subs := b.Subs()
	if len(subs) != 2 || subs[0].ID != "s1" || subs[1].ID != "s2" {
		t.Fatalf("Subs() = %+v, want s1 then s2", subs)
	}
	if subs[0].Since == "" || subs[0].Events != 0 || subs[0].Dropped != 0 || subs[0].LastEvent != "" {
		t.Fatalf("fresh subscriber in Subs = %+v, want zero counters and a Since", subs[0])
	}

	b.Publish(Event{Type: "tick", JobID: "j1"})
	select {
	case e := <-ch1:
		if e.ID != 1 || e.Type != "tick" {
			t.Fatalf("event = %+v, want id 1 type tick", e)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the event")
	}
	subs = b.Subs()
	if subs[0].Events != 1 || subs[0].LastEvent != "tick/1" {
		t.Fatalf("s1 after publish = %+v, want Events 1, LastEvent tick/1", subs[0])
	}
}

// TestSubsCountsDropped pins the drop counter: with a buffer of 1 the
// first event is delivered and the later ones are dropped, and the
// subscriber's counters say so.
func TestBrokerSubsCountsDropped(t *testing.T) {
	b := NewBroker(1)
	_, ch, cancel := b.Subscribe()
	defer cancel()
	b.Publish(Event{Type: "a"}) // buffered: delivered
	b.Publish(Event{Type: "b"}) // channel full: dropped
	b.Publish(Event{Type: "c"}) // dropped
	subs := b.Subs()
	if len(subs) != 1 {
		t.Fatalf("Subs() = %+v, want one subscriber", subs)
	}
	if subs[0].Events != 1 || subs[0].Dropped != 2 {
		t.Fatalf("counters = %+v, want Events 1, Dropped 2", subs[0])
	}
	if subs[0].LastEvent != "a/1" {
		t.Fatalf("LastEvent = %q, want a/1", subs[0].LastEvent)
	}
	select {
	case <-ch:
	default:
		t.Fatal("the buffered event vanished")
	}
}

// TestSubsDoneRemovesSubscriber: done() takes the subscriber out of the
// snapshot (and closes its channel), leaving the others in order.
func TestBrokerSubsDoneRemovesSubscriber(t *testing.T) {
	b := NewBroker(4)
	_, _, cancel1 := b.Subscribe()
	_, ch2, cancel2 := b.Subscribe()
	if len(b.Subs()) != 2 {
		t.Fatalf("Subs() = %+v, want two subscribers", b.Subs())
	}
	cancel1()
	subs := b.Subs()
	if len(subs) != 1 || subs[0].ID != "s2" {
		t.Fatalf("Subs() after done() = %+v, want only s2", subs)
	}
	cancel2()
	if got := b.Subs(); got != nil {
		t.Fatalf("Subs() after every done() = %+v, want nil", got)
	}
	select {
	case _, ok := <-ch2:
		if ok {
			t.Fatal("done() did not close the subscriber channel")
		}
	case <-time.After(time.Second):
		t.Fatal("done() did not close the subscriber channel")
	}
}

// TestSubsSortsNumerically pins the snapshot order for ids past s9:
// ids are assigned in connect order, so s10 follows s9, not s1.
func TestBrokerSubsSortsNumerically(t *testing.T) {
	b := NewBroker(1)
	for i := 0; i < 11; i++ {
		_, _, cancel := b.Subscribe()
		defer cancel()
	}
	subs := b.Subs()
	if len(subs) != 11 {
		t.Fatalf("Subs() has %d entries, want 11", len(subs))
	}
	for i, s := range subs {
		if want := fmt.Sprintf("s%d", i+1); s.ID != want {
			t.Fatalf("Subs()[%d].ID = %q, want %q", i, s.ID, want)
		}
	}
}
