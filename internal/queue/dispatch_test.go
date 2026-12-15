package queue

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The dispatch doorbells (card pgq-17): the bounded-queue arguments, the
// queue naming, the JSON shape, and — against a live broker — that a
// declared doorbell comes back with its message id and body, and that an
// unroutable one is returned instead of vanishing.

func TestDispatchArgs(t *testing.T) {
	args := DispatchArgs()
	if args["x-max-length"] != 100 {
		t.Errorf("x-max-length = %v, want 100", args["x-max-length"])
	}
	if args["x-overflow"] != "drop-head" {
		t.Errorf("x-overflow = %v, want drop-head", args["x-overflow"])
	}
	if args["x-message-ttl"] != 3600000 {
		t.Errorf("x-message-ttl = %v, want 3600000", args["x-message-ttl"])
	}
	if len(args) != 3 {
		t.Errorf("args = %v, want exactly the three bounds", args)
	}
}

func TestDispatchQueueName(t *testing.T) {
	if got := DispatchQueueName("brain.box"); got != "dispatch.brain.box" {
		t.Errorf("DispatchQueueName = %q, want dispatch.brain.box", got)
	}
}

func TestDeclareDispatchRejectsEmptyKey(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close()
	ch, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	defer ch.Close()
	if err := DeclareDispatch(ch, ""); err == nil {
		t.Fatal("DeclareDispatch with an empty key must fail")
	}
}

func TestDoorbellJSONShape(t *testing.T) {
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	body, err := json.Marshal(Doorbell{
		JobID: "job-x", Pool: "brain", Affinity: "anywhere",
		Reason: "requeued", OutboxID: 42, At: at,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"job_id", "pool", "affinity", "reason", "outbox_id", "at"} {
		if _, ok := m[key]; !ok {
			t.Errorf("doorbell json missing %q: %s", key, body)
		}
	}
	if m["outbox_id"] != float64(42) {
		t.Errorf("outbox_id = %v, want 42", m["outbox_id"])
	}
}

func TestDispatchDeclarePublishConsume(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close()

	// A routing key no live jobsd declares: unique per run, queue
	// dropped afterwards.
	key := "brain.jobq17test." + time.Now().UTC().Format("20060102T150405.000000")
	q := DispatchQueueName(key)
	t.Cleanup(func() { deleteQueue(t, conn, q) })

	// Declare on one channel ...
	ch, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if err := DeclareDispatch(ch, key); err != nil {
		t.Fatalf("declare: %v", err)
	}
	ch.Close()

	// ... publish on a FRESH one (the confirm-listener contract) ...
	pubCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("publish channel: %v", err)
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	d := Doorbell{
		JobID: "job-x", Pool: "brain", Affinity: "anywhere",
		Reason: "requeued", OutboxID: 42, At: at,
	}
	if err := PublishDoorbell(pubCh, key, d); err != nil {
		t.Fatalf("publish: %v", err)
	}
	pubCh.Close()

	// ... and read it back on a third: the queue exists, the message id
	// is the dedupe key, and the body round-trips.
	getCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("get channel: %v", err)
	}
	defer getCh.Close()
	msg, ok, err := getCh.Get(q, true)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !ok {
		t.Fatal("doorbell did not reach the dispatch queue")
	}
	if msg.MessageId != "jobq-42" {
		t.Errorf("message id = %q, want jobq-42", msg.MessageId)
	}
	if msg.ContentType != "application/json" {
		t.Errorf("content type = %q, want application/json", msg.ContentType)
	}
	var got Doorbell
	if err := json.Unmarshal(msg.Body, &got); err != nil {
		t.Fatalf("body: %v (%s)", err, msg.Body)
	}
	if got.JobID != d.JobID || got.Pool != d.Pool || got.Affinity != d.Affinity ||
		got.Reason != d.Reason || got.OutboxID != d.OutboxID {
		t.Errorf("doorbell round-trip = %+v, want %+v", got, d)
	}
	if !got.At.Equal(d.At) {
		t.Errorf("at = %v, want %v", got.At, d.At)
	}

	// The queue's arguments must match DispatchArgs exactly: a re-declare
	// with different args is a PRECONDITION_FAILED that kills the channel.
	argCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("arg channel: %v", err)
	}
	defer argCh.Close()
	if _, err := argCh.QueueDeclare(q, true, false, false, false, DispatchArgs()); err != nil {
		t.Errorf("re-declare with DispatchArgs: %v (queue arguments drifted)", err)
	}
}

func TestPublishDoorbellUnroutableReturns(t *testing.T) {
	conn := liveConn(t)
	defer conn.Close()

	// Make sure the exchange exists (DeclareDispatch does; a bare key
	// here must have no queue bound, so mandatory returns it).
	ch, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if err := ch.ExchangeDeclare(DispatchExchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	ch.Close()

	key := "brain.jobq17unrouted." + time.Now().UTC().Format("20060102T150405.000000")
	pubCh, err := conn.NewChannel()
	if err != nil {
		t.Fatalf("publish channel: %v", err)
	}
	defer pubCh.Close()
	err = PublishDoorbell(pubCh, key, Doorbell{
		JobID: "job-y", Pool: "brain", Affinity: "nowhere",
		Reason: "requeued", OutboxID: 43, At: time.Now().UTC(),
	})
	if err == nil {
		t.Fatal("unroutable doorbell must come back as an error, not vanish")
	}
	if !strings.Contains(err.Error(), "unroutable") {
		t.Errorf("error = %v, want it to say the doorbell was returned unroutable", err)
	}
}
