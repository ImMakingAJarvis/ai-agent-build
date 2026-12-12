package hermes

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/capworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

func TestCaptionFromResultIndex(t *testing.T) {
	dir := t.TempDir()
	idx := map[string]any{
		"capability": "image.describe",
		"images": []map[string]any{
			{"file": "/a.png", "caption": "a  red   panda\nin snow", "tags": []string{"animal"}},
			{"file": "/b.png", "caption": "a screenshot of a dashboard", "tags": []string{}},
			{"file": "/c.png", "caption": "third", "tags": []string{}},
			{"file": "/d.png", "caption": "fourth", "tags": []string{}},
		},
	}
	b, _ := json.Marshal(idx)
	indexPath := filepath.Join(dir, "index.json")
	if err := os.WriteFile(indexPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	r := queue.Result{Status: queue.ResultOK, Summary: "described 4 image(s)", Artifacts: []string{indexPath}}
	got := CaptionFromResult(r)
	for _, want := range []string{"a red panda in snow", "dashboard", "third", "and 1 more image"} {
		if !strings.Contains(got, want) {
			t.Errorf("caption missing %q:\n%s", want, got)
		}
	}
}

func TestCaptionFromResultFallbacks(t *testing.T) {
	r := queue.Result{Status: queue.ResultOK, Summary: "described 1 image(s) (cpu)"}
	if got := CaptionFromResult(r); got != "described 1 image(s) (cpu)" {
		t.Errorf("summary fallback = %q", got)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "index.json")
	os.WriteFile(p, []byte(`{"capability":"other"}`), 0o644)
	r2 := queue.Result{Status: queue.ResultOK, Artifacts: []string{p}}
	if got := CaptionFromResult(r2); got != "(the worker returned no description)" {
		t.Errorf("placeholder fallback = %q", got)
	}
}

// ---- live round-trip (RabbitMQ on RABBITMQ_URL; skips off this machine,
// same gating and scratch-queue hygiene as cmd/jarvis-mq/call_live_test.go)

const callTestCap = "hermescalltest"

type echoHandler struct{}

func (echoHandler) Handle(_ context.Context, req queue.Message) (queue.Result, error) {
	return queue.Result{
		Status:  queue.ResultOK,
		Summary: "call-test: " + req.CorrelationID,
		Data:    map[string]any{"refs": req.InputRefs},
	}, nil
}

type slowHandler struct{ d time.Duration }

func (h slowHandler) Handle(ctx context.Context, _ queue.Message) (queue.Result, error) {
	select {
	case <-ctx.Done():
		return queue.Result{}, ctx.Err()
	case <-time.After(h.d):
	}
	return queue.Result{Status: queue.ResultOK}, nil
}

func openCallTestBroker(t *testing.T) *queue.Conn {
	t.Helper()
	c, err := queue.NewConn()
	if err != nil {
		t.Skipf("RabbitMQ unavailable: %v", err)
	}
	t.Cleanup(c.Close)
	qname := queue.CapQueueName(callTestCap)
	if err := c.EnsureCapQueue(qname); err != nil {
		t.Fatalf("ensure %s: %v", qname, err)
	}
	ch, err := c.NewChannel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	if _, err := ch.QueuePurge(qname, false); err != nil {
		t.Fatalf("purge %s: %v", qname, err)
	}
	ch.Close()
	t.Cleanup(func() {
		ch, err := c.NewChannel()
		if err != nil {
			return
		}
		defer ch.Close()
		ch.QueueDelete(qname, false, false, false)
	})
	return c
}

func TestCallCapabilityRoundTrip(t *testing.T) {
	c := openCallTestBroker(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go capworker.New(capworker.Config{
		Cap: callTestCap, Name: callTestCap + "@cpu/call-test", Model: "echo",
		Location: "cpu", Conn: c, Handler: echoHandler{},
		OutDirBase: t.TempDir(), Log: log.New(io.Discard, "", 0),
	}).Run(ctx)

	res, err := CallCapability(c, callTestCap, []string{"/tmp/x.png"}, nil, 30*time.Second)
	if err != nil {
		t.Fatalf("CallCapability: %v", err)
	}
	if res.Status != queue.ResultOK || res.CorrelationID == "" {
		t.Errorf("result = %+v, want ok with a correlation id", res)
	}
}

func TestCallCapabilityTimeout(t *testing.T) {
	c := openCallTestBroker(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go capworker.New(capworker.Config{
		Cap: callTestCap, Name: callTestCap + "@cpu/call-test-slow", Model: "echo",
		Location: "cpu", Conn: c, Handler: slowHandler{5 * time.Second},
		OutDirBase: t.TempDir(), Log: log.New(io.Discard, "", 0),
	}).Run(ctx)

	if _, err := CallCapability(c, callTestCap, nil, nil, time.Second); err == nil {
		t.Fatal("a worker slower than the timeout must fail the call")
	}
}