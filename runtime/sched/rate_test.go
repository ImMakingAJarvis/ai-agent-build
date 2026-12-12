package sched

import (
	"sync"
	"testing"
	"time"
)

func TestNoteFirstSample(t *testing.T) {
	r := NewRates(0.3)
	r.Note("m1", 50, 10*time.Second)
	tps, ok := r.Get("m1")
	if !ok {
		t.Fatal("Get: model has a sample")
	}
	if tps != 5 {
		t.Errorf("first sample: tps = %v, want 5", tps)
	}
	if rate := r.table["m1"]; rate.Samples != 1 {
		t.Errorf("first sample: Samples = %d, want 1", rate.Samples)
	}
}

func TestNoteEMA(t *testing.T) {
	r := NewRates(0.5)
	r.Note("m1", 50, 10*time.Second) // 5 tps
	r.Note("m1", 100, 10*time.Second) // 10 tps
	tps, _ := r.Get("m1")
	if tps != 7.5 {
		t.Errorf("EMA: tps = %v, want 7.5", tps)
	}
	if rate := r.table["m1"]; rate.Samples != 2 {
		t.Errorf("EMA: Samples = %d, want 2", rate.Samples)
	}
}

func TestNoteIgnored(t *testing.T) {
	r := NewRates(0.3)
	r.Note("", 50, time.Second)
	r.Note("m1", 0, time.Second)
	r.Note("m1", 50, 0)
	r.Note("m1", 50, -time.Second)
	if _, ok := r.Get(""); ok {
		t.Error("empty model was recorded")
	}
	if _, ok := r.Get("m1"); ok {
		t.Error("invalid sample was recorded")
	}
	r.mu.Lock()
	n := len(r.table)
	r.mu.Unlock()
	if n != 0 {
		t.Errorf("table holds %d entries, want 0", n)
	}
}

func TestEstimateMeasured(t *testing.T) {
	r := NewRates(0.3)
	r.Note("m1", 50, 10*time.Second) // 5 tps
	if got := r.Estimate("m1", 100, 2); got != 20*time.Second {
		t.Errorf("Estimate measured: %v, want 20s", got)
	}
}

func TestEstimateFallback(t *testing.T) {
	r := NewRates(0.3)
	if got := r.Estimate("unknown", 100, 2); got != 50*time.Second {
		t.Errorf("Estimate fallback: %v, want 50s", got)
	}
	if got := r.Estimate("unknown", 100, 0); got != 0 {
		t.Errorf("Estimate no fallback: %v, want 0", got)
	}
}

func TestEstimateZeroTokens(t *testing.T) {
	r := NewRates(0.3)
	r.Note("m1", 50, 10*time.Second)
	if got := r.Estimate("m1", 0, 2); got != 0 {
		t.Errorf("Estimate zero tokens: %v, want 0", got)
	}
	if got := r.Estimate("m1", -5, 2); got != 0 {
		t.Errorf("Estimate negative tokens: %v, want 0", got)
	}
}

func TestNewRatesDefaultAlpha(t *testing.T) {
	r := NewRates(0)
	r.Note("m1", 10, time.Second) // 10 tps
	r.Note("m1", 20, time.Second) // 20 tps
	tps, _ := r.Get("m1")
	if tps != 0.3*20+0.7*10 {
		t.Errorf("default alpha: tps = %v, want 13", tps)
	}
}

func TestConcurrent(t *testing.T) {
	r := NewRates(0.5)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			r.Note("m1", 10, time.Second)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			r.Get("m1") // may precede the first Note; the race detector is the point
		}
	}()
	wg.Wait()
	r.mu.Lock()
	samples := r.table["m1"].Samples
	r.mu.Unlock()
	if samples != 100 {
		t.Errorf("Samples = %d, want 100", samples)
	}
}