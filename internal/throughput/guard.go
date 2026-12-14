// The auto guard (card lw-5): while more than one local round runs, check
// that the second round is actually buying throughput, and put the worker
// count back to 1 when it is not.
//
// Nathan, 2026-12-12: "I'd rather do one thing fast than two things slow."
// The guard only ever lowers the count — raising it is the owner's call
// (the switch on the queue page, or `jarvis-jobs workers N`).
//
// The decision is a pure function of fixed samples (Decide), so the tests
// pin the arithmetic rather than a clock; cmd/resourced runs it on a 5
// minute tick against the live store.
package throughput

import (
	"fmt"
	"time"
)

// Guard thresholds (card lw-5). They are constants, not tunables: the
// numbers Nathan set, and a guard whose thresholds could be tuned from a
// file is a guard nobody can reason about.
const (
	// GuardWindow is how far back the guard looks for parallel rounds.
	GuardWindow = 30 * time.Minute
	// BaselineWindow is how far back the 1-worker baseline reaches.
	BaselineWindow = 7 * 24 * time.Hour
	// CombinedGain is the ratio the combined tok/s of the parallel rounds
	// must reach to be worth the second worker (115% of the baseline).
	CombinedGain = 1.15
	// RoundFloor is the per-round floor: any single round below 50% of
	// the baseline means the engine is thrashing.
	RoundFloor = 0.50
	// MinParallelRounds is how many parallel rounds a decision needs
	// before it acts on them.
	MinParallelRounds = 2
)

// GuardConfig is everything Decide needs from the live system.
type GuardConfig struct {
	// Enabled is the local_workers_guard setting (default on).
	Enabled bool
	// Workers is the current local_workers setting. Below 2 there is
	// nothing to guard: the guard never raises the count.
	Workers int
	// Now is the tick's timestamp.
	Now time.Time
}

// GuardDecision is what the guard concluded on one tick.
type GuardDecision struct {
	// Act is true when the worker count must go to 1.
	Act bool `json:"act"`
	// Reason is the one-line human summary (it goes to Discord verbatim
	// after "dropped to 1 local worker: ").
	Reason string `json:"reason,omitempty"`
	// Skipped says why nothing was decided — off, already at 1, too few
	// parallel rounds, or no baseline. Empty when the guard ran.
	Skipped string `json:"skipped,omitempty"`
	// Baseline is the 1-worker reference and how many samples it has.
	Baseline Baseline `json:"baseline"`
	// Combined is the parallel rounds' combined tok/s.
	Combined float64 `json:"combined_tok_s"`
	// Worst is the lowest per-round tok/s among the parallel rounds.
	Worst float64 `json:"worst_tok_s"`
	// Rounds are the parallel rounds the decision was made on.
	Rounds []Round `json:"rounds,omitempty"`
}

// Decide is the guard's whole brain. It never raises the worker count.
//
// Rules, in order:
//
//  1. Off, or already at 1 worker → skip (the guard is a brake, not a
//     throttle-up).
//  2. Fewer than MinParallelRounds local rounds finished in the last
//     GuardWindow that ran alongside another round → skip: nothing measured.
//  3. Fewer than MinBaselineSamples measured 1-worker rounds in the last
//     BaselineWindow → skip: no baseline to compare with.
//  4. Combined tok/s of the parallel rounds < CombinedGain × baseline, or
//     any single round < RoundFloor × baseline → drop to 1.
//
// "Combined tok/s" is the parallel rounds' output tokens over the wall time
// they spanned: what the engine produced per second while N rounds shared
// it. The baseline is one round's own tok/s, so a second worker has to more
// than pay for the slowdown it causes to the first.
func Decide(cfg GuardConfig, rounds []Round) GuardDecision {
	d := GuardDecision{}
	if !cfg.Enabled {
		d.Skipped = "guard off"
		return d
	}
	if cfg.Workers < 2 {
		d.Skipped = "already 1 worker"
		return d
	}
	recent := RecentParallel(rounds, cfg.Now, GuardWindow)
	if len(recent) < MinParallelRounds {
		d.Skipped = fmt.Sprintf("only %d parallel round(s) in the last %s", len(recent), GuardWindow)
		return d
	}
	d.Rounds = recent
	base := BaselineOf(rounds, cfg.Now, BaselineWindow, MinBaselineSamples)
	d.Baseline = base
	if base.Samples < MinBaselineSamples || base.MedianTokS <= 0 {
		d.Skipped = fmt.Sprintf("no baseline: %d of %d 1-worker samples", base.Samples, MinBaselineSamples)
		return d
	}
	// Combined: the tokens the parallel rounds produced over the wall time
	// they spanned (they overlapped by construction — that is how they got
	// counted as parallel).
	var first, last time.Time
	var output int
	worst := -1.0
	for i, r := range recent {
		if i == 0 {
			first, last = r.StartedAt, r.FinishedAt
		}
		if r.StartedAt.Before(first) {
			first = r.StartedAt
		}
		if r.FinishedAt.After(last) {
			last = r.FinishedAt
		}
		output += r.OutputTokens
		if r.EngineOK {
			if worst < 0 || r.TokS < worst {
				worst = r.TokS
			}
		}
	}
	d.Worst = worst
	span := last.Sub(first).Seconds()
	if span > 0 && output > 0 {
		d.Combined = float64(output) / span
	}
	gain := CombinedGain * base.MedianTokS
	floor := RoundFloor * base.MedianTokS
	switch {
	case d.Combined > 0 && d.Combined < gain:
		d.Act = true
		d.Reason = fmt.Sprintf("combined %.0f tok/s over %d parallel rounds is under the 1-worker baseline %.0f tok/s (needs %.0f)",
			d.Combined, len(recent), base.MedianTokS, gain)
	case worst >= 0 && worst < floor:
		d.Act = true
		d.Reason = fmt.Sprintf("a parallel round ran at %.0f tok/s, under half the 1-worker baseline %.0f tok/s (combined %.0f tok/s)",
			worst, base.MedianTokS, d.Combined)
	default:
		d.Skipped = fmt.Sprintf("fine: combined %.0f tok/s vs baseline %.0f tok/s (needs %.0f), worst round %.0f tok/s (floor %.0f)",
			d.Combined, base.MedianTokS, gain, worst, floor)
	}
	return d
}
