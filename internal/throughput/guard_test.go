package throughput

import (
	"testing"
	"time"
)

// fixedNow is the clock every guard test runs on: the samples are fixed
// times relative to it, so the decision is reproducible.
var fixedNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// soloRound is one measured 1-worker round that finished `ago` before
// fixedNow, decoding at tokS.
func soloRound(id string, ago time.Duration, tokS float64) Round {
	end := fixedNow.Add(-ago)
	start := end.Add(-10 * time.Minute)
	return Round{
		ID: id, Status: "done", StartedAt: start, FinishedAt: end,
		Wall: 10 * time.Minute, PromptTokens: 1000, OutputTokens: int(tokS * 600),
		DecodeSec: 600, TokS: tokS, EngineOK: true, Concurrency: 1,
	}
}

// pair is two rounds that overlapped (started 5 min apart, ran 20 min each),
// so both count as parallel; each decodes at its own tokS.
func pair(t *testing.T, ago time.Duration, tokA, tokB float64) []Round {
	t.Helper()
	endA := fixedNow.Add(-ago)
	startA := endA.Add(-20 * time.Minute)
	endB := startA.Add(5 * time.Minute)
	startB := startA.Add(-5 * time.Minute)
	a := Round{
		ID: "a", Status: "done", StartedAt: startA, FinishedAt: endA,
		Wall: 20 * time.Minute, OutputTokens: int(tokA * 1200),
		DecodeSec: 1200, TokS: tokA, EngineOK: true,
	}
	b := Round{
		ID: "b", Status: "done", StartedAt: startB, FinishedAt: endB,
		Wall: 20 * time.Minute, OutputTokens: int(tokB * 1200),
		DecodeSec: 1200, TokS: tokB, EngineOK: true,
	}
	rounds := []Round{a, b}
	AssignConcurrency(rounds)
	for i := range rounds {
		if rounds[i].Concurrency != 2 {
			t.Fatalf("round %s: concurrency = %d, want 2", rounds[i].ID, rounds[i].Concurrency)
		}
	}
	return rounds
}

// baselineRounds is 6 solo rounds at 200 tok/s — enough samples for a
// baseline (the guard needs 5).
func baselineRounds() []Round {
	out := make([]Round, 0, 6)
	for i := 0; i < 6; i++ {
		out = append(out, soloRound(string(rune('a'+i)), time.Duration(2+i)*time.Hour, 200))
	}
	return out
}

func TestDecideOff(t *testing.T) {
	rounds := append(baselineRounds(), pair(t, 10*time.Minute, 150, 150)...)
	d := Decide(GuardConfig{Enabled: false, Workers: 2, Now: fixedNow}, rounds)
	if d.Act {
		t.Fatalf("guard acted while off: %s", d.Reason)
	}
	if d.Skipped != "guard off" {
		t.Fatalf("skipped = %q", d.Skipped)
	}
}

func TestDecideAlreadyOne(t *testing.T) {
	rounds := append(baselineRounds(), pair(t, 10*time.Minute, 150, 150)...)
	d := Decide(GuardConfig{Enabled: true, Workers: 1, Now: fixedNow}, rounds)
	if d.Act || d.Skipped != "already 1 worker" {
		t.Fatalf("act=%v skipped=%q; the guard never acts at 1 worker", d.Act, d.Skipped)
	}
}

func TestDecideTooFewParallelRounds(t *testing.T) {
	// One solo round in the window: nothing parallel to judge.
	rounds := append(baselineRounds(), soloRound("solo", 10*time.Minute, 210))
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if d.Act {
		t.Fatalf("act=%v reason=%q", d.Act, d.Reason)
	}
	if d.Skipped == "" {
		t.Fatal("want a skip reason")
	}
}

func TestDecideNoBaseline(t *testing.T) {
	// Only 3 measured solo rounds: below MinBaselineSamples.
	rounds := append([]Round{
		soloRound("a", 2*time.Hour, 200),
		soloRound("b", 4*time.Hour, 200),
		soloRound("c", 6*time.Hour, 200),
	}, pair(t, 10*time.Minute, 150, 150)...)
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if d.Act {
		t.Fatalf("acted with no baseline: %s", d.Reason)
	}
	if d.Baseline.Samples != 3 {
		t.Fatalf("samples = %d, want 3", d.Baseline.Samples)
	}
}

func TestDecideCombinedTooLow(t *testing.T) {
	// Baseline 200 tok/s; two parallel rounds at 150 each: combined is the
	// tokens over the span they covered. Span = 25 min for 2 × 20 min rounds
	// at 150 tok/s → 150*1200*2 / 1500 s = 240 tok/s ... which is above
	// 230 (115% of 200), so this pair passes. The failing case is the pair
	// below, where each round decodes at 100.
	rounds := append(baselineRounds(), pair(t, 10*time.Minute, 100, 100)...)
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if !d.Act {
		t.Fatalf("want a drop; skipped=%q combined=%.0f", d.Skipped, d.Combined)
	}
	if d.Combined >= 230 {
		t.Fatalf("combined = %.0f, want under 230", d.Combined)
	}
}

func TestDecideCombinedGoodEnough(t *testing.T) {
	// Two parallel rounds at 150 each combine to more than 115% of the
	// 200 tok/s baseline (the engine still produces more per second
	// together than apart) and neither round is under the 50% floor.
	rounds := append(baselineRounds(), pair(t, 10*time.Minute, 150, 150)...)
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if d.Act {
		t.Fatalf("dropped although the numbers are fine: %s (combined %.0f)", d.Reason, d.Combined)
	}
	if d.Combined < 230 {
		t.Fatalf("combined = %.0f, want >= 230", d.Combined)
	}
}

func TestDecideOneRoundBelowFloor(t *testing.T) {
	// One round tanks (60 tok/s, under half of 200) while the other is
	// fast enough that the combined figure still clears the gain: the floor
	// is what catches it.
	rounds := append(baselineRounds(), pair(t, 10*time.Minute, 400, 60)...)
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if !d.Act {
		t.Fatalf("want a drop on the floor; skipped=%q combined=%.0f worst=%.0f",
			d.Skipped, d.Combined, d.Worst)
	}
	if d.Worst > 100 {
		t.Fatalf("worst = %.0f, want the 60 tok/s round", d.Worst)
	}
}

func TestDecideStaleParallelRoundsIgnored(t *testing.T) {
	// The parallel rounds finished 40 min ago — outside the 30 min window.
	rounds := append(baselineRounds(), pair(t, 40*time.Minute, 100, 100)...)
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if d.Act {
		t.Fatalf("acted on stale rounds: %s", d.Reason)
	}
}

func TestDecideUnmeasuredRoundsDoNotDriveIt(t *testing.T) {
	// Parallel rounds with no engine numbers: no combined figure, no floor
	// breach — the guard waits for real measurements instead of dropping on
	// a dead engine.
	a := soloRound("a", 30*time.Minute, 0)
	a.EngineOK = false
	a.TokS = 0
	b := soloRound("b", 25*time.Minute, 0)
	b.EngineOK = false
	b.TokS = 0
	rounds := append(baselineRounds(), a, b)
	AssignConcurrency(rounds)
	d := Decide(GuardConfig{Enabled: true, Workers: 2, Now: fixedNow}, rounds)
	if d.Act {
		t.Fatalf("dropped with no measurements: %s", d.Reason)
	}
}
