// Tests for the ledger's Prometheus series (ELR-1, M7.3g, card
// m7-3g-ledger-metrics): the six series exist on a fresh registry and
// read the ledger's budget and eviction counters at scrape time.
package ledger

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// gatherSeries collects reg into a map keyed "name{k=v,...}" -> value,
// taking the counter or gauge value of each metric.
func gatherSeries(t *testing.T, reg *prometheus.Registry) map[string]float64 {
	t.Helper()
	fams, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	out := map[string]float64{}
	for _, fam := range fams {
		for _, m := range fam.GetMetric() {
			key := fam.GetName()
			if ls := m.GetLabel(); len(ls) > 0 {
				parts := make([]string, len(ls))
				for i, l := range ls {
					parts[i] = l.GetName() + "=" + l.GetValue()
				}
				key += "{" + strings.Join(parts, ",") + "}"
			}
			if c := m.GetCounter(); c != nil {
				out[key] = c.GetValue()
			} else {
				out[key] = m.GetGauge().GetValue()
			}
		}
	}
	return out
}

// TestRegisterLedgerSeries: Register on a fresh registry exposes the
// six series, all reading 0 for an empty ledger.
func TestRegisterLedgerSeries(t *testing.T) {
	l := New(0, Evictors{})
	reg := prometheus.NewRegistry()
	Register(l, reg)

	got := gatherSeries(t, reg)
	want := []string{
		"loopd_memory_usage_bytes",
		"loopd_memory_cap_bytes",
		"loopd_memory_evicted_snapshots_total",
		"loopd_memory_evicted_weights_total",
		"loopd_memory_evict_errors_total",
		"loopd_memory_freed_bytes_total",
	}
	for _, name := range want {
		v, ok := got[name]
		if !ok {
			t.Fatalf("series %s missing; got %v", name, got)
		}
		if v != 0 {
			t.Errorf("series %s = %v, want 0 (empty ledger)", name, v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d series, want %d: %v", len(got), len(want), got)
	}
}

// TestRegisterLedgerCounts: a ledger with three holders over the cap
// evicts two (the snapshot first, then the least recently touched
// weight); at scrape time the evicted counters and the freed-bytes
// counter read the pass's results.
func TestRegisterLedgerCounts(t *testing.T) {
	t0 := time.Now()
	l := New(100, Evictors{
		Snapshot: func(name string) (int64, error) { return 80, nil },
		Weight:   func(path string) (int64, error) { return 80, nil },
	})
	// Three holders, 240 bytes against a 100 cap: each Put runs the
	// pass, so the snapshot goes first and then the oldest weight,
	// leaving one 80-byte weight held.
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 80, Touch: t0, Fallback: true})
	l.Put(Holder{Name: "/w/a.gguf", Kind: KindWeight, Bytes: 80, Touch: t0.Add(time.Hour), Fallback: true})
	l.Put(Holder{Name: "/w/b.gguf", Kind: KindWeight, Bytes: 80, Touch: t0.Add(2 * time.Hour), Fallback: true})
	if got := l.Usage(); got != 80 {
		t.Fatalf("Usage = %d, want 80 (two evicted of three holders)", got)
	}

	reg := prometheus.NewRegistry()
	Register(l, reg)

	got := gatherSeries(t, reg)
	want := map[string]float64{
		"loopd_memory_usage_bytes":             80,
		"loopd_memory_cap_bytes":               100,
		"loopd_memory_evicted_snapshots_total": 1,
		"loopd_memory_evicted_weights_total":   1,
		"loopd_memory_evict_errors_total":      0,
		"loopd_memory_freed_bytes_total":       160,
	}
	for name, w := range want {
		v, ok := got[name]
		if !ok {
			t.Fatalf("series %s missing; got %v", name, got)
		}
		if v != w {
			t.Errorf("series %s = %v, want %v", name, v, w)
		}
	}
}
