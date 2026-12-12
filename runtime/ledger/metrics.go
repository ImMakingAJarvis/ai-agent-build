// metrics.go exposes the ledger's unified memory budget (Usage and Cap)
// and its eviction counters (Stats) as Prometheus series (ELR-1, M7.3g,
// card m7-3g-ledger-metrics), the way the snaptier store exposes its
// RAM cap (card m7-2d): the ledger is the source of truth and each
// series is a GaugeFunc/CounterFunc that reads l at scrape time, so the
// metrics keep no state of their own.
package ledger

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Register adds the ledger series to reg, reading l at scrape time.
func Register(l *Ledger, reg prometheus.Registerer) {
	reg.Register(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "loopd_memory_usage_bytes",
		Help: "Bytes held by the unified memory budget: RAM snapshots plus page-cached weights.",
	}, func() float64 { return float64(l.Usage()) }))
	reg.Register(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "loopd_memory_cap_bytes",
		Help: "The unified memory budget cap in bytes; 0 = no cap.",
	}, func() float64 { return float64(l.Cap()) }))
	reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "loopd_memory_evicted_snapshots_total",
		Help: "Snapshots evicted from RAM by the ledger's eviction passes.",
	}, func() float64 { return float64(l.Stats().EvictedSnapshots) }))
	reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "loopd_memory_evicted_weights_total",
		Help: "Weights evicted from the page cache by the ledger's eviction passes.",
	}, func() float64 { return float64(l.Stats().EvictedWeights) }))
	reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "loopd_memory_evict_errors_total",
		Help: "Evictor calls that failed in the ledger's eviction passes.",
	}, func() float64 { return float64(l.Stats().EvictErrors) }))
	reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "loopd_memory_freed_bytes_total",
		Help: "Bytes freed by the ledger's eviction passes.",
	}, func() float64 { return float64(l.Stats().FreedBytes) }))
}
