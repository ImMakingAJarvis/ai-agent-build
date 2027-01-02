package main

// The window controller's lifecycle against fakes (task EVB-27,
// acceptance 1): queued GPU work + idle brain → window opens → the
// work drains → the window closes after min_window → and the
// brain-wait / rule-3 / stale / failure paths. No broker, no store on
// disk (except the localJobs test), no jarvis-swap, no 4090.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// fakeSwap records the controller's swap actions and serves a state.
type fakeSwap struct {
	mu                    sync.Mutex
	open                  bool
	forCaps               []string
	openedAt              time.Time
	openCalls             int
	closeCalls            int
	openGameCalls         int
	openVoiceCalls        int
	lastOpen              string // "caps | reason"
	lastClose             string
	lastOpenGame          string
	lastOpenVoice         string
	lastOpenVoiceEngine   string        // --voice-engine the call asked for ("" = default)
	lastOpenVoiceMaintain time.Duration // the maintain window jarvis-swap was asked to arm (vc-3)
	planningMaintain      time.Duration
	failOpen              error
	failClose             error
	failOpenGame          error
	failOpenVoice         error
	// openVoiceGuard models jarvis-swap's round guard: while it reports
	// true, `out --voice` refuses (a driver-local round is in flight).
	openVoiceGuard func() bool
}

func (f *fakeSwap) Open(ctx context.Context, forCaps []string, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls++
	if f.failOpen != nil {
		return f.failOpen
	}
	f.open = true
	f.forCaps = append([]string(nil), forCaps...)
	f.openedAt = time.Now()
	f.lastOpen = strings.Join(forCaps, ",") + " | " + reason
	return nil
}

func (f *fakeSwap) Close(ctx context.Context, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeCalls++
	if f.failClose != nil {
		return f.failClose
	}
	f.open = false
	f.forCaps = nil
	f.openedAt = time.Time{}
	f.lastClose = reason
	return nil
}

func (f *fakeSwap) OpenPlanning(ctx context.Context, reason string, maintain time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOpen != nil {
		return f.failOpen
	}
	f.open, f.forCaps, f.openedAt = true, []string{planningWindowTag}, time.Now()
	f.lastOpen, f.planningMaintain = "planning | "+reason, maintain
	return nil
}

func (f *fakeSwap) OpenGame(ctx context.Context, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openGameCalls++
	if f.failOpenGame != nil {
		return f.failOpenGame
	}
	f.open = true
	f.forCaps = []string{"game"}
	f.openedAt = time.Now()
	f.lastOpenGame = reason
	return nil
}

func (f *fakeSwap) OpenVoice(ctx context.Context, reason, engine string, maintain time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openVoiceCalls++
	f.lastOpenVoiceEngine = engine
	if f.openVoiceGuard != nil && f.openVoiceGuard() {
		return errors.New("a local round is in flight")
	}
	if f.failOpenVoice != nil {
		return f.failOpenVoice
	}
	f.open = true
	f.forCaps = []string{"voice"}
	f.openedAt = time.Now()
	f.lastOpenVoice = reason
	f.lastOpenVoiceMaintain = maintain
	return nil
}

func (f *fakeSwap) State() (bool, []string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open, f.forCaps, f.openedAt, nil
}

// backdate ages the open window by d (the controller uses the wall
// clock; the tests move the window's opened_at instead).
func (f *fakeSwap) backdate(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openedAt = f.openedAt.Add(-d)
}

// openAsGame opens the fake window as if `jarvis-swap out --game` had
// already run (the stream controller's marker).
func (f *fakeSwap) openAsGame() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = true
	f.forCaps = []string{"game"}
	f.openedAt = time.Now()
}

// openAsPhoto opens the fake window as a queue-triggered photo window
// (the state a tick would have left).
func (f *fakeSwap) openAsPhoto() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = true
	f.forCaps = []string{"image.generate"}
	f.openedAt = time.Now()
}

// openAsVoice opens the fake window as if `jarvis-swap out --voice` had
// already run (the voice service's marker).
func (f *fakeSwap) openAsVoice() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = true
	f.forCaps = []string{"voice"}
	f.openedAt = time.Now()
}

// hangUpVoice is the voice service releasing a call's window from under
// the caller (its goodbye + DELETE /window/voice): the window stops
// being voice's without a jarvis-swap close call.
func (f *fakeSwap) hangUpVoice() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = false
	f.forCaps = nil
	f.openedAt = time.Time{}
}

// world is the tick's external facts: queue depths, the management
// API's unacked counts and the local jobs, plus the ledger's revocation
// calls (EVB-30: the window close revokes the window's capability
// leases before the brain comes home).
type world struct {
	mu       sync.Mutex
	depth    map[string]int // queue name → ready
	unacked  map[string]int // queue name → unacked
	depthErr error
	uaErr    error
	jobsErr  error
	running  int
	ready    []resources.ReadyJob
	revoked  [][]string        // every revoke call's cap set, in order
	ledger   *resources.Ledger // the voice window's GPU lease lands here (ELR-138)
}

func (w *world) setDepth(m map[string]int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.depth = m
}

func (w *world) setUnacked(m map[string]int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unacked = m
}

// newTestWindowController wires a controller over the world with the
// plan-default config and two watched (brain-out) capabilities; the
// depth snapshot covers a wider catalog, as production does (every
// catalog capability, EVB-30).
func newTestWindowController(t *testing.T, swap SwapRunner, w *world, pub Publisher) *windowController {
	t.Helper()
	// The voice window's GPU lease is backed by a real (in-memory)
	// ledger, as in production — the tests assert on its contents.
	if w.ledger == nil {
		w.ledger = resources.New(resources.Device{Name: resources.DeviceGPU, Present: true, VRAMTotalMB: 24576})
	}
	wc := newWindowController(
		resources.DefaultWindowConfig(),
		swap,
		[]string{"image.generate", "video.render"},
		[]string{"audio.transcribe", "image.describe", "image.generate", "llm.small", "video.render"},
		func(ctx context.Context, name string) (int, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.depthErr != nil {
				return 0, w.depthErr
			}
			return w.depth[name], nil
		},
		func(ctx context.Context) (map[string]int, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.uaErr != nil {
				return nil, w.uaErr
			}
			out := make(map[string]int, len(w.unacked))
			for k, v := range w.unacked {
				out[k] = v
			}
			return out, nil
		},
		func(ctx context.Context) (int, []resources.ReadyJob, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.jobsErr != nil {
				return 0, nil, w.jobsErr
			}
			return w.running, w.ready, nil
		},
		func(caps []string) []resources.Lease {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.revoked = append(w.revoked, append([]string{}, caps...))
			return nil
		},
		func(mb int64, owner string) (resources.Lease, bool) { return w.ledger.SetVoiceLease(mb, owner) },
		func() (resources.Lease, bool) { return w.ledger.ClearVoiceLease() },
		pub,
		prometheus.NewRegistry(),
		slog.New(slog.DiscardHandler),
	)
	// Deterministic steady-state probe: the production default probes the
	// real engine (httpBrainUp); the tests decide the brain's fate.
	wc.brainUp = func(ctx context.Context) bool { return true }
	return wc
}

// lastRevoked returns the cap set of the most recent revoke call (nil
// when the window never revoked anything).
func (w *world) lastRevoked() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.revoked) == 0 {
		return nil
	}
	return w.revoked[len(w.revoked)-1]
}

