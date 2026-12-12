// Measured rate table (card L3.4): the per-model tokens-per-second the
// scheduler estimates cost from. The loop feeds every chat stream it runs
// (output tokens over stream duration) into Note; estimates fall back to
// a configured default rate until a model has been measured. As the rest
// of the package it is pure: no I/O and no clock reads — the measured
// duration always arrives as a value. The mutex guards the table because
// the loop may record streams from more than one goroutine.
package sched

import (
	"sync"
	"time"
)

// Rate is one model's measured throughput: TokensPerSecond is the current
// estimate (EMA over the model's samples), Samples how many observations
// fed it.
type Rate struct {
	TokensPerSecond float64
	Samples         int
}

// Rates is the per-model table, keyed by model ID. alpha is the EMA
// weight of a new sample; NewRates normalizes it into (0,1].
type Rates struct {
	mu    sync.Mutex
	alpha float64
	table map[string]Rate
}

// NewRates builds a table. alpha outside (0,1] is treated as 0.3.
func NewRates(alpha float64) *Rates {
	if alpha <= 0 || alpha > 1 {
		alpha = 0.3
	}
	return &Rates{alpha: alpha, table: map[string]Rate{}}
}

// Note records one measured stream: tokens output tokens in d. Empty
// model, tokens <= 0 or d <= 0 are ignored. The first sample for a model
// becomes its rate; later samples fold in as an EMA.
func (r *Rates) Note(model string, tokens int, d time.Duration) {
	if model == "" || tokens <= 0 || d <= 0 {
		return
	}
	rate := float64(tokens) / d.Seconds()
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, ok := r.table[model]
	if !ok {
		r.table[model] = Rate{TokensPerSecond: rate, Samples: 1}
		return
	}
	prev.TokensPerSecond = r.alpha*rate + (1-r.alpha)*prev.TokensPerSecond
	prev.Samples++
	r.table[model] = prev
}

// Get returns the measured tokens per second for model; false when the
// model has no samples.
func (r *Rates) Get(model string) (float64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rate, ok := r.table[model]
	if !ok {
		return 0, false
	}
	return rate.TokensPerSecond, true
}

// Estimate is how long tokens should take on model: the measured rate
// when there is one, else fallbackTPS, else 0 (unknown — the caller
// decides what an unknown estimate means). tokens <= 0 is 0.
func (r *Rates) Estimate(model string, tokens int, fallbackTPS float64) time.Duration {
	if tokens <= 0 {
		return 0
	}
	if rate, ok := r.Get(model); ok && rate > 0 {
		return time.Duration(float64(tokens)/rate) * time.Second
	}
	if fallbackTPS > 0 {
		return time.Duration(float64(tokens)/fallbackTPS) * time.Second
	}
	return 0
}