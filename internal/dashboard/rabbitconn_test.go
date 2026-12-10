package dashboard

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// deadBrokerURL points at a local port nothing listens on: both the lazy
// dial in rabbit() and the fallback dial in checkRabbitMQ fail fast
// (connection refused), so these tests run without a broker. RABBITMQ_URL
// is set explicitly because queue.NewConn reads it — on a dev box a real
// broker may be published on the default localhost:5672.
const deadBrokerURL = "amqp://jarvis:jarvis-local@127.0.0.1:1"

// With the broker unreachable, rabbit() must return nil (no panic, no
// hang) and every rabbit path must degrade cleanly: checkRabbitMQ false,
// getQueueDepths an error (it used to return (nil, nil), which rendered
// as empty queues with no log line and hid the dead connection), pending
// queues nil, and the dead-letters handler 502.
func TestRabbitUnreachable(t *testing.T) {
	t.Setenv("RABBITMQ_URL", deadBrokerURL)
	s := &Server{amqpURL: deadBrokerURL}

	if conn := s.rabbit(); conn != nil {
		t.Fatalf("rabbit() = %v, want nil with broker down", conn)
	}
	if s.checkRabbitMQ() {
		t.Error("checkRabbitMQ() = true, want false with broker down")
	}
	depths, err := s.getQueueDepths()
	if err == nil {
		t.Error("getQueueDepths() error = nil, want error (was silently (nil, nil))")
	}
	if depths != nil {
		t.Errorf("getQueueDepths() depths = %v, want nil", depths)
	}
	if p := s.getPendingQueues(); p != nil {
		t.Errorf("getPendingQueues() = %v, want nil", p)
	}
	w := httptest.NewRecorder()
	s.handleDeadLetters(w, httptest.NewRequest("GET", "/api/dead-letters", nil))
	if w.Code != http.StatusBadGateway {
		t.Errorf("GET /api/dead-letters = %d, want 502", w.Code)
	}
}