// TestWindowLifecycle is the acceptance path: queued GPU work and an
// idle brain open the window for exactly the capability with work;
// inside the window the drain is watched (ready AND unacked); a
// drained window younger than min_window holds (no thrash); an older
// drained window closes, with the window.opened / window.closed events
// in between.
func TestWindowLifecycle(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 2}}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	wc.brainUp = func(context.Context) bool { return false }
	ctx := context.Background()

	// 1) Work queued, brain idle → the window opens for the one
	//    capability with work (not the empty one).
	wc.tick(ctx)
	if !swap.open || swap.openCalls != 1 || len(swap.forCaps) != 1 || swap.forCaps[0] != "image.generate" {
		t.Fatalf("first tick: open=%v calls=%d for=%v, want open for [image.generate]",
			swap.open, swap.openCalls, swap.forCaps)
	}
	if got := pub.keys(); !lastIs(got, "window.opened") {
		t.Fatalf("events = %v, want last window.opened", got)
	}

	// 2) Inside the window, work still queued → hold (drain, don't
	//    close): the second tick must not close and must not reopen.
	wc.tick(ctx)
	if !swap.open || swap.closeCalls != 0 || swap.openCalls != 1 {
		t.Fatalf("work queued: open=%v closes=%d opens=%d", swap.open, swap.closeCalls, swap.openCalls)
	}

	// 3) The work finishes (ready zero) but the window is younger than
	//    min_window → hold (no thrash).
	w.setDepth(map[string]int{})
	wc.tick(ctx)
	if !swap.open || swap.closeCalls != 0 {
		t.Fatalf("drained but young: open=%v closes=%d, want still open", swap.open, swap.closeCalls)
	}

	// 4) The window passes min_window, still drained → close.
	swap.backdate(3 * time.Minute)
	wc.tick(ctx)
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("drained + old: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}
	if swap.lastClose != "drained (all capability queues empty)" {
		t.Fatalf("close reason = %q", swap.lastClose)
	}
	if got := pub.keys(); !lastIs(got, "window.closed") {
		t.Fatalf("events = %v, want last window.closed", got)
	}
}

// TestWindowUnackedKeepsWindowOpen: the in-flight message the worker
// holds unacked is work — with the management API up it counts, and
// when the API is down the controller falls back to ready counts
// (which here still say "not drained", the safe direction).
func TestWindowUnackedKeepsWindowOpen(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	wc.brainUp = func(context.Context) bool { return false }
	ctx := context.Background()

	wc.tick(ctx) // open
	if !swap.open {
		t.Fatalf("setup: the window should open")
	}
	// The job confirms: ready drops to zero while the worker still
	// holds the delivery unacked.
	w.setDepth(map[string]int{})
	w.setUnacked(map[string]int{queue.CapQueueName("image.generate"): 1})
	swap.backdate(10 * time.Minute)
	wc.tick(ctx)
	if !swap.open || swap.closeCalls != 0 {
		t.Fatalf("in-flight work unacked: open=%v closes=%d, want still open", swap.open, swap.closeCalls)
	}
	// The Result is confirmed (unacked zero): drained and old → close.
	w.setUnacked(map[string]int{})
	wc.tick(ctx)
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("confirmed: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}

	// With the management API down the fallback is ready-only: a zero
	// ready count would look drained even with an in-flight delivery,
	// so the tick must hold rather than close on a guess.
	swap2 := &fakeSwap{}
	w2 := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}, uaErr: errors.New("mgmt down")}
	wc2 := newTestWindowController(t, swap2, w2, &fakePub{})
	wc2.brainUp = func(context.Context) bool { return false }
	wc2.tick(ctx) // open (ready 1)
	w2.setDepth(map[string]int{})
	swap2.backdate(10 * time.Minute)
	wc2.tick(ctx)
	if !swap2.open {
		t.Fatalf("mgmt down + ready-only: the in-flight work must keep the window open")
	}
}

// TestWindowRule3: a running local round blocks the open; when it
// finishes, the next tick opens (the queued work is still there).
func TestWindowRule3(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 4}, running: 1}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	ctx := context.Background()

	wc.tick(ctx)
	if swap.open || swap.openCalls != 0 {
		t.Fatalf("rule 3: a running local round must block the open (open=%v)", swap.open)
	}
	w.mu.Lock()
	w.running = 0
	w.mu.Unlock()
	wc.tick(ctx)
	if !swap.open || swap.openCalls != 1 {
		t.Fatalf("after the round ends: open=%v calls=%d, want open", swap.open, swap.openCalls)
	}
}

