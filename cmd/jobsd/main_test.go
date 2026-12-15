package main

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

func TestPoolLabel(t *testing.T) {
	cases := []struct {
		name string
		d    jobdb.Doorbell
		key  string
		want string
	}{
		{"job pool wins", jobdb.Doorbell{Pool: "brain"}, "igpu.box", "brain"},
		{"purged job falls back to the key", jobdb.Doorbell{}, "igpu.box", "igpu"},
		{"empty everything is unknown", jobdb.Doorbell{}, "", "unknown"},
		{"dotted key without pool", jobdb.Doorbell{}, ".box", "unknown"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := poolLabel(c.d, c.key); got != c.want {
				t.Errorf("poolLabel = %q, want %q", got, c.want)
			}
		})
	}
}

func TestNewMetricsRegisters(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newMetrics(reg)
	if m == nil {
		t.Fatal("newMetrics returned nil")
	}
	// Every metric the card names is gatherable under its jobsd_ name.
	// A CounterVec only gathers once a label value exists, so touch one.
	m.doorbells.WithLabelValues("brain").Inc()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	want := map[string]bool{
		"jobsd_outbox_pending":        false,
		"jobsd_outbox_oldest_seconds": false,
		"jobsd_doorbells_total":       false,
		"jobsd_leases_expired_total":  false,
		"jobsd_mirror_errors_total":   false,
	}
	for _, f := range families {
		if _, ok := want[f.GetName()]; ok {
			want[f.GetName()] = true
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("metric %s not registered", name)
		}
	}
	// A second registry gets the same names without a duplicate error.
	other := prometheus.NewRegistry()
	newMetrics(other)
}
