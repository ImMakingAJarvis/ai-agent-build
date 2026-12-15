// The local-workers auto guard (card lw-5). resourced already owns the
// machine-wide state (the swap window, the GPU leases), so it is the one
// service that can watch how the local lane is doing and put the worker
// count back to 1 when a second round stops paying for itself.
//
// Nathan, 2026-12-12: "I'd rather do one thing fast than two things slow."
// The guard only ever lowers the count — raising it is the owner's call, on
// the queue page's Local workers switch or with `jarvis-jobs workers N`.
//
// The decision itself is throughput.Decide (a pure function of fixed
// samples, tested in internal/throughput); this file is the plumbing:
// read the settings, collect the rounds, act on the decision, tell Nathan.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/throughput"
)

// settingLocalWorkersGuard is the on/off switch for the guard (default on:
// the owner asked for the check, not for an opt-in).
const settingLocalWorkersGuard = "local_workers_guard"

// workersGuard is one guard tick's dependencies. Every field is a function
// or a logger so the tests can drive a tick against a fixed store without a
// brain, a Discord bot or a clock.
type workersGuard struct {
	// store opens the agent job store for this tick.
	store func() (*agentjob.Store, error)
	// maxSlots reports how many build slots exist (0 when the pool is not
	// answering; the setting then clamps to agentjob.LocalWorkersHardMax).
	maxSlots func(ctx context.Context) int
	// notify sends the Discord message (defaults to jarvis-discord notify).
	notify func(msg string) error
	log    *slog.Logger
}

// guardEnabled reads the local_workers_guard setting. Missing or unreadable
// means on — the card says "default on".
func guardEnabled(st *agentjob.Store) bool {
	v, err := st.GetSetting(settingLocalWorkersGuard)
	if err != nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "true", "1", "on", "yes":
		return true
	case "false", "0", "off", "no":
		return false
	default:
		// Anything else is a typo, not an instruction: keep the guard on
		// rather than silently disabling a brake.
		return true
	}
}

// tick is one guard pass: it returns the decision it made (or skipped) so
// the caller and the tests can see it without parsing a log line.
func (g *workersGuard) tick(ctx context.Context) (throughput.GuardDecision, error) {
	out := throughput.GuardDecision{}
	st, err := g.store()
	if err != nil {
		return out, err
	}
	now := time.Now().UTC()
	enabled := guardEnabled(st)
	// The baseline reaches back a week, so this pass reads a week of rounds
	// (Collect is a cheap scan of finished jobs) rather than the panel's 24 h.
	rounds, err := throughput.Collect(st, now.Add(-throughput.BaselineWindow))
	if err != nil {
		return out, err
	}
	eng := &throughput.Engine{}
	w, err := eng.Window(ctx)
	if err != nil {
		g.log.Warn("local workers guard: engine metrics unavailable, deciding without tokens", "err", err)
	}
	rounds = throughput.Attach(rounds, w)
	throughput.AssignConcurrency(rounds)

	workers, err := st.LocalWorkers(g.maxSlots(ctx))
	if err != nil {
		return out, err
	}
	out = throughput.Decide(throughput.GuardConfig{
		Enabled: enabled,
		Workers: workers,
		Now:     now,
	}, rounds)
	if out.Skipped != "" {
		g.log.Debug("local workers guard: no change", "skipped", out.Skipped)
		return out, nil
	}
	if !out.Act {
		return out, nil
	}
	// Drop to 1. A running round keeps its slot: the setting only stops new
	// rounds from starting (card lw-4).
	if err := st.SetLocalWorkers(agentjob.DefaultLocalWorkers, g.maxSlots(ctx)); err != nil {
		return out, fmt.Errorf("local workers guard: set local_workers=1: %w", err)
	}
	msg := fmt.Sprintf("dropped to 1 local worker: %s", out.Reason)
	g.log.Info("local workers guard dropped the local worker count",
		"reason", out.Reason, "combined_tok_s", out.Combined,
		"worst_tok_s", out.Worst, "baseline_tok_s", out.Baseline.MedianTokS,
		"baseline_samples", out.Baseline.Samples)
	if err := g.notify(msg); err != nil {
		// The setting is already down; a lost Discord message must not
		// make the guard raise the count back (it never does) or loop.
		g.log.Error("local workers guard: notify failed", "err", err)
	}
	return out, nil
}

// guardTickLoop runs the guard every interval until ctx is done. A tick
// that errors is logged and waited out — the guard is a brake, not a
// dependency of anything else in the service.
func guardTickLoop(ctx context.Context, g *workersGuard, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := g.tick(context.Background()); err != nil && !errors.Is(err, context.Canceled) {
				g.log.Warn("local workers guard tick failed", "err", err)
			}
		}
	}
}

// shellNotify runs jarvis-discord notify, the same path the swap window
// uses (stream.go).
func shellNotify(msg string) error {
	out, err := exec.Command("jarvis-discord", "notify", msg).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// poolTotalSlots is the maxSlots func for production: the brain slot pool's
// size, or 0 when resourced's own ledger cannot answer (the setting then
// clamps to the hard max).
func poolTotalSlots(ctx context.Context) int {
	c := &brainlease.Client{}
	pool := c.Pool(ctx)
	if !pool.OK {
		return 0
	}
	return pool.Total
}