// TestWindowBrainWaitCloses: a ready brain job that has waited past
// max_brain_wait closes the window even with work still queued — the
// job resumes the moment the brain is back.
func TestWindowBrainWaitCloses(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	wc.brainUp = func(context.Context) bool { return false }
	ctx := context.Background()

	wc.tick(ctx) // open (a ready job does not block the open — only running does)
	if !swap.open {
		t.Fatalf("setup: the window should open")
	}
	now := time.Now()
	w.mu.Lock()
	w.ready = []resources.ReadyJob{{ID: "brain-42", ReadySince: now.Add(-21 * time.Minute)}}
	w.mu.Unlock()
	swap.backdate(30 * time.Minute)
	wc.tick(ctx)
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("brain wait: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}
	if !strings.HasPrefix(swap.lastClose, "brain job brain-42") {
		t.Fatalf("close reason = %q, want the brain-wait reason", swap.lastClose)
	}

	// And under max_brain_wait the window holds (the job is young).
	swap2 := &fakeSwap{}
	w2 := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc2 := newTestWindowController(t, swap2, w2, &fakePub{})
	wc2.brainUp = func(context.Context) bool { return false }
	wc2.tick(ctx)
	w2.mu.Lock()
	w2.ready = []resources.ReadyJob{{ID: "brain-7", ReadySince: now.Add(-5 * time.Minute)}}
	w2.mu.Unlock()
	swap2.backdate(30 * time.Minute)
	wc2.tick(ctx)
	if !swap2.open || swap2.closeCalls != 0 {
		t.Fatalf("young brain job: open=%v closes=%d, want still open", swap2.open, swap2.closeCalls)
	}

	// A job already ready BEFORE the window opened (the store's
	// backlog) does not close the window no matter how long it has
	// waited: its wait is the queue's, not the window's (EVB-30: a
	// 21-day-old ready job closed every window on its first tick and
	// aborted the Phase 4 gate).
	swap3 := &fakeSwap{}
	w3 := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc3 := newTestWindowController(t, swap3, w3, &fakePub{})
	wc3.brainUp = func(context.Context) bool { return false }
	wc3.tick(ctx)
	w3.mu.Lock()
	w3.ready = []resources.ReadyJob{{ID: "stale-1", ReadySince: now.Add(-24 * time.Hour)}}
	w3.mu.Unlock()
	swap3.backdate(30 * time.Minute)
	wc3.tick(ctx)
	if !swap3.open || swap3.closeCalls != 0 {
		t.Fatalf("stale backlog job: open=%v closes=%d, want still open", swap3.open, swap3.closeCalls)
	}
}

// TestWindowCloseRevokesCaps: the drained close revokes exactly the
// window's watched (brain-out) capability leases before the brain comes
// home (EVB-30) — a worker holding a stale lease would consume the next
// message with the art service already stopped.
func TestWindowCloseRevokesCaps(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	ctx := context.Background()

	wc.tick(ctx) // open
	if !swap.open {
		t.Fatalf("setup: the window should open")
	}
	w.setDepth(map[string]int{})
	swap.backdate(10 * time.Minute)
	wc.tick(ctx) // drained + old → close
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("close: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}
	got := w.lastRevoked()
	want := []string{"image.generate", "video.render"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("revoked caps = %v, want the window's caps %v", got, want)
	}
}

// TestWindowStaleMarker: a window state file without an opened_at
// (hand-written, truncated, or from before EVB-27) is closed on the
// first tick so the controller takes over from a known state.
func TestWindowStaleMarker(t *testing.T) {
	swap := &fakeSwap{}
	swap.mu.Lock()
	swap.open = true // no opened_at
	swap.mu.Unlock()
	wc := newTestWindowController(t, swap, &world{}, &fakePub{})
	wc.tick(context.Background())
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("stale marker: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}
}

// TestTickStaleMarkerCloses: an open marker left by an aborted out is
// stale when the brain is serving and no swap is in flight.
func TestTickStaleMarkerCloses(t *testing.T) {
	swap := &fakeSwap{
		open:     true,
		forCaps:  []string{"image.generate"},
		openedAt: time.Now().Add(-5 * time.Minute),
	}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	wc.brainUp = func(context.Context) bool { return true }

	wc.tick(context.Background())
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("stale marker: open=%v closes=%d, want one close", swap.open, swap.closeCalls)
	}
	if !strings.Contains(wc.last.Reason, "stale window state") {
		t.Fatalf("close reason = %q, want it to contain stale window state", wc.last.Reason)
	}
}

// TestWindowSwapFailuresRetry: a failed open or close publishes no
// event and is retried on the next tick (the decision is recomputed
// from the world each tick, so the retry needs no state of its own).
func TestWindowSwapFailuresRetry(t *testing.T) {
	swap := &fakeSwap{failOpen: errors.New("docker exploded")}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	ctx := context.Background()

	wc.tick(ctx)
	if swap.openCalls != 1 || swap.open {
		t.Fatalf("failed open: calls=%d open=%v", swap.openCalls, swap.open)
	}
	if len(pub.keys()) != 0 {
		t.Fatalf("a failed open must not publish: %v", pub.keys())
	}
	swap.mu.Lock()
	swap.failOpen = nil
	swap.mu.Unlock()
	wc.tick(ctx)
	if !swap.open {
		t.Fatalf("retry: the window should open")
	}
	if got := pub.keys(); !lastIs(got, "window.opened") {
		t.Fatalf("events after retry = %v, want window.opened", got)
	}

	// The same for a failed close: drained + old, close fails, still
	// open; next tick closes for real.
	w.setDepth(map[string]int{})
	swap.backdate(10 * time.Minute)
	swap.mu.Lock()
	swap.failClose = errors.New("brain start hung")
	swap.mu.Unlock()
	wc.tick(ctx)
	if swap.closeCalls != 1 || !swap.open {
		t.Fatalf("failed close: calls=%d open=%v", swap.closeCalls, swap.open)
	}
	swap.mu.Lock()
	swap.failClose = nil
	swap.mu.Unlock()
	wc.tick(ctx)
	if swap.open || swap.closeCalls != 2 {
		t.Fatalf("close retry: open=%v calls=%d", swap.open, swap.closeCalls)
	}
}

// TestWindowTickHoldsGameWindow: a window opened for the game
// (for:["game"]) belongs to the stream controller — the tick's queue
// policy (drained / max / brain wait) must not run against it, or a
// drained or maxed-out decision would close the window under a running
// game. The failsafe is the 4 h watchdog-maintenance deadline the
// keepalive re-arms, not the tick.
func TestWindowTickHoldsGameWindow(t *testing.T) {
	swap := &fakeSwap{}
	swap.openAsGame()
	w := &world{depth: map[string]int{}} // fully drained
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	ctx := context.Background()

	swap.backdate(3 * time.Hour) // past max_window — the queue policy would close
	wc.tick(ctx)
	if !swap.open || swap.closeCalls != 0 || swap.openGameCalls != 0 {
		t.Fatalf("game window: open=%v closes=%d openGame=%d, want untouched by the tick",
			swap.open, swap.closeCalls, swap.openGameCalls)
	}
	st := wc.State()
	if !st.Open || st.Reason != "held for the active game (the stream controller owns it)" {
		t.Fatalf("window state = %+v, want held for the game", st)
	}
	if got := pub.keys(); len(got) != 0 {
		t.Fatalf("events = %v, want none (no close, no reopen)", got)
	}
}

// A benchmark window has no cap.* depth, so it reads as drained; it is
// held while jarvis-benchrun's marker is fresh and closed once it is stale.
func TestWindowTickHoldsBenchWindow(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "bench-hold")
	t.Setenv("BENCH_HOLD_FILE", hold)
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	swap := &fakeSwap{open: true, forCaps: []string{benchWindowTag}, openedAt: time.Now().Add(-time.Hour)}
	wc := newTestWindowController(t, swap, &world{depth: map[string]int{}}, &fakePub{})

	wc.tick(context.Background())
	if !swap.open || swap.closeCalls != 0 {
		t.Fatalf("fresh marker: open=%v closes=%d, want the window held", swap.open, swap.closeCalls)
	}

	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(hold, old, old); err != nil {
		t.Fatal(err)
	}
	wc.tick(context.Background())
	if swap.closeCalls != 1 {
		t.Fatalf("stale marker: closes=%d, want the window closed", swap.closeCalls)
	}
}

// TestAcquireForGame: the game watchdog's open path.
//   - window closed, brain up → jarvis-swap out --game (window.opened)
//   - steady state (open for the game, brain down) → a no-op, no event
//   - a photo window open → converted in place to the game window
//   - a failed swap (the round guard) → error, no window.opened
func TestAcquireForGame(t *testing.T) {
	ctx := context.Background()

	swap := &fakeSwap{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, &world{}, pub)
	if err := wc.AcquireForGame(ctx, "steam game active (steam-game)", "nathan"); err != nil {
		t.Fatalf("AcquireForGame: %v", err)
	}
	if swap.openGameCalls != 1 || !swap.open || len(swap.forCaps) != 1 || swap.forCaps[0] != "game" {
		t.Fatalf("acquire: openGame=%d open=%v for=%v, want one open --game for [game]",
			swap.openGameCalls, swap.open, swap.forCaps)
	}
	if swap.lastOpenGame != "steam game active (steam-game)" {
		t.Fatalf("open reason = %q", swap.lastOpenGame)
	}
	if got := pub.keys(); !lastIs(got, "window.opened") {
		t.Fatalf("events = %v, want last window.opened", got)
	}

	// Steady state: open for the game, brain down → no new call, no event.
	wc.brainUp = func(context.Context) bool { return false }
	if err := wc.AcquireForGame(ctx, "steam game active (keepalive)", "nathan"); err != nil {
		t.Fatalf("steady state: %v", err)
	}
	if swap.openGameCalls != 1 || len(pub.keys()) != 1 {
		t.Fatalf("steady state: openGame=%d events=%v, want no new call or event", swap.openGameCalls, pub.keys())
	}

	// A photo window open → converted to the game window.
	swap2 := &fakeSwap{}
	swap2.openAsPhoto()
	pub2 := &fakePub{}
	wc2 := newTestWindowController(t, swap2, &world{}, pub2)
	if err := wc2.AcquireForGame(ctx, "steam game active (steam-game)", "nathan"); err != nil {
		t.Fatalf("convert: %v", err)
	}
	if swap2.openGameCalls != 1 || !swap2.open || len(swap2.forCaps) != 1 || swap2.forCaps[0] != "game" {
		t.Fatalf("convert: openGame=%d open=%v for=%v, want the game window",
			swap2.openGameCalls, swap2.open, swap2.forCaps)
	}

	// A failed swap: the error comes back, nothing is published.
	swap3 := &fakeSwap{failOpenGame: errors.New("round running")}
	pub3 := &fakePub{}
	wc3 := newTestWindowController(t, swap3, &world{}, pub3)
	if err := wc3.AcquireForGame(ctx, "steam game active (steam-game)", "nathan"); err == nil {
		t.Fatal("a failed jarvis-swap must return its error")
	}
	if got := pub3.keys(); len(got) != 0 {
		t.Fatalf("a failed acquire must not publish: %v", got)
	}
}

// TestReleaseFromGame: the game-end path.
//   - window closed → a no-op
//   - open but a PHOTO window → left for the queue policy (no close, no event)
//   - open for the game → jarvis-swap in, with the window.closed event
func TestReleaseFromGame(t *testing.T) {
	ctx := context.Background()

	swap := &fakeSwap{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, &world{}, pub)
	if err := wc.ReleaseFromGame(ctx, "steam game ended"); err != nil {
		t.Fatalf("closed: %v", err)
	}
	if swap.closeCalls != 0 || len(pub.keys()) != 0 {
		t.Fatalf("closed: closes=%d events=%v, want a no-op", swap.closeCalls, pub.keys())
	}

	// Open but not the game's → left alone.
	swap2 := &fakeSwap{}
	swap2.openAsPhoto()
	pub2 := &fakePub{}
	wc2 := newTestWindowController(t, swap2, &world{}, pub2)
	if err := wc2.ReleaseFromGame(ctx, "steam game ended"); err != nil {
		t.Fatalf("photo window: %v", err)
	}
	if !swap2.open || swap2.closeCalls != 0 || len(pub2.keys()) != 0 {
		t.Fatalf("photo window: open=%v closes=%d events=%v, want left for the queue policy",
			swap2.open, swap2.closeCalls, pub2.keys())
	}

	// Open for the game → closed.
	swap3 := &fakeSwap{}
	swap3.openAsGame()
	pub3 := &fakePub{}
	wc3 := newTestWindowController(t, swap3, &world{}, pub3)
	if err := wc3.ReleaseFromGame(ctx, "steam game ended"); err != nil {
		t.Fatalf("game window: %v", err)
	}
	if swap3.open || swap3.closeCalls != 1 || swap3.lastClose != "steam game ended" {
		t.Fatalf("game window: open=%v closes=%d last=%q, want closed once",
			swap3.open, swap3.closeCalls, swap3.lastClose)
	}
	if got := pub3.keys(); !lastIs(got, "window.closed") {
		t.Fatalf("events = %v, want last window.closed", got)
	}
}

// TestWindowTickHoldsVoiceWindow: a window opened for a voice call
// (for:["voice"]) belongs to the voice service — the tick's queue
// policy must not run against it, or a drained or maxed-out decision
// would close the window under a live call. The failsafe is the
// watchdog-maintenance deadline re-armed at open, not the tick.
func TestWindowTickHoldsVoiceWindow(t *testing.T) {
	swap := &fakeSwap{}
	swap.openAsVoice()
	w := &world{depth: map[string]int{}} // fully drained
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	ctx := context.Background()

	swap.backdate(3 * time.Hour) // past max_window — the queue policy would close
	wc.tick(ctx)
	if !swap.open || swap.closeCalls != 0 {
		t.Fatalf("voice window: open=%v closes=%d, want untouched by the tick",
			swap.open, swap.closeCalls)
	}
	st := wc.State()
	if !st.Open || st.Reason != "held for the active voice call (the voice service owns it)" {
		t.Fatalf("window state = %+v, want held for the voice call", st)
	}
	if got := pub.keys(); len(got) != 0 {
		t.Fatalf("events = %v, want none (no close, no reopen)", got)
	}
}

// TestAcquireForVoice: the voice service's open path.
//   - window closed → jarvis-swap out --voice (window.opened)
//   - steady state (open for voice, brain down) → a no-op, no event
//   - a photo window open → left alone, error (the call degrades)
//   - a failed swap (the round guard) → error, no window.opened
func TestAcquireForVoice(t *testing.T) {
	ctx := context.Background()

	swap := &fakeSwap{}
	pub := &fakePub{}
	w := &world{}
	wc := newTestWindowController(t, swap, w, pub)
	if err := wc.AcquireForVoice(ctx, "voice call session", "nathan", 0); err != nil {
		t.Fatalf("AcquireForVoice: %v", err)
	}
	if swap.openVoiceCalls != 1 || !swap.open || len(swap.forCaps) != 1 || swap.forCaps[0] != "voice" {
		t.Fatalf("acquire: openVoice=%d open=%v for=%v, want one open --voice for [voice]",
			swap.openVoiceCalls, swap.open, swap.forCaps)
	}
	if swap.lastOpenVoice != "voice call session" {
		t.Fatalf("open reason = %q", swap.lastOpenVoice)
	}
	if got := pub.keys(); !lastIs(got, "lease.granted") {
		t.Fatalf("events = %v, want last lease.granted (the window's GPU lease, ELR-138)", got)
	}
	// The window's GPU lease is in the ledger: moshi's footprint, held by voice.
	if leases := w.ledger.ActiveLeases(); len(leases) != 1 ||
		leases[0].Holder != resources.VoiceHolder || leases[0].Device != resources.DeviceGPU ||
		leases[0].VRAMMB != 17500 {
		t.Fatalf("voice lease = %+v, want one 17500 MB gpu lease held by voice", leases)
	}

	// Steady state: open for voice, brain down → no new call, no new event
	// (the lease is already in the ledger — the re-assert is a no-op).
	wc.brainUp = func(context.Context) bool { return false }
	if err := wc.AcquireForVoice(ctx, "voice call session (re-check)", "nathan", 0); err != nil {
		t.Fatalf("steady state: %v", err)
	}
	if swap.openVoiceCalls != 1 || len(pub.keys()) != 2 {
		t.Fatalf("steady state: openVoice=%d events=%v, want no new call or event", swap.openVoiceCalls, pub.keys())
	}

	// A GAME window open → never preempted (rank 0 beats the call's 1):
	// left untouched, error back, the call degrades to the LLM path.
	swapGame := &fakeSwap{}
	swapGame.openAsGame()
	pubGame := &fakePub{}
	wGame := &world{}
	wcGame := newTestWindowController(t, swapGame, wGame, pubGame)
	if err := wcGame.AcquireForVoice(ctx, "voice call session", "nathan", 0); err == nil {
		t.Fatal("a game owns the 4090 — the call must be refused, not converted")
	}
	if !swapGame.open || swapGame.forCaps[0] != "game" || swapGame.openVoiceCalls != 0 ||
		swapGame.closeCalls != 0 || len(wGame.revoked) != 0 || len(pubGame.keys()) != 0 {
		t.Fatalf("game window: open=%v for=%v openVoice=%d closes=%d revoked=%v events=%v — want untouched",
			swapGame.open, swapGame.forCaps, swapGame.openVoiceCalls, swapGame.closeCalls,
			wGame.revoked, pubGame.keys())
	}

	// A failed swap: the error comes back, nothing is published.
	swap3 := &fakeSwap{failOpenVoice: errors.New("round running")}
	pub3 := &fakePub{}
	wc3 := newTestWindowController(t, swap3, &world{}, pub3)
	if err := wc3.AcquireForVoice(ctx, "voice call session", "nathan", 0); err == nil {
		t.Fatal("a failed jarvis-swap must return its error")
	}
	if got := pub3.keys(); len(got) != 0 {
		t.Fatalf("a failed acquire must not publish: %v", got)
	}
}

// TestVoicePreemptsCapabilityWindow is card vc-4's first acceptance
// case: a photo/capability window in flight (its GPU leases held) does
// NOT hold the 4090 against a call. The leases are revoked the way the
// game path does it — a lease.released event per displaced worker so the
// capability workers stop and requeue — the window is closed, and the
// voice window opens.
func TestVoicePreemptsCapabilityWindow(t *testing.T) {
	ctx := context.Background()

	swap := &fakeSwap{}
	swap.openAsPhoto() // image.generate is inside a brain-out window
	pub := &fakePub{}
	w := &world{}
	wc := newTestWindowController(t, swap, w, pub)
	// The ledger hands back the leases it revokes (as production does),
	// so the revocation events are observable here.
	wc.revoke = func(caps []string) []resources.Lease {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.revoked = append(w.revoked, append([]string{}, caps...))
		ls := make([]resources.Lease, 0, len(caps))
		for _, c := range caps {
			ls = append(ls, resources.Lease{ID: "lease-" + c, Capability: c,
				Device: resources.DeviceGPU, VRAMMB: 20000})
		}
		return ls
	}

	if err := wc.AcquireForVoice(ctx, "voice call session", "nathan", 0); err != nil {
		t.Fatalf("preempting a photo window must succeed: %v", err)
	}
	if got := w.lastRevoked(); len(got) != 1 || got[0] != "image.generate" {
		t.Fatalf("revoked = %v, want the photo capability's leases revoked", got)
	}
	if got := pub.keys(); !containsAll(got, "lease.released", "window.preempted", "window.closed", "window.opened") {
		t.Fatalf("events = %v, want lease.released → window.preempted/closed → window.opened", got)
	}
	if swap.openVoiceCalls != 1 || !swap.open || len(swap.forCaps) != 1 || swap.forCaps[0] != "voice" {
		t.Fatalf("after preemption: openVoice=%d open=%v for=%v, want the voice window",
			swap.openVoiceCalls, swap.open, swap.forCaps)
	}
	if leases := w.ledger.ActiveLeases(); len(leases) != 1 || leases[0].Holder != resources.VoiceHolder {
		t.Fatalf("leases = %+v, want only the voice lease after the swap", leases)
	}
}

// TestGameStartEndsCall is card vc-4's third acceptance case: a game
// takes a call's window. The call is told to say goodbye and hang up
// (endCall), its GPU lease leaves the ledger, and the game's open goes
// through — the game always wins, and a call that never hangs up must
// not strand the 4090.
func TestGameStartEndsCall(t *testing.T) {
	ctx := context.Background()

	newCase := func(callHangsUp bool) (*fakeSwap, *windowController, *world, *fakePub, *[]string, *[]string) {
		swap := &fakeSwap{}
		swap.openAsVoice()
		pub := &fakePub{}
		w := &world{}
		var asked []string
		var notices []string
		wc := newTestWindowController(t, swap, w, pub) // wires the in-memory ledger
		_, _ = w.ledger.SetVoiceLease(17500, "nathan") // the call's GPU lease
		wc.callEndGrace = 3 * time.Second
		wc.callEndPoll = 10 * time.Millisecond
		wc.endCall = func(_ context.Context, _, notice string) error {
			asked = append(asked, "goodbye")
			notices = append(notices, notice)
			if callHangsUp {
				// The voice service says its goodbye, hangs up, and
				// releases the window (DELETE /window/voice).
				swap.hangUpVoice()
			}
			return nil
		}
		return swap, wc, w, pub, &asked, &notices
	}

	// A call that answers the handoff: goodbye first, window gone, game in.
	swap, wc, w, _, asked, notices := newCase(true)
	if err := wc.AcquireForGame(ctx, "steam game started", "nathan"); err != nil {
		t.Fatalf("AcquireForGame during a call: %v", err)
	}
	if len(*asked) != 1 {
		t.Fatalf("endCall called %d times, want 1 (the goodbye handoff)", len(*asked))
	}
	// mu-8: the notice names the game's owner (the display hook is not
	// wired in tests, so the id itself).
	if len(*notices) != 1 || (*notices)[0] != "nathan started a game; your call ended" {
		t.Fatalf("notice = %v, want the game owner's goodbye line", *notices)
	}
	if leases := w.ledger.ActiveLeases(); len(leases) != 0 {
		t.Fatalf("leases = %+v, want the call's GPU lease gone", leases)
	}
	if !swap.open || len(swap.forCaps) != 1 || swap.forCaps[0] != "game" {
		t.Fatalf("after the game: open=%v for=%v, want the game's window", swap.open, swap.forCaps)
	}

	// A call that does not hang up in time: the game takes the 4090 anyway.
	swap2 := &fakeSwap{}
	swap2.openAsVoice()
	pub2 := &fakePub{}
	w2 := &world{}
	wc2 := newTestWindowController(t, swap2, w2, pub2)
	wc2.callEndGrace = 50 * time.Millisecond
	wc2.callEndPoll = 10 * time.Millisecond
	if err := wc2.AcquireForGame(ctx, "steam game started", "nathan"); err != nil {
		t.Fatalf("a stubborn call must not stop the game: %v", err)
	}
	if swap2.openGameCalls != 1 || !swap2.open || swap2.forCaps[0] != "game" {
		t.Fatalf("stubborn call: openGame=%d open=%v for=%v, want the game's window anyway",
			swap2.openGameCalls, swap2.open, swap2.forCaps)
	}
}

// TestVoicePreemptsRoundByYieldAsk is card vc-4's round case: a driver-
// local round holding the brain is ASKED to yield (the agent-run
// restart-signal file) instead of the swap waiting for it to finish. The
// ask writes the signal; the open then succeeds because the round is
// gone.
func TestVoicePreemptsRoundByYieldAsk(t *testing.T) {
	ctx := context.Background()

	dir := t.TempDir()
	rounds := []string{"chat-123"}
	swap := &fakeSwap{}
	swap.openVoiceGuard = func() bool { return len(rounds) > 0 }
	pub := &fakePub{}
	w := &world{}
	wc := newTestWindowController(t, swap, w, pub)
	wc.signalDir = dir
	wc.yieldTries = 3
	wc.yieldWait = time.Millisecond
	var asks []string
	wc.localRounds = func() []string { return append([]string(nil), rounds...) }
	// The ask is the agent-run restart-signal file; once it lands the
	// runner kills the round and requeues the job, so the guard clears.
	wc.requestYield = func(rs []string, reason string) error {
		if err := wc.writeYieldSignal(rs, reason); err != nil {
			return err
		}
		asks = append(asks, strings.Join(rs, ","))
		rounds = nil
		return nil
	}

	if err := wc.AcquireForVoice(ctx, "voice call session", "nathan", 0); err != nil {
		t.Fatalf("the round is cut and the window opens: %v", err)
	}
	if len(asks) != 1 || asks[0] != "chat-123" {
		t.Fatalf("yield asks = %v, want one for the running round", asks)
	}
	body, err := os.ReadFile(filepath.Join(dir, "restart-signal"))
	if err != nil || string(body) != "voice-call" {
		t.Fatalf("restart-signal = %q, %v — want the voice-call ask", string(body), err)
	}
	if swap.openVoiceCalls != 2 || !swap.open || swap.forCaps[0] != "voice" {
		t.Fatalf("openVoice=%d open=%v for=%v, want the retry to open the voice window",
			swap.openVoiceCalls, swap.open, swap.forCaps)
	}
	if got := pub.keys(); !containsAll(got, "window.preempted", "window.opened") {
		t.Fatalf("events = %v, want a window.preempted for the round then window.opened", got)
	}
}

// containsAll reports whether every want key appears in got.
func containsAll(got []string, want ...string) bool {
	have := map[string]bool{}
	for _, k := range got {
		have[k] = true
	}
	for _, w := range want {
		if !have[w] {
			return false
		}
	}
	return true
}

// TestReleaseFromVoice: the call-end path.
//   - window closed → a no-op
//   - open but a GAME window → left for the stream controller (no close, no event)
//   - open for voice → jarvis-swap in, with the window.closed event
func TestReleaseFromVoice(t *testing.T) {
	ctx := context.Background()

	swap := &fakeSwap{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, &world{}, pub)
	if err := wc.ReleaseFromVoice(ctx, "voice call ended"); err != nil {
		t.Fatalf("closed: %v", err)
	}
	if swap.closeCalls != 0 || len(pub.keys()) != 0 {
		t.Fatalf("closed: closes=%d events=%v, want a no-op", swap.closeCalls, pub.keys())
	}

	// Open but not voice's → left alone.
	swap2 := &fakeSwap{}
	swap2.openAsGame()
	pub2 := &fakePub{}
	wc2 := newTestWindowController(t, swap2, &world{}, pub2)
	if err := wc2.ReleaseFromVoice(ctx, "voice call ended"); err != nil {
		t.Fatalf("game window: %v", err)
	}
	if !swap2.open || swap2.closeCalls != 0 || len(pub2.keys()) != 0 {
		t.Fatalf("game window: open=%v closes=%d events=%v, want left for the stream controller",
			swap2.open, swap2.closeCalls, pub2.keys())
	}

	// Open for voice → closed.
	swap3 := &fakeSwap{}
	swap3.openAsVoice()
	pub3 := &fakePub{}
	wc3 := newTestWindowController(t, swap3, &world{}, pub3)
	if err := wc3.ReleaseFromVoice(ctx, "voice call ended (goodbye)"); err != nil {
		t.Fatalf("voice window: %v", err)
	}
	if swap3.open || swap3.closeCalls != 1 || swap3.lastClose != "voice call ended (goodbye)" {
		t.Fatalf("voice window: open=%v closes=%d last=%q, want closed once",
			swap3.open, swap3.closeCalls, swap3.lastClose)
	}
	if got := pub3.keys(); !lastIs(got, "window.closed") {
		t.Fatalf("events = %v, want last window.closed", got)
	}

	// Acquire, then release: the window's GPU lease (ELR-138) goes with
	// the window — the ledger is empty when the brain comes home.
	swap4 := &fakeSwap{}
	pub4 := &fakePub{}
	w4 := &world{}
	wc4 := newTestWindowController(t, swap4, w4, pub4)
	if err := wc4.AcquireForVoice(ctx, "voice call session", "nathan", 0); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := wc4.ReleaseFromVoice(ctx, "voice call ended (lease)"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if leases := w4.ledger.ActiveLeases(); len(leases) != 0 {
		t.Fatalf("after release: active leases = %+v, want none", leases)
	}
	if got := pub4.keys(); !lastIs(got, "lease.released") {
		t.Fatalf("events = %v, want last lease.released", got)
	}
}

// TestCloseWindowDropsVoiceLease: the generic close path (the tick
// policy's drained/idle/max close of a voice window, ELR-139) drops the
// window's GPU lease with the window, before the brain comes home.
func TestCloseWindowDropsVoiceLease(t *testing.T) {
	ctx := context.Background()
	swap := &fakeSwap{}
	pub := &fakePub{}
	w := &world{}
	wc := newTestWindowController(t, swap, w, pub)
	if err := wc.AcquireForVoice(ctx, "voice call session", "nathan", 0); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := wc.closeWindow(ctx, "drained", "voice"); err != nil {
		t.Fatalf("closeWindow: %v", err)
	}
	if swap.open {
		t.Fatal("closeWindow must close the window")
	}
	if leases := w.ledger.ActiveLeases(); len(leases) != 0 {
		t.Fatalf("after close: active leases = %+v, want none", leases)
	}
	// The lease is dropped BEFORE the brain comes home (EVB-30 ordering):
	// lease.released first, window.closed last.
	if got := pub.keys(); len(got) != 4 || got[2] != "lease.released" || !lastIs(got, "window.closed") {
		t.Fatalf("events = %v, want lease.released before window.closed", got)
	}
}

// --- vc-3: per-call duration, extend, and the deadline failsafe ---

// TestVoiceCallDuration: the call's time limit (vc-3, card item 1+5).
// minutes is clamped to 5..240, missing or non-positive means the 60
// default; the deadline lands on the controller (State().VoiceUntil)
// and the watchdog maintain window is armed at duration + 30 (the plan:
// "the maintain is always duration + 30").
func TestVoiceCallDuration(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		minutes int
		want    int // effective minutes after clampVoiceMinutes
	}{
		{"missing defaults to 60", 0, 60},
		{"non-positive defaults to 60", -5, 60},
		{"below floor clamps to 5", 1, 5},
		{"in range stays", 90, 90},
		{"at ceiling stays", 240, 240},
		{"above ceiling clamps to 240", 999, 240},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			swap := &fakeSwap{}
			w := &world{depth: map[string]int{}}
			wc := newTestWindowController(t, swap, w, &fakePub{})
			now := t0
			wc.now = func() time.Time { return now }
			if err := wc.AcquireForVoice(ctx, "test call", "nathan", tc.minutes); err != nil {
				t.Fatalf("acquire: %v", err)
			}
			wantMaintain := time.Duration(tc.want+30) * time.Minute
			if got := swap.lastOpenVoiceMaintain; got != wantMaintain {
				t.Fatalf("maintain = %s, want %s (duration + 30)", got, wantMaintain)
			}
			wantUntil := t0.Add(time.Duration(tc.want) * time.Minute)
			if st := wc.State(); !st.VoiceUntil.Equal(wantUntil) {
				t.Fatalf("voice_until = %s, want %s", st.VoiceUntil, wantUntil)
			}
		})
	}
}

