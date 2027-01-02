package capworker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

func TestLocationPriority(t *testing.T) {
	cases := map[string]int{
		"gpu":         10,
		"igpu":        5,
		"cpu":         1,
		"remote:box":  1,
		"":            1, // a worker that does not say where it runs is a cheap local one
		"unknown-loc": 1,
	}
	for loc, want := range cases {
		if got := LocationPriority(loc); got != want {
			t.Errorf("LocationPriority(%q) = %d, want %d", loc, got, want)
		}
	}
}

func TestEffectivePriority(t *testing.T) {
	w := New(Config{Cap: "x", Name: "x", Model: "x", Location: "gpu"})
	if got := w.effectivePriority(); got != 10 {
		t.Errorf("gpu worker priority = %d, want 10", got)
	}
	w = New(Config{Cap: "x", Name: "x", Model: "x", Location: "cpu", Priority: 7})
	if got := w.effectivePriority(); got != 7 {
		t.Errorf("explicit Priority override = %d, want 7", got)
	}
}

func TestNewDefaults(t *testing.T) {
	w := New(Config{Cap: "x", Name: "x", Model: "x"})
	if w.cfg.OutDirBase == "" {
		t.Error("OutDirBase default not filled in")
	}
	if !w.isLoaded() {
		t.Error("a worker starts loaded")
	}
	// No lease broker = un-gated: the worker never asks for a lease.
	if w.lease != nil {
		t.Error("a worker without a lease broker must have no lease manager (un-gated)")
	}
	// Heartbeats are on by default only when an events publisher exists.
	if w.cfg.HeartbeatS != 0 {
		t.Errorf("HeartbeatS without Events = %v, want 0", w.cfg.HeartbeatS)
	}
	withEvents := New(Config{Cap: "x", Name: "x", Model: "x", Events: &queue.EventPublisher{}})
	if withEvents.cfg.HeartbeatS != 30*time.Second {
		t.Errorf("HeartbeatS with Events = %v, want the 30s default", withEvents.cfg.HeartbeatS)
	}
}

// TestMetricsHandler scrapes the worker's own registry: the outcome series
// exist before the first delivery, and an observed delivery shows up.
func TestMetricsHandler(t *testing.T) {
	m := NewMetrics()
	m.Observe("ok", 1200*time.Millisecond)
	m.SetLoaded(false)
	m.SetInflight(1)
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	body, err := io.ReadAll(svrGet(t, srv.URL))
	if err != nil {
		t.Fatalf("scrape: %v", err)
	}
	text := string(body)
	for _, want := range []string{
		`capworker_deliveries_total{outcome="ok"} 1`,
		`capworker_loaded 0`,
		`capworker_inflight 1`,
		`capworker_handler_duration_seconds_bucket`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("scrape missing %q", want)
		}
	}
}

func svrGet(t *testing.T, url string) io.ReadCloser {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("get %s: %v", url, err)
	}
	return resp.Body
}

// fakeHandler returns a fixed Result and runs an optional side effect
// (e.g. writing the main step's artifact into OutDir).
type fakeHandler struct {
	res  queue.Result
	err  error
	side func(req queue.Message)
}

func (f fakeHandler) Handle(_ context.Context, req queue.Message) (queue.Result, error) {
	if f.side != nil {
		f.side(req)
	}
	return f.res, f.err
}

// fakeAck is the delivery's Acknowledger (no broker): it records what the
// SDK decided with the delivery.
type fakeAck struct {
	acked    bool
	nacked   bool
	rejected bool
}

func (f *fakeAck) Ack(uint64, bool) error { f.acked = true; return nil }
func (f *fakeAck) Nack(uint64, bool, bool) error {
	f.nacked = true
	return nil
}
func (f *fakeAck) Reject(uint64, bool) error { f.rejected = true; return nil }

// deliverPostStep drives one delivery of req through Worker.handle with no
// broker: req.ReplyTo stays empty, so finish takes the marker+ack path
// (no publish). It returns the Result the SDK stored in the DoneMarker —
// the one that would have been published.
func deliverPostStep(t *testing.T, w *Worker, req queue.Message) queue.Result {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	fa := &fakeAck{}
	del := amqp.Delivery{Body: body, Acknowledger: fa}
	w.handle(context.Background(), del)
	if !fa.acked {
		t.Fatalf("delivery not acked (nacked=%v rejected=%v)", fa.nacked, fa.rejected)
	}
	b, err := os.ReadFile(queue.DoneMarker(req.OutDir, req.CorrelationID))
	if err != nil {
		t.Fatalf("read done marker: %v", err)
	}
	res, err := queue.DecodeResult(b)
	if err != nil {
		t.Fatalf("decode stored result: %v", err)
	}
	return res
}

// TestPostStepOK: a zero-exit post step leaves the Result ok and records
// the step and its trimmed stdout in Data.
func TestPostStepOK(t *testing.T) {
	outDir := t.TempDir()
	w := New(Config{Cap: "echo", Name: "echo@cpu", Model: "echo",
		Handler: fakeHandler{res: queue.Result{Status: queue.ResultOK}}})
	req := queue.Message{
		ID: "m1", CorrelationID: "ps-ok", Capability: "echo",
		OutDir: outDir, PostStep: "echo hi",
	}
	res := deliverPostStep(t, w, req)
	if res.Status != queue.ResultOK {
		t.Errorf("status = %q, want ok", res.Status)
	}
	if res.Data["post_step"] != "ok" {
		t.Errorf("Data[post_step] = %v, want ok", res.Data["post_step"])
	}
	if res.Data["post_step_output"] != "hi" {
		t.Errorf("Data[post_step_output] = %v, want hi", res.Data["post_step_output"])
	}
}

