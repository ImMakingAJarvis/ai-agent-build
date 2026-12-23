package main

// The swap journal (incident 2026-12-14 16:44): a resourced restart kills
// its jarvis-swap child mid-way. `out --voice` had stopped the brain and
// armed a 90 min watchdog maintain, then died before the call engine
// came up — the box had no brain until a hand release.
//
// Two defenses live here:
//
//   - journaledSwap records the jarvis-swap operation in flight, in memory
//     (GET /state "swap": {busy, op, since} — jarvis-deploy-apply waits
//     for busy=false before it restarts resourced) and on disk (the
//     journal file, written before jarvis-swap starts and removed when it
//     returns, success or failure).
//   - recoverInterruptedSwap runs once at startup, before the first tick:
//     a journal file left behind means the previous process died with a
//     swap running, so it runs the idempotent `jarvis-swap in` (brain
//     back, call engine and photo services stopped, maintain off, window
//     marker cleared). Whatever wanted the window asks again: the voice
//     call already got its error, the game keepalive re-opens its window,
//     the tick re-opens a capability window.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// swapStatus is the "swap" field of GET /state.
type swapStatus struct {
	Busy  bool      `json:"busy"`            // a jarvis-swap runs, or a swap section holds swapMu
	Op    string    `json:"op,omitempty"`    // the jarvis-swap operation running
	Since time.Time `json:"since,omitempty"` // when it started
}