// TestExtendVoice: the extend path (vc-3, card item 2). 15-minute steps
// add to the deadline, capped at 240 total from the call start; the
// watchdog maintain is re-armed to the new total + 30 — without it the
// failsafe would re-arm the brain mid-call on an extended call.
func TestExtendVoice(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	type rearmCall struct {
		reason string
		d      time.Duration
	}
	newCall := func(t *testing.T, minutes int) (*windowController, *[]rearmCall) {
		t.Helper()
		swap := &fakeSwap{}
		w := &world{depth: map[string]int{}}
		wc := newTestWindowController(t, swap, w, &fakePub{})
		now := t0
		wc.now = func() time.Time { return now }
		rearms := &[]rearmCall{}
		wc.rearmMaintain = func(reason string, d time.Duration) error {
			*rearms = append(*rearms, rearmCall{reason, d})
			return nil
		}
		if err := wc.AcquireForVoice(ctx, "test call", "nathan", minutes); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		return wc, rearms
	}

	// One step: 60 + 15 → 75, maintain re-armed at 105.
	wc, rearms := newCall(t, 60)
	until, err := wc.ExtendVoice(15)
	if err != nil {
		t.Fatalf("extend: %v", err)
	}
	if !until.Equal(t0.Add(75 * time.Minute)) {
		t.Fatalf("until = %s, want %s", until, t0.Add(75*time.Minute))
	}
	if st := wc.State(); !st.VoiceUntil.Equal(t0.Add(75 * time.Minute)) {
		t.Fatalf("state voice_until = %s, want %s", st.VoiceUntil, t0.Add(75*time.Minute))
	}
	if len(*rearms) != 1 || (*rearms)[0].d != 105*time.Minute {
		t.Fatalf("rearms = %+v, want one re-arm at 105m (75 + 30)", *rearms)
	}

	// Two steps: +15 then +30 → 105 total, maintain follows each.
	wc2, rearms2 := newCall(t, 60)
	if _, err := wc2.ExtendVoice(15); err != nil {
		t.Fatalf("extend 1: %v", err)
	}
	until2, err := wc2.ExtendVoice(30)
	if err != nil {
		t.Fatalf("extend 2: %v", err)
	}
	if !until2.Equal(t0.Add(105 * time.Minute)) {
		t.Fatalf("until = %s, want %s", until2, t0.Add(105*time.Minute))
	}
	if len(*rearms2) != 2 || (*rearms2)[1].d != 135*time.Minute {
		t.Fatalf("rearms = %+v, want two, last at 135m (105 + 30)", *rearms2)
	}

	// At the ceiling already: an extend is a no-op (no re-arm — nothing
	// advanced), the deadline stays at 240 from the call start.
	wc3, rearms3 := newCall(t, 999) // clamps to 240
	until3, err := wc3.ExtendVoice(15)
	if err != nil {
		t.Fatalf("extend at ceiling: %v", err)
	}
	if !until3.Equal(t0.Add(240 * time.Minute)) {
		t.Fatalf("until = %s, want %s (capped)", until3, t0.Add(240*time.Minute))
	}
	if len(*rearms3) != 0 {
		t.Fatalf("rearms = %+v, want none (the deadline did not advance)", *rearms3)
	}

	// Mid-extension cap: 200 + 60 → 240 (not 260), maintain at 270.
	wc4, rearms4 := newCall(t, 200)
	until4, err := wc4.ExtendVoice(60)
	if err != nil {
		t.Fatalf("extend past ceiling: %v", err)
	}
	if !until4.Equal(t0.Add(240 * time.Minute)) {
		t.Fatalf("until = %s, want %s (capped at 240 total)", until4, t0.Add(240*time.Minute))
	}
	if len(*rearms4) != 1 || (*rearms4)[0].d != 270*time.Minute {
		t.Fatalf("rearms = %+v, want one at 270m (240 + 30)", *rearms4)
	}

	// Errors: no call open, non-positive minutes, and a released call
	// (the deadline dies with the window).
	fresh := &fakeSwap{}
	wc5 := newTestWindowController(t, fresh, &world{depth: map[string]int{}}, &fakePub{})
	if _, err := wc5.ExtendVoice(15); err == nil {
		t.Fatal("extend with no call open must error")
	}
	if _, err := wc5.ExtendVoice(0); err == nil {
		t.Fatal("extend with 0 minutes must error")
	}
	if _, err := wc5.ExtendVoice(-5); err == nil {
		t.Fatal("extend with negative minutes must error")
	}
	wc6 := newTestWindowController(t, &fakeSwap{}, &world{depth: map[string]int{}}, &fakePub{})
	if err := wc6.AcquireForVoice(ctx, "short call", "nathan", 60); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := wc6.ReleaseFromVoice(ctx, "voice call ended"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := wc6.ExtendVoice(15); err == nil {
		t.Fatal("extend after release must error (no call window is open)")
	}
}

// TestTickReleasesVoiceAtDeadline: the 30 s tick's failsafe (vc-3, card
// item 4). A voice window past its deadline is released with reason
// "call time limit reached" — the queue policy still never touches it,
// the call's own deadline does. A voice window WITHOUT a deadline (a
// resourced restart mid-call: the deadline is in-memory) is held — the
// on-disk watchdog maintain (duration + 30) stays the failsafe.
func TestTickReleasesVoiceAtDeadline(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	now := t0

	swap := &fakeSwap{}
	w := &world{depth: map[string]int{}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	wc.now = func() time.Time { return now }
	if err := wc.AcquireForVoice(ctx, "test call", "nathan", 60); err != nil {
		t.Fatalf("acquire: %v", err)
	}

	// Before the deadline: held, and the deadline is visible in the state.
	now = t0.Add(59 * time.Minute)
	wc.tick(ctx)
	if !swap.open || swap.closeCalls != 0 {
		t.Fatalf("before deadline: open=%v closes=%d, want held", swap.open, swap.closeCalls)
	}
	if st := wc.State(); !st.VoiceUntil.Equal(t0.Add(60 * time.Minute)) {
		t.Fatalf("state voice_until = %s, want %s", st.VoiceUntil, t0.Add(time.Hour))
	}

	// Past the deadline: the tick releases the window.
	now = t0.Add(61 * time.Minute)
	wc.tick(ctx)
	if swap.open || swap.closeCalls != 1 || swap.lastClose != "call time limit reached" {
		t.Fatalf("past deadline: open=%v closes=%d last=%q, want released once",
			swap.open, swap.closeCalls, swap.lastClose)
	}
	if st := wc.State(); !st.VoiceUntil.IsZero() {
		t.Fatalf("state voice_until = %s after release, want zero", st.VoiceUntil)
	}
	// A later tick must not release again (the deadline is cleared).
	wc.tick(ctx)
	if swap.closeCalls != 1 {
		t.Fatalf("closes = %d, want still 1", swap.closeCalls)
	}

	// Deadline-less (the resourced-restart case): held, however stale.
	swap2 := &fakeSwap{}
	swap2.openAsVoice()
	swap2.backdate(25 * time.Hour)
	w2 := &world{depth: map[string]int{}}
	wc2 := newTestWindowController(t, swap2, w2, &fakePub{})
	now2 := t0.Add(30 * time.Hour)
	wc2.now = func() time.Time { return now2 }
	wc2.tick(ctx)
	if !swap2.open || swap2.closeCalls != 0 {
		t.Fatalf("deadline-less window: open=%v closes=%d, want held (the maintain is the failsafe)",
			swap2.open, swap2.closeCalls)
	}
}

// TestCloseRecordsBrainBack: a successful close (the tick policy's
// drained close) records when the brain came back (M6.3b) — the
// min_residency hold is measured from it.
func TestCloseRecordsBrainBack(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	ctx := context.Background()

	wc.tick(ctx) // open
	if !swap.open {
		t.Fatalf("setup: the window should open")
	}
	if !wc.brainBackAt.IsZero() {
		t.Fatalf("brainBackAt = %v before any close, want zero", wc.brainBackAt)
	}
	w.setDepth(map[string]int{})
	swap.backdate(10 * time.Minute) // past min_window
	wc.tick(ctx)                    // drained + old → close
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("close: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}
	if wc.brainBackAt.IsZero() {
		t.Fatal("a successful close must record brainBackAt")
	}
	if since := time.Since(wc.brainBackAt); since < 0 || since > 10*time.Second {
		t.Fatalf("brainBackAt = %v, want ~now", wc.brainBackAt)
	}
}

// TestCloseFailureDoesNotRecord: a failed close must not record
// brainBackAt (the brain is not back) — and the retried close that
// succeeds records it then.
func TestCloseFailureDoesNotRecord(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	ctx := context.Background()

	wc.tick(ctx) // open
	if !swap.open {
		t.Fatalf("setup: the window should open")
	}
	w.setDepth(map[string]int{})
	swap.backdate(10 * time.Minute)
	swap.mu.Lock()
	swap.failClose = errors.New("brain start hung")
	swap.mu.Unlock()
	wc.tick(ctx) // close attempted, fails
	if swap.closeCalls != 1 || !swap.open {
		t.Fatalf("failed close: calls=%d open=%v, want one failed attempt, still open", swap.closeCalls, swap.open)
	}
	if !wc.brainBackAt.IsZero() {
		t.Fatalf("a failed close must not record brainBackAt (got %v)", wc.brainBackAt)
	}
	swap.mu.Lock()
	swap.failClose = nil
	swap.mu.Unlock()
	wc.tick(ctx) // retry → closes for real
	if swap.open || swap.closeCalls != 2 {
		t.Fatalf("close retry: open=%v calls=%d, want closed", swap.open, swap.closeCalls)
	}
	if wc.brainBackAt.IsZero() {
		t.Fatal("the successful retry must record brainBackAt")
	}
}

// TestTickHoldsInsideMinResidency: a window that just closed (the brain
// came back moments ago) must not open again for queued capability work
// inside min_residency — a stream of photo jobs must not thrash the
// 4090 (M6.3b).
func TestTickHoldsInsideMinResidency(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	ctx := context.Background()

	wc.brainBackAt = time.Now() // the window just closed
	wc.tick(ctx)
	if swap.openCalls != 0 || swap.open {
		t.Fatalf("inside min_residency: openCalls=%d open=%v, want no open", swap.openCalls, swap.open)
	}
	st := wc.State()
	if st.Open {
		t.Fatalf("state = %+v, want closed", st)
	}
	if !strings.Contains(st.Reason, "min_residency") {
		t.Fatalf("hold reason = %q, want the min_residency reason", st.Reason)
	}
}

// TestTickOpensAfterMinResidency: past min_residency the queued work
// opens the window again. The controller has no clock hook (it uses the
// wall clock), so advancing the clock past it means backdating
// brainBackAt.
func TestTickOpensAfterMinResidency(t *testing.T) {
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	ctx := context.Background()

	// The brain came back past min_residency (default 3m).
	wc.brainBackAt = time.Now().Add(-4 * time.Minute)
	wc.tick(ctx)
	if swap.openCalls != 1 || !swap.open {
		t.Fatalf("past min_residency: openCalls=%d open=%v, want the window open", swap.openCalls, swap.open)
	}
	if len(swap.forCaps) != 1 || swap.forCaps[0] != "image.generate" {
		t.Fatalf("opened for %v, want [image.generate]", swap.forCaps)
	}
}

// TestStateShowsBrainBackAt: GET /state's window field carries
// brain_back_at after a close (M6.3b) and omits it before one
// (omitempty).
func TestStateShowsBrainBackAt(t *testing.T) {
	svc, _, _ := newTestService(t)
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	svc.window = newTestWindowController(t, swap, w, &fakePub{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", svc.handleState)

	// Before any close: brain_back_at is the zero time (zero = unknown,
	// no hold). Go's omitempty does not omit a time.Time struct, so the
	// field is always present in the JSON.
	code, st := doWith(t, mux, "GET", "/state", "")
	if code != http.StatusOK {
		t.Fatalf("state: %d", code)
	}
	winfo := st["window"].(map[string]any)
	if v, _ := winfo["brain_back_at"].(string); v != "0001-01-01T00:00:00Z" {
		t.Fatalf("brain_back_at = %v before any close, want the zero time", winfo["brain_back_at"])
	}

	// Open → drain → close.
	ctx := context.Background()
	svc.window.tick(ctx)
	if !swap.open {
		t.Fatalf("setup: the window should open")
	}
	w.setDepth(map[string]int{})
	swap.backdate(10 * time.Minute)
	svc.window.tick(ctx)
	if swap.open || swap.closeCalls != 1 {
		t.Fatalf("close: open=%v closes=%d, want closed", swap.open, swap.closeCalls)
	}

	code, st = doWith(t, mux, "GET", "/state", "")
	if code != http.StatusOK {
		t.Fatalf("state: %d", code)
	}
	winfo = st["window"].(map[string]any)
	if v, ok := winfo["brain_back_at"].(string); !ok || v == "" {
		t.Fatalf("brain_back_at = %v (%T) after a close, want an RFC3339 string", winfo["brain_back_at"], winfo["brain_back_at"])
	}
}

// TestMgmtBase derives the management API base from the amqp URL (same
// host and credentials, port 15672) and rejects a URL with no host.
func TestMgmtBase(t *testing.T) {
	base, user, err := mgmtBase("amqp://jarvis:jarvis-local@rabbitmq:5672")
	if err != nil || base != "http://rabbitmq:15672" {
		t.Fatalf("mgmtBase = %q, %v; want http://rabbitmq:15672", base, err)
	}
	if user == nil || user.Username() != "jarvis" {
		t.Fatalf("user = %v, want jarvis", user)
	}
	pass, _ := user.Password()
	if pass != "jarvis-local" {
		t.Fatalf("password = %q", pass)
	}
	if _, _, err := mgmtBase("amqp://:5672"); err == nil {
		t.Fatalf("a URL without a host must be an error")
	}
}

// writeJob puts one job in the store through the real store API and
// backdates its state file (the ready-since localJobs measures).
func writeJob(t *testing.T, store *agentjob.Store, id, driver, status string, age time.Duration) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{ID: id, Driver: driver}); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	if err := store.SetStatus(id, agentjob.State{Status: status}); err != nil {
		t.Fatalf("status %s: %v", id, err)
	}
	if age > 0 {
		p := filepath.Join(store.JobDir(id), "state.json")
		past := time.Now().Add(-age)
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatalf("chtimes %s: %v", id, err)
		}
	}
}

// writeJobWithDeps is writeJob with a depends_on list (ingested in one
// step — Ingest is a no-op for an existing id, so the deps must be in
// the first call).
func writeJobWithDeps(t *testing.T, store *agentjob.Store, id, driver, status string, age time.Duration, deps []string) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{ID: id, Driver: driver, DependsOn: deps}); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	if err := store.SetStatus(id, agentjob.State{Status: status}); err != nil {
		t.Fatalf("status %s: %v", id, err)
	}
	if age > 0 {
		p := filepath.Join(store.JobDir(id), "state.json")
		past := time.Now().Add(-age)
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatalf("chtimes %s: %v", id, err)
		}
	}
}

