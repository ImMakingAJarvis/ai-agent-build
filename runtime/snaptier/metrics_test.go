// Tests for the store's Prometheus series (ELR-1, M7.1h, card
// m7-1h-snaptier-metrics): the ten series exist on a fresh registry and
// follow the store's stats as the write-behind, the tier decisions and
// the RAM budget happen.
package snaptier

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// TestRegisterExposesSeries: Register on a fresh registry exposes the
// ten series, all at 0.
func TestRegisterExposesSeries(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	reg := prometheus.NewRegistry()
	if err := Register(reg, s); err != nil {
		t.Fatalf("Register: %v", err)
	}

	got := gatherSeries(t, reg)
	want := []string{
		"loopd_snapshot_tier_restores_total{tier=ram}",
		"loopd_snapshot_tier_restores_total{tier=disk}",
		"loopd_snapshot_tier_misses_total",
		"loopd_snapshot_writebehind_copied_total",
		"loopd_snapshot_writebehind_errors_total",
		"loopd_snapshot_writebehind_pending",
		"loopd_snapshot_ram_usage_bytes",
		"loopd_snapshot_ram_cap_bytes",
		"loopd_snapshot_ram_evictions_total",
		"loopd_snapshot_ram_evictions_waiting_total",
	}
	for _, name := range want {
		v, ok := got[name]
		if !ok {
			t.Fatalf("series %s missing; got %v", name, got)
		}
		if v != 0 {
			t.Errorf("series %s = %v, want 0", name, v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d series, want %d: %v", len(got), len(want), got)
	}
}

// TestRegisterTracksStats: a Written+Flush and an Ensure from the disk
// tier show up in the series: copied 1, disk restores 1.
func TestRegisterTracksStats(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	reg := prometheus.NewRegistry()
	if err := Register(reg, s); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// The engine writes A in RAM; the write-behind copies it to disk.
	writeTier(t, ram, "A.bin", []byte("hello"))
	s.Written("A.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	// A leaves RAM (a reboot); Ensure brings it back from disk.
	if err := os.Remove(filepath.Join(ram, "A.bin")); err != nil {
		t.Fatalf("remove RAM copy: %v", err)
	}
	if err := s.Ensure("A.bin"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	got := gatherSeries(t, reg)
	if v := got["loopd_snapshot_writebehind_copied_total"]; v != 1 {
		t.Errorf("loopd_snapshot_writebehind_copied_total = %v, want 1", v)
	}
	if v := got["loopd_snapshot_tier_restores_total{tier=disk}"]; v != 1 {
		t.Errorf("loopd_snapshot_tier_restores_total{tier=disk} = %v, want 1", v)
	}
	if v := got["loopd_snapshot_tier_restores_total{tier=ram}"]; v != 0 {
		t.Errorf("loopd_snapshot_tier_restores_total{tier=ram} = %v, want 0", v)
	}
}

// TestRegisterTwice: registering the store's series twice on the same
// registry errors, wrapping prometheus.AlreadyRegisteredError.
func TestRegisterTwice(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	reg := prometheus.NewRegistry()
	if err := Register(reg, s); err != nil {
		t.Fatalf("first Register: %v", err)
	}
	err := Register(reg, s)
	if err == nil {
		t.Fatal("second Register: nil error, want AlreadyRegisteredError")
	}
	var are prometheus.AlreadyRegisteredError
	if !errors.As(err, &are) {
		t.Fatalf("second Register = %v, want an error wrapping prometheus.AlreadyRegisteredError", err)
	}
}

// TestRegisterBudgetSeries: the four budget series (card m7-2d) exist
// on a fresh registry, usage and cap at 0.
func TestRegisterBudgetSeries(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	reg := prometheus.NewRegistry()
	if err := Register(reg, s); err != nil {
		t.Fatalf("Register: %v", err)
	}

	got := gatherSeries(t, reg)
	want := []string{
		"loopd_snapshot_ram_usage_bytes",
		"loopd_snapshot_ram_cap_bytes",
		"loopd_snapshot_ram_evictions_total",
		"loopd_snapshot_ram_evictions_waiting_total",
	}
	for _, name := range want {
		if _, ok := got[name]; !ok {
			t.Fatalf("series %s missing; got %v", name, got)
		}
	}
	if v := got["loopd_snapshot_ram_usage_bytes"]; v != 0 {
		t.Errorf("loopd_snapshot_ram_usage_bytes = %v, want 0", v)
	}
	if v := got["loopd_snapshot_ram_cap_bytes"]; v != 0 {
		t.Errorf("loopd_snapshot_ram_cap_bytes = %v, want 0", v)
	}
}

// TestRegisterTracksBudget: with a 1024-byte cap, the second 600-byte
// snapshot pushes the tier over the cap and evicts the first (already
// on disk): usage back to 600, cap 1024, evictions 1 (card m7-2d).
func TestRegisterTracksBudget(t *testing.T) {
	ram, disk := t.TempDir(), t.TempDir()
	s := newStore(t, ram, disk, 4)
	defer s.Close()

	reg := prometheus.NewRegistry()
	if err := Register(reg, s); err != nil {
		t.Fatalf("Register: %v", err)
	}

	s.SetCap(1024)
	// A lands in RAM and is copied to disk, so it is evictable.
	writeTier(t, ram, "A.bin", bytes.Repeat([]byte("a"), 600))
	s.Written("A.bin")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	// B grows the tier to 1200 > 1024; the coldest name with a disk
	// copy and no copy in flight is A, so it is evicted.
	writeTier(t, ram, "B.bin", bytes.Repeat([]byte("b"), 600))
	s.Written("B.bin")

	got := gatherSeries(t, reg)
	if v := got["loopd_snapshot_ram_usage_bytes"]; v != 600 {
		t.Errorf("loopd_snapshot_ram_usage_bytes = %v, want 600", v)
	}
	if v := got["loopd_snapshot_ram_cap_bytes"]; v != 1024 {
		t.Errorf("loopd_snapshot_ram_cap_bytes = %v, want 1024", v)
	}
	if v := got["loopd_snapshot_ram_evictions_total"]; v != 1 {
		t.Errorf("loopd_snapshot_ram_evictions_total = %v, want 1", v)
	}
}