// swapJournalEntry is the on-disk journal record.
type swapJournalEntry struct {
	Op        string    `json:"op"`
	Reason    string    `json:"reason,omitempty"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// journaledSwap wraps a SwapRunner and records the operation in flight.
// path "" keeps the in-memory record only (tests).
type journaledSwap struct {
	inner SwapRunner
	path  string
	now   func() time.Time
	log   *slog.Logger

	mu    sync.Mutex
	op    string
	since time.Time
}

func newJournaledSwap(inner SwapRunner, path string, log *slog.Logger) *journaledSwap {
	return &journaledSwap{inner: inner, path: path, now: time.Now, log: log}
}

// defaultSwapJournalPath: SWAP_JOURNAL_FILE, else next to the window marker.
func defaultSwapJournalPath() string {
	if p := os.Getenv("SWAP_JOURNAL_FILE"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "jarvis", "swap-inflight.json")
}

func (j *journaledSwap) begin(op, reason string) {
	now := j.now()
	j.mu.Lock()
	j.op, j.since = op, now
	j.mu.Unlock()
	if j.path == "" {
		return
	}
	b, _ := json.Marshal(swapJournalEntry{Op: op, Reason: reason, PID: os.Getpid(), StartedAt: now.UTC()})
	if err := os.MkdirAll(filepath.Dir(j.path), 0o755); err == nil {
		err = os.WriteFile(j.path, b, 0o644)
		if err != nil && j.log != nil {
			j.log.Warn("swap journal: write failed — an interrupted swap would not be recovered", "path", j.path, "err", err)
		}
	}
}

// errSwapKilled marks a jarvis-swap that died by a signal (shellSwapRunner).
var errSwapKilled = errors.New("jarvis-swap killed by a signal")

// interruptedBy reports that a returned swap did not finish on its own:
// its child was killed by a signal, or its context was cancelled (the
// process is shutting down, or the caller hung up mid-swap). Either way
// the box may be half-swapped, so the journal stays for recovery.
func interruptedBy(ctx context.Context, err error) bool {
	return err != nil && (errors.Is(err, errSwapKilled) || ctx.Err() != nil)
}

// end clears the in-memory record. The journal file goes too unless the
// swap was interrupted (then the next start recovers it).
func (j *journaledSwap) end(ctx context.Context, err error) {
	j.mu.Lock()
	j.op, j.since = "", time.Time{}
	j.mu.Unlock()
	if interruptedBy(ctx, err) {
		if j.log != nil {
			j.log.Warn("swap journal: jarvis-swap was interrupted — kept for recovery at the next start", "path", j.path, "err", err)
		}
		return
	}
	if j.path != "" {
		if err := os.Remove(j.path); err != nil && !errors.Is(err, fs.ErrNotExist) && j.log != nil {
			j.log.Warn("swap journal: remove failed", "path", j.path, "err", err)
		}
	}
}

// InFlight reports the jarvis-swap operation running, if any.
func (j *journaledSwap) InFlight() (op string, since time.Time, ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.op, j.since, j.op != ""
}

func (j *journaledSwap) Open(ctx context.Context, forCaps []string, reason string) error {
	j.begin("out --for", reason)
	err := j.inner.Open(ctx, forCaps, reason)
	j.end(ctx, err)
	return err
}

func (j *journaledSwap) OpenGame(ctx context.Context, reason string) error {
	j.begin("out --game", reason)
	err := j.inner.OpenGame(ctx, reason)
	j.end(ctx, err)
	return err
}

func (j *journaledSwap) OpenVoice(ctx context.Context, reason, engine string, maintain time.Duration) error {
	j.begin("out --voice", reason)
	err := j.inner.OpenVoice(ctx, reason, engine, maintain)
	j.end(ctx, err)
	return err
}

func (j *journaledSwap) OpenPlanning(ctx context.Context, reason string, maintain time.Duration) error {
	j.begin("out --planning", reason)
	err := j.inner.OpenPlanning(ctx, reason, maintain)
	j.end(ctx, err)
	return err
}

func (j *journaledSwap) Close(ctx context.Context, reason string) error {
	j.begin("in", reason)
	err := j.inner.Close(ctx, reason)
	j.end(ctx, err)
	return err
}

func (j *journaledSwap) State() (bool, []string, time.Time, error) { return j.inner.State() }

// interrupted reads a journal entry left by an earlier process: nil when
// there is none. An unreadable entry still counts (op "unknown").
func (j *journaledSwap) interrupted() *swapJournalEntry {
	if j.path == "" {
		return nil
	}
	b, err := os.ReadFile(j.path)
	if err != nil {
		return nil
	}
	var e swapJournalEntry
	if json.Unmarshal(b, &e) != nil || e.Op == "" {
		e.Op = "unknown"
	}
	return &e
}

// recoverInterruptedSwap runs at startup, before the first tick, under
// swapMu (so a voice/game request that arrives meanwhile waits). It is a
// no-op unless the swap journal names an operation the previous process
// never finished; then it brings the brain back with `jarvis-swap in`.
// It returns whether a recovery ran.
func (wc *windowController) recoverInterruptedSwap(ctx context.Context) (bool, error) {
	j, ok := wc.swap.(*journaledSwap)
	if !ok {
		return false, nil
	}
	unlock := wc.lockSwap()
	defer unlock()
	e := j.interrupted()
	if e == nil {
		return false, nil
	}
	wc.log.Warn("swap journal: the previous resourced died mid-swap — bringing the brain back",
		"op", e.Op, "reason", e.Reason, "pid", e.PID, "started_at", e.StartedAt)
	reason := fmt.Sprintf("recover: resourced restarted during jarvis-swap %s", e.Op)
	err := j.Close(ctx, reason) // Close rewrites then removes the journal
	wc.mu.Lock()
	wc.voiceSince, wc.voiceUntil = time.Time{}, time.Time{}
	if err == nil {
		wc.last.Open, wc.last.For, wc.last.Owner, wc.last.VoiceUntil = false, nil, "", time.Time{}
		wc.brainBackAt = wc.now()
	}
	wc.mu.Unlock()
	if wc.clearVoiceLease != nil {
		wc.clearVoiceLease()
	}
	if err != nil {
		wc.log.Error("swap journal: recovery `jarvis-swap in` failed — the watchdog maintain window is the failsafe", "err", err)
		return true, err
	}
	wc.closesTotal.WithLabelValues("recovered").Inc()
	wc.publish(ctx, queue.WindowEvent("closed", map[string]any{"reason": reason, "recovered": e.Op}))
	return true, nil
}

// lockSwap takes swapMu and marks the controller busy until the returned
// func runs. Every swap section uses it so GET /state can report busy.
func (wc *windowController) lockSwap() func() {
	wc.swapMu.Lock()
	wc.swapHeld.Store(true)
	return func() {
		wc.swapHeld.Store(false)
		wc.swapMu.Unlock()
	}
}

// SwapStatus is GET /state's "swap" field: busy while a swap section
// holds swapMu or a jarvis-swap runs.
func (wc *windowController) SwapStatus() swapStatus {
	st := swapStatus{Busy: wc.swapHeld.Load()}
	if j, ok := wc.swap.(*journaledSwap); ok {
		if op, since, running := j.InFlight(); running {
			st.Busy, st.Op, st.Since = true, op, since
		}
	}
	return st
}