// TestPostStepFailure: a non-zero exit marks the Result an error carrying
// the exit code, and the main step's artifacts are left untouched.
func TestPostStepFailure(t *testing.T) {
	outDir := t.TempDir()
	art := filepath.Join(outDir, "out.txt")
	w := New(Config{Cap: "echo", Name: "echo@cpu", Model: "echo",
		Handler: fakeHandler{
			res: queue.Result{Status: queue.ResultOK, Artifacts: []string{art}},
			side: func(req queue.Message) {
				if err := os.WriteFile(art, []byte("main step output"), 0o644); err != nil {
					t.Errorf("write artifact: %v", err)
				}
			},
		}})
	req := queue.Message{
		ID: "m2", CorrelationID: "ps-fail", Capability: "echo",
		OutDir: outDir, PostStep: "echo bad && exit 3",
	}
	res := deliverPostStep(t, w, req)
	if res.Status != queue.ResultError {
		t.Errorf("status = %q, want error", res.Status)
	}
	if !strings.Contains(res.Error, "exit 3") {
		t.Errorf("error = %q, want it to contain %q", res.Error, "exit 3")
	}
	if _, err := os.Stat(art); err != nil {
		t.Errorf("main step's artifact missing after a failed post step: %v", err)
	}
}

// TestPostStepTimeout: a post step that outlives the (shortened) timeout
// marks the Result an error carrying the timeout.
func TestPostStepTimeout(t *testing.T) {
	outDir := t.TempDir()
	w := New(Config{Cap: "echo", Name: "echo@cpu", Model: "echo",
		Handler: fakeHandler{res: queue.Result{Status: queue.ResultOK}}})
	w.postStepTimeout = 200 * time.Millisecond
	req := queue.Message{
		ID: "m3", CorrelationID: "ps-timeout", Capability: "echo",
		OutDir: outDir, PostStep: "sleep 10",
	}
	res := deliverPostStep(t, w, req)
	if res.Status != queue.ResultError {
		t.Errorf("status = %q, want error", res.Status)
	}
	if !strings.Contains(res.Error, "timeout") {
		t.Errorf("error = %q, want it to contain %q", res.Error, "timeout")
	}
}

// TestNoPostStep: an empty PostStep runs nothing and adds no Data key.
func TestNoPostStep(t *testing.T) {
	outDir := t.TempDir()
	w := New(Config{Cap: "echo", Name: "echo@cpu", Model: "echo",
		Handler: fakeHandler{res: queue.Result{Status: queue.ResultOK}}})
	req := queue.Message{
		ID: "m4", CorrelationID: "ps-none", Capability: "echo",
		OutDir: outDir,
	}
	res := deliverPostStep(t, w, req)
	if res.Status != queue.ResultOK {
		t.Errorf("status = %q, want ok", res.Status)
	}
	if _, ok := res.Data["post_step"]; ok {
		t.Errorf("Data[post_step] = %v without a post step", res.Data)
	}
}

// TestStaleTimeoutMarkerDoesNotBlockRetry: a timeout from an earlier request
// is not proof that this request already did work. A retry with the same
// correlation id must run the handler and replace the stale marker with its
// own completed Result.
func TestStaleTimeoutMarkerDoesNotBlockRetry(t *testing.T) {
	outDir := t.TempDir()
	corr := "photo-retry"
	if err := writeMarker(outDir, corr, queue.Result{
		Status: queue.ResultTimeout,
		Error:  "deadline passed before the worker picked up the request",
	}); err != nil {
		t.Fatalf("write stale marker: %v", err)
	}
	called := false
	w := New(Config{Cap: "echo", Name: "echo@cpu", Model: "echo",
		Handler: fakeHandler{res: queue.Result{Status: queue.ResultOK}, side: func(queue.Message) {
			called = true
		}}})
	req := queue.Message{ID: "new-request", CorrelationID: corr, Capability: "echo", OutDir: outDir}
	res := deliverPostStep(t, w, req)
	if !called {
		t.Error("handler was not called for a retry with a stale timeout marker")
	}
	if res.Status != queue.ResultOK {
		t.Errorf("status = %q, want the new request's ok result", res.Status)
	}
}

// TestDeadlineTimeoutIsNotCached: an expired request is answered without
// creating a done marker, so a later request with the same correlation id can
// be picked up and run.
func TestDeadlineTimeoutIsNotCached(t *testing.T) {
	outDir := t.TempDir()
	corr := "expired-request"
	called := false
	w := New(Config{Cap: "echo", Name: "echo@cpu", Model: "echo",
		Handler: fakeHandler{res: queue.Result{Status: queue.ResultOK}, side: func(queue.Message) {
			called = true
		}}})
	deadline := time.Now().Add(-time.Minute)
	req := queue.Message{
		ID: "expired", CorrelationID: corr, Capability: "echo",
		OutDir: outDir, Deadline: &deadline,
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	fa := &fakeAck{}
	w.handle(context.Background(), amqp.Delivery{Body: body, Acknowledger: fa})
	if !fa.acked {
		t.Fatalf("delivery not acked (nacked=%v rejected=%v)", fa.nacked, fa.rejected)
	}
	if called {
		t.Error("handler ran for an expired request")
	}
	if _, err := os.Stat(queue.DoneMarker(outDir, corr)); err == nil || !os.IsNotExist(err) {
		t.Errorf("timeout left a done marker (stat error = %v)", err)
	}
}
