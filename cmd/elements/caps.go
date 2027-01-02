package elements

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	amqp "github.com/rabbitmq/amqp091-go"
)

// delivery is the AMQP delivery returned by a reply-queue Get. Keeping the
// AMQP type here lets the production adapter and a fake broker share the same
// Body/Ack/Nack contract without opening a RabbitMQ connection in a test.
type delivery = amqp.Delivery

// capBroker is the broker surface used by Caps.Call. The production
// implementation is brokerAdapter; tests provide a fake implementation.
type capBroker interface {
	EnsureCapQueue(name string) error
	EnsureFlowQueue(name string) error
	Publish(msg queue.Message, routingKey string) error
	Get(queue string, autoAck bool) (delivery, bool, error)
}

// brokerAdapter adapts a queue connection to capBroker. A dedicated channel
// stays open for the duration of a Call so its deliveries can be acked or
// requeued before the channel is closed.
type brokerAdapter struct {
	conn *queue.Conn
	ch   *amqp.Channel
}

func (a *brokerAdapter) EnsureCapQueue(name string) error {
	return a.conn.EnsureCapQueue(name)
}

func (a *brokerAdapter) EnsureFlowQueue(name string) error {
	return a.conn.EnsureFlowQueue(name)
}

func (a *brokerAdapter) Publish(msg queue.Message, routingKey string) error {
	return a.conn.Publish(msg, routingKey)
}

func (a *brokerAdapter) Get(name string, autoAck bool) (delivery, bool, error) {
	if a.ch == nil || a.ch.IsClosed() {
		ch, err := a.conn.NewChannel()
		if err != nil {
			return delivery{}, false, err
		}
		a.ch = ch
	}
	return a.ch.Get(name, autoAck)
}

// DeleteFlow is separate from capBroker so a small fake only needs the four
// methods above. The production adapter implements it for Call's cleanup.
func (a *brokerAdapter) DeleteFlow(name string) error {
	return a.conn.DeleteFlow(name)
}

func (a *brokerAdapter) Close() {
	if a.ch != nil {
		_ = a.ch.Close()
	}
}

// Caps submits capability requests and waits for their results. conn is the
// production connection; broker is the test seam and is nil in production.
// pollInterval and logInterval default to 5s and 1m when left zero.
type Caps struct {
	conn   *queue.Conn
	source string
	log    *slog.Logger

	broker       capBroker
	pollInterval time.Duration
	logInterval  time.Duration
}

// NewCaps connects to the broker, retrying with backoff until ctx is done.
// RABBIT_URL and BROKER_URL are accepted for elements callers; with neither
// set, queue.NewConn uses its normal RABBITMQ_URL/shared-settings resolution.
func NewCaps(ctx context.Context) (*Caps, error) {
	conn, err := connectWithRetry(ctx)
	if err != nil {
		return nil, err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil)).With("service", "elements")
	return &Caps{conn: conn, source: "elements", log: logger}, nil
}