// writePhotoJob is writeJob with the photo tag (the executor is code —
// jarvis-photo — so the job is GPU work, not a brain round).
func writePhotoJob(t *testing.T, store *agentjob.Store, id, status string, age time.Duration) {
	t.Helper()
	spec := agentjob.Spec{ID: id, Tags: []string{agentjob.TagPhoto}}
	if _, err := store.Ingest(spec); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	if err := store.SetStatus(id, agentjob.State{Status: status}); err != nil {
		t.Fatalf("status %s: %v", id, err)
	}
	if age > 0 {
		p := filepath.Join(store.JobDir(id), "state.json")
		past := time.Now().Add(-age)
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatalf("chtimes %s: %v", id, err)
		}
	}
}

// TestLocalJobs counts the local (brain) jobs a tick sees: running and
// ready local ones, not remote-driver or waiting ones, with the state
// file's mtime as the ready time. Photo-tagged jobs are excluded even
// with a local driver — the running one must not block rule 3 (that
// deadlocks the window the job itself waits for) and the ready one's
// 30m wait must not trigger the brain-wait close. A ready local job
// whose depends_on is not all done is dep-blocked backlog: it cannot
// run even with the brain back, so its (days-old) wait must not count
// toward rule 4 — counting it would close every window on the first
// tick. A ready job whose deps ARE done counts (the brain could run it
// the moment it is back).
func TestLocalJobs(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	writeJob(t, store, "run-1", "", agentjob.Running, 0)
	writeJob(t, store, "ready-1", "", agentjob.Ready, 21*time.Minute)
	writeJob(t, store, "ready-remote", "sonnet", agentjob.Ready, 21*time.Minute)
	writeJob(t, store, "wait-1", "", agentjob.Waiting, 0)
	writeJob(t, store, "igpu-1", "igpu", agentjob.Running, 0) // not a brain job
	writePhotoJob(t, store, "photo-run", agentjob.Running, 0)
	writePhotoJob(t, store, "photo-ready", agentjob.Ready, 30*time.Minute)
	// Dep-blocked backlog: days old, deps not done — must NOT count.
	writeJobWithDeps(t, store, "dep-blocked", "", agentjob.Ready, 48*time.Hour, []string{"not-done-yet"})
	// Deps satisfied: the dependency is done, so the brain could run it.
	writeJob(t, store, "dep-done", "", agentjob.Done, 0)
	writeJobWithDeps(t, store, "ready-dep-ok", "", agentjob.Ready, 21*time.Minute, []string{"dep-done"})

	running, ready, err := localJobs(store, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("localJobs: %v", err)
	}
	if running != 1 {
		t.Fatalf("running = %d, want 1 (a running photo job is GPU work, not a brain round)", running)
	}
	if len(ready) != 2 {
		t.Fatalf("ready = %+v, want ready-1 and ready-dep-ok (dep-blocked excluded)", ready)
	}
	byID := map[string]resources.ReadyJob{}
	for _, r := range ready {
		byID[r.ID] = r
	}
	if _, ok := byID["ready-1"]; !ok {
		t.Fatalf("ready-1 missing from %+v", ready)
	}
	if _, ok := byID["ready-dep-ok"]; !ok {
		t.Fatalf("ready-dep-ok missing from %+v", ready)
	}
	if _, ok := byID["dep-blocked"]; ok {
		t.Fatalf("dep-blocked must not count toward rule 4: %+v", ready)
	}
	if _, ok := byID["ready-remote"]; ok {
		t.Fatalf("remote driver must not count: %+v", ready)
	}
	waited := time.Since(byID["ready-1"].ReadySince)
	if waited < 20*time.Minute || waited > 25*time.Minute {
		t.Fatalf("ready-1 waited %s, want ~21m", waited)
	}
}

