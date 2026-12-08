// metrics.go exposes the store's tiering statistics (Stats) as
// Prometheus series (ELR-1, M7.1h, card m7-1h-snaptier-metrics):
// whether restores come from RAM or from disk, and whether the
// write-behind keeps up. The store is the source of truth; each series
// is a CounterFunc/GaugeFunc that reads s.Stats() at scrape time, so
// the metrics keep no state of their own.
package snaptier

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
)

// Register exposes the store's tiering statistics on reg:
//
//	loopd_snapshot_tier_restores_total{tier="ram"}  Ensure found the name still in RAM
//	loopd_snapshot_tier_restores_total{tier="disk"} Ensure restored it from the disk tier
//	loopd_snapshot_tier_misses_total               Ensure found it in neither tier
//	loopd_snapshot_writebehind_copied_total        write-behind copies that finished
//	loopd_snapshot_writebehind_errors_total        write-behind copies that failed
//	loopd_snapshot_writebehind_pending             copies queued or copying right now
//	loopd_snapshot_ram_usage_bytes                 bytes the RAM tier holds
//	loopd_snapshot_ram_cap_bytes                   the RAM budget cap (0 = none)
//	loopd_snapshot_ram_evictions_total             snapshots evicted from RAM
//	loopd_snapshot_ram_evictions_waiting_total     evictions of waiting snapshots
//
// The two restore series are two CounterFuncs sharing one name, the
// tier as a ConstLabel. Registering these series twice on the same
// registry returns an error wrapping prometheus.AlreadyRegisteredError.
func Register(reg prometheus.Registerer, s *Store) error {
	restoresHelp := "Snapshot restores, by tier: ram = the name was still in RAM, disk = it came back from the disk tier."
	restores := func(tier string, hits func(Stats) int64) prometheus.Collector {
		return prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name:        "loopd_snapshot_tier_restores_total",
			Help:        restoresHelp,
			ConstLabels: prometheus.Labels{"tier": tier},
		}, func() float64 { return float64(hits(s.Stats())) })
	}
	collectors := []struct {
		name    string
		collect prometheus.Collector
	}{
		{"loopd_snapshot_tier_restores_total{tier=\"ram\"}",
			restores("ram", func(st Stats) int64 { return st.RAMHits })},
		{"loopd_snapshot_tier_restores_total{tier=\"disk\"}",
			restores("disk", func(st Stats) int64 { return st.DiskHits })},
		{"loopd_snapshot_tier_misses_total", prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "loopd_snapshot_tier_misses_total",
			Help: "Ensure calls that found the name in neither tier.",
		}, func() float64 { return float64(s.Stats().Misses) })},
		{"loopd_snapshot_writebehind_copied_total", prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "loopd_snapshot_writebehind_copied_total",
			Help: "Write-behind copies from the RAM tier to the disk tier that finished.",
		}, func() float64 { return float64(s.Stats().Copied) })},
		{"loopd_snapshot_writebehind_errors_total", prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "loopd_snapshot_writebehind_errors_total",
			Help: "Write-behind copies from the RAM tier to the disk tier that failed.",
		}, func() float64 { return float64(s.Stats().CopyErrors) })},
		{"loopd_snapshot_writebehind_pending", prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "loopd_snapshot_writebehind_pending",
			Help: "Write-behind copies queued or copying right now.",
		}, func() float64 { return float64(s.Stats().Pending) })},
		{"loopd_snapshot_ram_usage_bytes", prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "loopd_snapshot_ram_usage_bytes",
			Help: "Total size in bytes of the files the RAM tier holds.",
		}, func() float64 { return float64(s.Stats().RAMBytes) })},
		{"loopd_snapshot_ram_cap_bytes", prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "loopd_snapshot_ram_cap_bytes",
			Help: "The RAM budget cap in bytes; 0 = no cap.",
		}, func() float64 { return float64(s.Stats().CapBytes) })},
		{"loopd_snapshot_ram_evictions_total", prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "loopd_snapshot_ram_evictions_total",
			Help: "Snapshots evicted from the RAM tier to keep it under the cap.",
		}, func() float64 { return float64(s.Stats().Evictions) })},
		{"loopd_snapshot_ram_evictions_waiting_total", prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "loopd_snapshot_ram_evictions_waiting_total",
			Help: "Evictions of snapshots that were flagged waiting on the owner's approval.",
		}, func() float64 { return float64(s.Stats().EvictionsWaiting) })},
	}
	for _, c := range collectors {
		if err := reg.Register(c.collect); err != nil {
			return fmt.Errorf("snaptier: register %s: %w", c.name, err)
		}
	}
	return nil
}