// connectWithRetry dials the broker, backing off until it is reachable. The
// explicit URL options preserve the elements environment aliases; with no
// alias, queue.NewConn uses its normal RABBITMQ_URL/shared-settings resolution.
func connectWithRetry(ctx context.Context) (*queue.Conn, error) {
	backoff := time.Second
	for {
		var conn *queue.Conn
		var err error
		if url := os.Getenv("RABBIT_URL"); url != "" {
			conn, err = queue.NewConnOpts(queue.DialOpts{URL: url})
		} else if url := os.Getenv("BROKER_URL"); url != "" {
			conn, err = queue.NewConnOpts(queue.DialOpts{URL: url})
		} else {
			conn, err = queue.NewConn()
		}
		if err == nil {
			return conn, nil
		}
		log.Printf("elements: broker not ready: %v", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// Call publishes one capability request and waits for the Result with the
// same correlation id. A non-OK Result is returned to the caller, not turned
// into a Go error; the stage runner decides how to settle it.
func (c *Caps) Call(
	ctx context.Context,
	capability string,
	input map[string]any,
	refs []string,
	outDir string,
	wait time.Duration,
) (*queue.Result, error) {
	if c == nil {
		return nil, errors.New("elements: nil Caps")
	}
	if ctx == nil {
		return nil, errors.New("elements: nil context")
	}

	broker := c.broker
	var adapter *brokerAdapter
	if broker == nil {
		if c.conn == nil {
			return nil, errors.New("elements: no broker connection")
		}
		adapter = &brokerAdapter{conn: c.conn}
		broker = adapter
		defer adapter.Close()
	}

	now := time.Now()
	random, err := capRandomHex()
	if err != nil {
		return nil, fmt.Errorf("elements: correlation id: %w", err)
	}
	corr := fmt.Sprintf("%s-%d", random, now.UnixMilli())
	reply := queue.FlowQueueName("elements-" + capability + "-" + corr)
	deadline := now.Add(wait)
	capQueue := queue.CapQueueName(capability)

	if err := broker.EnsureCapQueue(capQueue); err != nil {
		return nil, fmt.Errorf("ensure %s: %w", capQueue, err)
	}
	if err := broker.EnsureFlowQueue(reply); err != nil {
		return nil, fmt.Errorf("ensure %s: %w", reply, err)
	}

	msg := queue.Message{
		ID:            "elements-" + corr,
		Type:          "capability",
		CreatedAt:     now.UTC(),
		Source:        c.source,
		SchemaVersion: 2,
		Capability:    capability,
		ReplyTo:       reply,
		CorrelationID: corr,
		Input:         input,
		InputRefs:     refs,
		OutDir:        outDir,
		Deadline:      ptrTime(deadline),
	}
	if err := broker.Publish(msg, capQueue+".default"); err != nil {
		return nil, fmt.Errorf("publish %s: %w", capQueue, err)
	}

	logger := c.log
	if logger == nil {
		logger = slog.Default()
	}
	waitMessage := fmt.Sprintf("elements: waiting on %s (%s)", capability, corr)
	logger.Info(waitMessage)

	pollInterval := c.pollInterval
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	logInterval := c.logInterval
	if logInterval <= 0 {
		logInterval = time.Minute
	}
	lastLog := time.Now()

	for {
		if err := ctx.Err(); err != nil {
			return nil, capContextError(ctx, capability, wait)
		}
		if !time.Now().Before(deadline) {
			return nil, capTimeout(capability, wait)
		}

		del, ok, err := broker.Get(reply, false)
		if err != nil {
			return nil, fmt.Errorf("get %s: %w", reply, err)
		}
		if ok {
			res, match := matchCapResult(del.Body, corr)
			if match {
				if err := del.Ack(false); err != nil {
					return nil, fmt.Errorf("ack result on %s: %w", reply, err)
				}
				// The flow queue belongs to this call. Delete it after the
				// matching Result has been acked. A fake may omit DeleteFlow;
				// brokerAdapter always implements it.
				if deleter, ok := broker.(interface{ DeleteFlow(string) error }); ok {
					if err := deleter.DeleteFlow(reply); err != nil {
						logger.Warn("elements: delete reply queue", "queue", reply, "error", err)
					}
				} else if c.conn != nil {
					if err := c.conn.DeleteFlow(reply); err != nil {
						logger.Warn("elements: delete reply queue", "queue", reply, "error", err)
					}
				}
				return res, nil
			}
			// A foreign or malformed delivery is put back, not acked. The
			// next poll can therefore find our Result behind it.
			if err := del.Nack(false, true); err != nil {
				return nil, fmt.Errorf("requeue foreign message on %s: %w", reply, err)
			}
		}

		if err := ctx.Err(); err != nil {
			return nil, capContextError(ctx, capability, wait)
		}
		if !time.Now().Before(deadline) {
			return nil, capTimeout(capability, wait)
		}
		if time.Since(lastLog) >= logInterval {
			logger.Info(waitMessage)
			lastLog = time.Now()
		}

		waitFor := pollInterval
		if remaining := time.Until(deadline); remaining < waitFor {
			waitFor = remaining
		}
		if waitFor < 0 {
			waitFor = 0
		}
		select {
		case <-ctx.Done():
			return nil, capContextError(ctx, capability, wait)
		case <-time.After(waitFor):
		}
	}
}

func capRandomHex() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func ptrTime(t time.Time) *time.Time { return &t }

func matchCapResult(body []byte, corr string) (*queue.Result, bool) {
	res, err := queue.DecodeResult(body)
	if err != nil || res.Status == "" || res.CorrelationID != corr {
		return nil, false
	}
	return &res, true
}

func capTimeout(capability string, wait time.Duration) error {
	return fmt.Errorf("capability %s timed out after %s", capability, wait)
}

func capContextError(ctx context.Context, capability string, wait time.Duration) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return capTimeout(capability, wait)
	}
	return ctx.Err()
}