// TestStateIncludesWindow: GET /state keeps the broker's top-level
// keys (devices/leases/queued — capworker parses them) and adds the
// window as an extra field.
func TestStateIncludesWindow(t *testing.T) {
	svc, _, _ := newTestService(t)
	swap := &fakeSwap{}
	w := &world{depth: map[string]int{queue.CapQueueName("image.generate"): 1}}
	pub := &fakePub{}
	svc.window = newTestWindowController(t, swap, w, pub)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", svc.handleState)

	code, st := doWith(t, mux, "GET", "/state", "")
	if code != 200 {
		t.Fatalf("state: %d", code)
	}
	for _, k := range []string{"devices", "leases", "queued", "window"} {
		if _, ok := st[k]; !ok {
			t.Fatalf("state missing top-level key %q: %v", k, st)
		}
	}
	winfo := st["window"].(map[string]any)
	if winfo["open"] != false {
		t.Fatalf("window before any tick = %v, want open=false", winfo["open"])
	}
}

// TestStateCapDepths: the window field of GET /state carries the
// per-capability depth snapshot (EVB-30, the Machine view's data
// source): ready plus unacked, for every snapshotted capability — a
// zero is present, so the dashboard can tell "empty" from "unreached".
func TestStateCapDepths(t *testing.T) {
	svc, _, _ := newTestService(t)
	swap := &fakeSwap{}
	w := &world{
		depth:   map[string]int{queue.CapQueueName("image.generate"): 2},
		unacked: map[string]int{queue.CapQueueName("llm.small"): 1},
	}
	wc := newTestWindowController(t, swap, w, &fakePub{})
	wc.tick(context.Background())
	svc.window = wc
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", svc.handleState)

	code, st := doWith(t, mux, "GET", "/state", "")
	if code != 200 {
		t.Fatalf("state: %d", code)
	}
	winfo := st["window"].(map[string]any)
	depths, ok := winfo["cap_depths"].(map[string]any)
	if !ok {
		t.Fatalf("window.cap_depths missing: %v", winfo)
	}
	if got := depths["image.generate"]; got != float64(2) {
		t.Fatalf("image.generate depth = %v, want 2", got)
	}
	if got := depths["llm.small"]; got != float64(1) {
		t.Fatalf("llm.small depth = %v, want 1 (unacked counts as work)", got)
	}
	if got := depths["audio.transcribe"]; got != float64(0) {
		t.Fatalf("audio.transcribe depth = %v, want 0 (present, empty)", got)
	}
}

