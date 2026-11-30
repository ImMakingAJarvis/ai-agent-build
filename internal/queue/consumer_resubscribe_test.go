package queue

import (
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// TestConsumerResubscribeAfterConnClose covers the 2026-11-22 failure:
// the broker connection died (simulated here with a hard client-side
// close, which closes every channel exactly like a broker restart does)
// and the consumer must re-dial and re-subscribe to the same durable
// queue instead of going silent forever.
func TestConsumerResubscribeAfterConnClose(t *testing.T) {
	c, err := NewConn()
	if err != nil {
		t.Skipf("RabbitMQ unavailable: %v", err)
	}
	defer c.Close()

	q := "q.consumer-resubscribe"
	ch, err := c.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if _, err := ch.QueueDeclare(q, true, false, false, false, nil); err != nil {
		t.Fatalf("declare: %v", err)
	}
	ch.Close()
	defer func() {
		ch2, err := c.NewChannel()
		if err == nil {
			ch2.QueueDelete(q, false, false, false)
			ch2.Close()
		}
	}()

	cons := NewConsumer(c, func(Message) error { return nil })
	cons.running.Store(true)
	if nd := cons.resubscribe(q); nd == nil {
		t.Fatal("resubscribe on a live broker returned nil")
	}

	// Simulate the broker death: a hard close closes the connection,
	// every channel and every deliveries channel.
	c.mu.Lock()
	old := c.conn
	c.mu.Unlock()
	old.Close()

	if nd := cons.resubscribe(q); nd == nil {
		t.Fatal("resubscribe after connection close returned nil")
	}

	// The new subscription must actually receive: publish straight to
	// the durable queue on the re-dialled connection.
	ch3, err := c.NewChannel()
	if err != nil {
		t.Fatalf("channel after reconnect: %v", err)
	}
	defer ch3.Close()
	if err := ch3.Publish("", q, false, false, amqp.Publishing{Body: []byte("probe")}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	select {
	case d := <-cons.deliveries[q]:
		d.Ack(false)
	case <-time.After(3 * time.Second):
		t.Fatal("probe was not delivered on the re-subscribed channel")
	}
}
