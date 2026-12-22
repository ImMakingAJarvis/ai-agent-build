package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// TestMetricsRegistryExposesCardNames is the plan card's first assertion:
// the jobsd registry exposes the four metric names, with the right kinds.
func TestMetricsRegistryExposesCardNames(t *testing.T) {
	reg := prometheus.NewRegistry()
	newMetrics(reg)

	fams, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	got := map[string]string{}
	for _, f := range fams {
		got[f.GetName()] = f.GetType().String()
	}
	want := map[string]string{
		"jobsd_outbox_pending":              dto.MetricType_GAUGE.String(),
		"jobsd_publish_total":               dto.MetricType_COUNTER.String(),
		"jobsd_mirror_errors_total":         dto.MetricType_COUNTER.String(),
		"jobsd_relay_pass_duration_seconds": dto.MetricType_HISTOGRAM.String(),
	}
	for name, kind := range want {
		if g, ok := got[name]; !ok {
			t.Errorf("registry is missing %s", name)
		} else if g != kind {
			t.Errorf("%s: got type %s, want %s", name, g, kind)
		}
	}
	if len(got) != len(want) {
		t.Errorf("registry exposes %d families, want %d: %v", len(got), len(want), got)
	}
}

// discardLog is a jobdb.Logger that throws away everything.
type discardLog struct{}

func (discardLog) Printf(string, ...any) {}

// TestPublishCountsOkAndError covers the publisher's metric wiring
// without a broker: an injected publish stub decides the outcome and the
// counter labels follow it.
func TestPublishCountsOkAndError(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newMetrics(reg)

	fail := errors.New("broker down (stub)")
	pub := &doorbellPublisher{
		m:     m,
		logf:  func(string, ...any) {},
		known: map[string]bool{"box.local": true}, // skip the declare step
		publishFn: func(_ *amqp.Channel, key string, _ int64, _ string) error {
			return fail
		},
	}
	if err := pub.publish("box.local", 1, "job-1"); !errors.Is(err, fail) {
		t.Fatalf("publish returned %v, want the stub error", err)
	}
	if v := counterValue(t, reg, "jobsd_publish_total", map[string]string{"result": "error"}); v != 1 {
		t.Errorf("jobsd_publish_total{result=error} = %v, want 1", v)
	}

	okPub := &doorbellPublisher{
		m:     m,
		logf:  func(string, ...any) {},
		known: map[string]bool{"box.local": true},
		publishFn: func(_ *amqp.Channel, key string, _ int64, _ string) error {
			return nil
		},
	}
	if err := okPub.publish("box.local", 2, "job-2"); err != nil {
		t.Fatalf("publish returned %v, want nil", err)
	}
	if v := counterValue(t, reg, "jobsd_publish_total", map[string]string{"result": "ok"}); v != 1 {
		t.Errorf("jobsd_publish_total{result=ok} = %v, want 1", v)
	}
}

func counterValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()
	fams, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, f := range fams {
		if f.GetName() != name {
			continue
		}
		for _, metric := range f.GetMetric() {
			match := true
			for k, v := range labels {
				found := false
				for _, lp := range metric.GetLabel() {
					if lp.GetName() == k && lp.GetValue() == v {
						found = true
					}
				}
				if !found {
					match = false
				}
			}
			if match {
				return metric.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("no series for %s %v", name, labels)
	return 0
}

// TestRelayLoopStopsOnContextCancellation is the plan card's second
// assertion: the relay loop jobsd runs stops cleanly when the context is
// cancelled — RelayLoop returns ctx.Err() promptly and the pass hook has
// fired for the startup pass. Needs a real PostgreSQL: jobdbtest skips
// without JARVIS_TEST_PG_DSN (scripts/test-pg).
func TestRelayLoopStopsOnContextCancellation(t *testing.T) {
	pool := jobdbtest.New(t)

	var passes int
	opts := jobdb.RelayOptions{
		OnPass: func(d time.Duration, published int, err error) {
			if err != nil {
				t.Errorf("relay pass error: %v", err)
			}
			passes++
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- jobdb.RelayLoop(ctx, pool, opts,
			func(key string, id int64, jobID string) error { return nil },
			discardLog{})
	}()

	// The startup pass runs before the select; wait for it, then cancel.
	deadline := time.Now().Add(10 * time.Second)
	for passes == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if passes == 0 {
		t.Fatal("startup pass never ran")
	}
	cancel()

	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("RelayLoop returned %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RelayLoop did not stop within 10s of cancellation")
	}
}