// TestAcquireForVoiceEngine: the call's engine reaches jarvis-swap as
// --voice-engine (the LiveKit page asks for "brain" so engine-voice, not
// Moshi, serves its agent); AcquireForVoice passes none (the default).
func TestAcquireForVoiceEngine(t *testing.T) {
	ctx := context.Background()

	swap := &fakeSwap{}
	wc := newTestWindowController(t, swap, &world{}, &fakePub{})
	if err := wc.AcquireForVoiceEngine(ctx, "livekit call", "nathan", 0, "brain"); err != nil {
		t.Fatalf("AcquireForVoiceEngine: %v", err)
	}
	if swap.lastOpenVoiceEngine != "brain" {
		t.Fatalf("engine = %q, want brain", swap.lastOpenVoiceEngine)
	}

	swap2 := &fakeSwap{}
	wc2 := newTestWindowController(t, swap2, &world{}, &fakePub{})
	if err := wc2.AcquireForVoice(ctx, "voice call session", "nathan", 0); err != nil {
		t.Fatalf("AcquireForVoice: %v", err)
	}
	if swap2.lastOpenVoiceEngine != "" {
		t.Fatalf("engine = %q, want empty (jarvis-swap default)", swap2.lastOpenVoiceEngine)
	}
}

func TestVoiceOutArgs(t *testing.T) {
	got := strings.Join(voiceOutArgs("call", "brain", 90*time.Minute), " ")
	if want := "out --voice --reason call --maintain 90m --voice-engine brain --force"; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	got = strings.Join(voiceOutArgs("call", "", 90*time.Minute), " ")
	if want := "out --voice --reason call --maintain 90m --force"; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}
