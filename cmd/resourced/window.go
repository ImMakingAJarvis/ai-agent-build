// The swap-window controller (plan §3.6, rules 3–4; task EVB-27). The
// policy itself is pure and lives in internal/resources (DecideWindow);
// this file collects the facts it decides on and acts on the decision:
//
//   - the capability queue depths — the AMQP ready count plus the
//     management API's unacked count (a capworker holds its message
//     unacked from pickup until the Result is confirmed, so ready
//     alone would call a draining window "empty" mid-job);
//   - the local (brain) jobs from the agent job store — a running one
//     is a working brain (rule 3), a ready one with its wait is the
//     close condition (rule 4);
//   - the swap state jarvis-swap keeps in its window state file.
//
// The window is opened and closed through jarvis-swap (the SwapRunner):
// everything docker/nvidia-smi/watchdog-shaped stays in that one script.
// The controller ticks on its own goroutine so a swap (minutes of model
// load both ways) never blocks the ledger's refresh loop.
//
// Photo work is no special case here: image.generate is just another
// catalog capability whose gpu placement has needs_brain_out, so its
// queue is drained like any other (the old agent-run photo bracket is
// gone — EVB-27).
//
// Invariant 1 holds by construction: the controller only ever runs in
// resourced, which ticks between rounds — a running local job (rule 3)
// is read from the same job store agent-run writes, and the round guard
// inside jarvis-swap is the second line if the two ever disagree.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/catalog"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// ---------------- the swap runner ----------------

// SwapRunner opens and closes the brain swap window. The production
// implementation shells out to jarvis-swap (it owns docker, nvidia-smi
// and the watchdog maintenance window); tests use a fake.
type SwapRunner interface {
	// Open runs `jarvis-swap out --for <caps> --reason <r> --force`
	// and blocks until the window is fully open (brain stopped, art
	// loaded). It never bypasses a running round — the guard is inside
	// jarvis-swap (invariant 1).
	Open(ctx context.Context, forCaps []string, reason string) error
	// OpenGame runs `jarvis-swap out --game --reason <r> --force`: the
	// brain goes out for a Steam game (its VRAM is the game's) and no
	// photo service loads. Same round guard, same state file (the
	// marker carries for:["game"]).
	OpenGame(ctx context.Context, reason string) error
	// OpenVoice runs `jarvis-swap out --voice --reason <r> --maintain
	// <dur> --force`: the brain goes out for a voice call and the call
	// engine (the 27B in its own container, :11436) loads instead of the
	// photo services. Same round guard, same state file (the marker
	// carries for:["voice"]). maintain is the watchdog maintenance
	// window's length (vc-3: the call's duration + 30 min) — the failsafe
	// that re-arms the brain if the call wedges. It never converts a
	// window it does not own (jarvis-swap returns an error then); the
	// voice session degrades to the normal path. engine, when non-empty,
	// is passed as --voice-engine (moshi | voicechat | brain): which call
	// engine the window starts; empty = jarvis-swap's own default
	// (VOICE_CALL_ENGINE, else moshi).
	OpenVoice(ctx context.Context, reason, engine string, maintain time.Duration) error
	// OpenPlanning runs `jarvis-swap out --planning --reason <r> --maintain
	// <dur> --force`: the brain goes out and the planner engine's container
	// starts. It returns before that engine has loaded its model.
	OpenPlanning(ctx context.Context, reason string, maintain time.Duration) error
	// Close runs `jarvis-swap in --reason <r>` and blocks until the
	// brain is back (started, healthy, real completion check).
	Close(ctx context.Context, reason string) error
	// State reports the window marker jarvis-swap keeps while the
	// window is open (absent file = closed).
	State() (open bool, forCaps []string, openedAt time.Time, err error)
}

// shellSwapRunner is the production SwapRunner: jarvis-swap on the host.
// resourced runs as a host systemd service for exactly this reason (the
// old compose container could not reach the host's docker).
type shellSwapRunner struct {
	cmd       string
	statePath string
	timeout   time.Duration
	log       *slog.Logger
}

func newShellSwapRunner(cmd, statePath string, timeout time.Duration, log *slog.Logger) *shellSwapRunner {
	if cmd == "" {
		cmd = "jarvis-swap"
	}
	if statePath == "" {
		home, _ := os.UserHomeDir()
		statePath = filepath.Join(home, ".local", "state", "jarvis", "swap-window.json")
	}
	if timeout <= 0 {
		timeout = 30 * time.Minute // jarvis-swap's own steps are far shorter; this only catches a hang
	}
	return &shellSwapRunner{cmd: cmd, statePath: statePath, timeout: timeout, log: log}
}

func (r *shellSwapRunner) Open(ctx context.Context, forCaps []string, reason string) error {
	return r.run(ctx, []string{"out", "--for", strings.Join(forCaps, ","), "--reason", reason, "--force"}...)
}

func (r *shellSwapRunner) OpenGame(ctx context.Context, reason string) error {
	return r.run(ctx, "out", "--game", "--reason", reason, "--force")
}

func (r *shellSwapRunner) OpenVoice(ctx context.Context, reason, engine string, maintain time.Duration) error {
	return r.run(ctx, voiceOutArgs(reason, engine, maintain)...)
}

func (r *shellSwapRunner) OpenPlanning(ctx context.Context, reason string, maintain time.Duration) error {
	return r.run(ctx, "out", "--planning", "--reason", reason, "--maintain", formatMaintain(maintain), "--force")
}

// voiceOutArgs is the jarvis-swap argv for a voice window; --voice-engine
// only when the call named one.
func voiceOutArgs(reason, engine string, maintain time.Duration) []string {
	args := []string{"out", "--voice", "--reason", reason, "--maintain", formatMaintain(maintain)}
	if engine != "" {
		args = append(args, "--voice-engine", engine)
	}
	return append(args, "--force")
}

// voiceEngines are the call engines a voice window may name (the voice
// service's CALL_ENGINES); "brain" makes jarvis-swap start engine-voice.
var voiceEngines = map[string]bool{"moshi": true, "voicechat": true, "brain": true}

// formatMaintain renders a duration the way jarvis-watchdog's parse_dur
// reads it (<n>m / <n>s / <n>h / plain seconds). The voice call's
// maintain window is always a whole number of minutes; anything else
// falls back to seconds, which parse_dur also accepts.
func formatMaintain(d time.Duration) string {
	if d > 0 && d%(time.Minute) == 0 {
		return fmt.Sprintf("%dm", int64(d/time.Minute))
	}
	return fmt.Sprintf("%ds", int64(d.Seconds()))
}

func (r *shellSwapRunner) Close(ctx context.Context, reason string) error {
	return r.run(ctx, "in", "--reason", reason)
}

func (r *shellSwapRunner) run(ctx context.Context, args ...string) error {
	cctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	c := exec.CommandContext(cctx, r.cmd, args...)
	var buf bytes.Buffer
	c.Stdout = &buf
	c.Stderr = &buf
	err := c.Run()
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("timed out after %s", r.timeout)
	}
	out := tail(buf.String())
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			// Killed mid-way (a resourced stop/restart signals the whole
			// unit cgroup): the swap journal must survive for recovery.
			err = fmt.Errorf("%w: %v", errSwapKilled, err)
		}
	}
	if err != nil {
		// The journal gets the tail of jarvis-swap's own output so a
		// failed swap is diagnosable without tailing its log file.
		return fmt.Errorf("%s %s: %w (%s)", r.cmd, strings.Join(args, " "), err, out)
	}
	r.log.Info("window: jarvis-swap finished", "cmd", r.cmd, "args", strings.Join(args, " "), "output", out)
	return nil
}

// State reads the window state file ({"for":[...],"reason","opened_at"}).
// A marker without a parseable opened_at still reports open=true —
// DecideWindow closes that as stale, so a hand-written or truncated file
// self-heals instead of stranding the controller.
func (r *shellSwapRunner) State() (bool, []string, time.Time, error) {
	b, err := os.ReadFile(r.statePath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil, time.Time{}, nil
	}
	if err != nil {
		return false, nil, time.Time{}, err
	}
	var st struct {
		For      []string `json:"for"`
		Reason   string   `json:"reason"`
		OpenedAt string   `json:"opened_at"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return false, nil, time.Time{}, fmt.Errorf("parse %s: %w", r.statePath, err)
	}
	t, perr := time.Parse(time.RFC3339, st.OpenedAt)
	if perr != nil {
		return true, st.For, time.Time{}, nil
	}
	return true, st.For, t, nil
}

// httpBrainUp probes the brain engine's keyless /health (BRAIN_URL base,
// default http://127.0.0.1:11434): 200 = the engine is up and ready. The
// bare base path is NOT a health check — llama.cpp answers 415 to a bare
// GET and the Strata brain guards unknown paths with its 401 — so the
// probe would always read "brain down". The game window's steady-state
// check uses it to tell "brain out as intended" from "brain came back
// under a long game" without parsing docker.
func httpBrainUp(ctx context.Context) bool {
	base := os.Getenv("BRAIN_URL")
	if base == "" {
		base = "http://127.0.0.1:11434"
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 400
}

// tail keeps the last few hundred characters of a command's output.
func tail(s string) string {
	if len(s) > 300 {
		s = "…" + s[len(s)-300:]
	}
	return strings.TrimSpace(s)
}

// ---------------- the facts ----------------

// mgmtClient reads per-queue counts from the RabbitMQ management API
// (port 15672). The AMQP ready count (queue.Conn.QueueDepth) misses the
// in-flight messages a capworker holds unacked until its Result is
// confirmed — the unacked count lives only in the management API.
type mgmtClient struct {
	base   string
	user   *url.Userinfo
	client *http.Client
}

// mgmtBase derives the management API base from the amqp URL: same host
// and credentials, the management listener on port 15672.
func mgmtBase(amqpURL string) (string, *url.Userinfo, error) {
	u, err := url.Parse(amqpURL)
	if err != nil {
		return "", nil, fmt.Errorf("parse %q: %w", amqpURL, err)
	}
	if u.Hostname() == "" {
		return "", nil, fmt.Errorf("no host in %q", amqpURL)
	}
	user := u.User
	u.Scheme = "http"
	u.Host = net.JoinHostPort(u.Hostname(), "15672")
	u.User = nil // the client carries the credentials (SetBasicAuth)
	u.Path = ""
	u.RawQuery = ""
	return u.String(), user, nil
}

// unacked returns each queue's unacked count (queue name → count).
func (m *mgmtClient) unacked(ctx context.Context, vhost string) (map[string]int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		m.base+"/api/queues/"+url.PathEscape(vhost), nil)
	if err != nil {
		return nil, err
	}
	if m.user != nil {
		pass, _ := m.user.Password()
		req.SetBasicAuth(m.user.Username(), pass)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("management API: %s", resp.Status)
	}
	var qs []struct {
		Name                   string `json:"name"`
		MessagesUnacknowledged int    `json:"messages_unacknowledged"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&qs); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(qs))
	for _, q := range qs {
		out[q.Name] = q.MessagesUnacknowledged
	}
	return out, nil
}

// localDriver reports whether a job's driver is the local (brain) one.
// The default is local: driver "" means "no other driver was chosen".
func localDriver(d string) bool { return d == "" || d == "local" }

// localJobs counts the local (brain) jobs the policy needs: the running
// ones (rule 3 — a working brain is never evicted) and the ready ones
// with their ready times (rule 4's close condition). The ready time is
// the state file's mtime — the store rewrites state.json on every
// status transition, so for a ready job it is when it became ready.
// A ready job without a state file is skipped (not counted): guessing
// its wait early could close a window it should not close.
//
// Rule 4 counts only ready jobs the brain could ACTUALLY run — the same
// deps gate as Next (DepsMet). The store fills with dep-blocked backlog
// jobs (dozens, days old); counting their wait would close every window
// on the first tick after it opens (oldest ready state.json >> 20 m),
// before the GPU work that triggered it has even started. A dep-blocked
// job is not served by the brain coming back — its wait is on its
// dependencies, not on the window.
//
// Photo-tagged jobs are NOT brain jobs even though they run with a local
// driver: the executor is code (jarvis-photo) that publishes the
// image.generate request and blocks for the Result — the work the window
// exists for. Counting a running photo job as a working brain would
// deadlock the window (the job waits for the Result; the Result waits
// for the window), and counting a ready photo job's wait as a brain wait
// would close the window the photo work needs. Their load is already
// visible in the cap.image.generate depth.
func localJobs(store *agentjob.Store, log *slog.Logger) (int, []resources.ReadyJob, error) {
	all, err := store.List()
	if err != nil {
		return 0, nil, err
	}
	status := make(map[string]string, len(all))
	for _, j := range all {
		status[j.ID] = j.Status
	}
	running := 0
	var ready []resources.ReadyJob
	for _, j := range all {
		if !localDriver(j.Driver) || j.HasTag(agentjob.TagPhoto) {
			continue
		}
		switch j.Status {
		case agentjob.Running:
			running++
		case agentjob.Ready:
			if !agentjob.DepsMet(j, status) {
				continue // dep-blocked: not a brain wait
			}
			fi, err := os.Stat(filepath.Join(store.JobDir(j.ID), "state.json"))
			if err != nil {
				log.Warn("window: ready job has no state file — not counting its wait", "job", j.ID, "err", err)
				continue
			}
			ready = append(ready, resources.ReadyJob{ID: j.ID, ReadySince: fi.ModTime()})
		}
	}
	return running, ready, nil
}

// brainOutCaps lists, sorted, the capabilities whose gpu placement needs
// the brain out of the 4090 (the catalog's needs_brain_out) — the queues
// the window opens for and drains. Photo work is among them (the
// image.generate gpu placement), exactly like any other GPU capability.
func brainOutCaps(cat *catalog.File) []string {
	seen := map[string]bool{}
	var out []string
	for name, c := range cat.Capabilities {
		w := c.WorkerAt("gpu")
		if w != nil && w.NeedsBrainOut && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// ---------------- the controller ----------------

// windowInfo is the "window" field of GET /state: the last known shape
// of the window and the last decision's reason (why it holds, or why it
// just closed). CapDepths is the per-capability queue depth snapshot
// (EVB-30, the dashboard's Machine view): ready count plus unacked, per
// catalog capability name — the AMQP side of "what is waiting for the
// machine".
type windowInfo struct {
	Open      bool           `json:"open"`
	For       []string       `json:"for,omitempty"`
	OpenedAt  time.Time      `json:"opened_at,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	LastTick  time.Time      `json:"last_tick,omitempty"`
	CapDepths map[string]int `json:"cap_depths,omitempty"`
	// BrainBackAt is when the last closeWindow brought the brain back
	// (M6.3b); zero = unknown, no min_residency hold.
	BrainBackAt time.Time `json:"brain_back_at,omitempty"`
	// VoiceUntil is the current voice call's time limit (vc-3): the
	// deadline at which the 30 s tick releases the window ("call time
	// limit reached"). Zero = no deadline-carrying call (window closed,
	// or a resourced restart dropped the in-memory value — the watchdog
	// maintain then bounds the window).
	VoiceUntil time.Time `json:"voice_until,omitempty"`
	// Owner tracks who opened the window (multi-user Jarvis).
	Owner string `json:"owner,omitempty"`
}

// windowController owns one window's lifecycle: it ticks on its own
// schedule, collects the facts, asks DecideWindow and acts through the
// SwapRunner. The policy stays in internal/resources; everything here
// is collection and side effects.
type windowController struct {
	cfg       resources.WindowConfig
	swap      SwapRunner
	caps      []string // the watched (brain-out) capability names, for the decision
	depthCaps []string // every catalog capability — the /state depth snapshot

	depth   func(ctx context.Context, queueName string) (int, error)     // AMQP ready count
	unacked func(ctx context.Context) (map[string]int, error)            // mgmt, queue name → count
	jobs    func(ctx context.Context) (int, []resources.ReadyJob, error) // running, ready local
	revoke  func(caps []string) []resources.Lease                        // GPU-lease revocation (nil = none)
	// The voice window's GPU lease (ELR-138): set when the window
	// opens, cleared when it closes. Nil = none (tests without a ledger).
	setVoiceLease   func(vramMB int64, owner string) (resources.Lease, bool)
	clearVoiceLease func() (resources.Lease, bool)
	pub             Publisher
	log             *slog.Logger

	openGauge   prometheus.Gauge       // resourced_window_open
	ageGauge    prometheus.Gauge       // resourced_window_age_seconds
	opensTotal  *prometheus.CounterVec // resourced_window_opens_total{trigger}
	closesTotal *prometheus.CounterVec // resourced_window_closes_total{reason}

	swapMu sync.Mutex // serializes every jarvis-swap operation (see openWindow/closeWindow); take it with lockSwap
	// swapHeld is true while a swap section holds swapMu (lockSwap) —
	// GET /state's swap.busy, which jarvis-deploy-apply waits on.
	swapHeld atomic.Bool
	mu       sync.Mutex
	last     windowInfo
	// brainBackAt (M6.3b): when the last closeWindow brought the brain
	// back, under mu with last. In memory only — a resourced restart
	// drops it, and a lost min_residency hold is the safe direction.
	brainBackAt time.Time

	brainUp func(ctx context.Context) bool // the game window's steady-state probe (httpBrainUp)

	// Tenant preemption (vc-4). All four hooks are nil when the piece is
	// not wired (tests, or a resourced without the job store / voice
	// service): preemption then falls back to "fail the open", which is
	// what resourced did before this card.
	localRounds  func() []string                                        // driver-local rounds in flight (nil = unknown)
	requestYield func(rounds []string, reason string) error             // ask a round to yield
	endCall      func(ctx context.Context, reason, notice string) error // goodbye handoff to the voice service
	signalDir    string                                                 // agent-run's restart-signal dir (JARVIS_CONF)
	voiceURL     string                                                 // the voice service's base URL

	// Cross-user preemption (mu-8). userPreempt(from, to) reports whether
	// the user starting a game may take the GPU from the user owning an
	// open call; nil = the pre-mu-8 behavior (a game always preempts).
	// userDisplay renders an owner id for the goodbye notice; nil = the
	// id itself.
	userPreempt func(from, to string) bool
	userDisplay func(id string) string

	yieldTries   int           // restart-signal asks before giving up on a round
	yieldWait    time.Duration // how long between an ask and the retry
	callEndGrace time.Duration // how long a game waits for a call to hang up
	callEndPoll  time.Duration // poll interval while waiting

	// The voice call's time limit (vc-3, docs/voice-call.md): voiceSince
	// is when the current call's window opened and voiceUntil when its
	// limit expires (per-call minutes, default 60, clamped 5..240;
	// extendable up to 240 total from the call start). Under mu. In
	// memory only — a resourced restart drops them and the watchdog
	// maintain window (armed at open with duration + 30) stays the
	// failsafe; the tick then holds the window for that deadline instead.
	voiceSince time.Time
	voiceUntil time.Time

	// planningUntil is the open planning window's time limit (planning.go).
	// Under mu; a restart drops it and the watchdog deadline remains.
	planningUntil time.Time

	// now is the controller's clock (tests substitute a fixed one).
	now func() time.Time

	// rearmMaintain re-arms the watchdog maintenance window — used when a
	// call is extended, so the failsafe tracks the new total duration
	// + 30 (the open path arms it through jarvis-swap's --maintain).
	// Nil = skip (no watchdog in tests).
	rearmMaintain func(reason string, d time.Duration) error
}

// The voice call's duration bounds (vc-3): the call length is set per
// call (POST /window/voice {"minutes": N}), defaults to 60 when missing
// and is clamped to 5..240; extends (POST /window/voice/extend) add to
// it with the total capped at 240 min from the call start. The watchdog
// maintenance window is always the call's duration + voiceMaintainPadMin
// (the plan: "the maintain is always duration + 30").
const (
	voiceDefaultMinutes = 60
	voiceMinMinutes     = 5
	voiceMaxMinutes     = 240
	voiceMaintainPadMin = 30
)

// clampVoiceMinutes normalizes a requested call length: missing or
// non-positive → the default (60), then clamped to [5, 240].
func clampVoiceMinutes(m int) int {
	if m <= 0 {
		return voiceDefaultMinutes
	}
	if m < voiceMinMinutes {
		return voiceMinMinutes
	}
	if m > voiceMaxMinutes {
		return voiceMaxMinutes
	}
	return m
}

// voiceMaintain is the watchdog maintenance window's length for a call
// of the given clamped duration: duration + 30 min, so the failsafe can
// never fire before the call's own deadline.
func voiceMaintain(minutes int) time.Duration {
	return time.Duration(minutes+voiceMaintainPadMin) * time.Minute
}

func newWindowController(
	cfg resources.WindowConfig,
	swap SwapRunner,
	caps []string,
	depthCaps []string,
	depth func(ctx context.Context, queueName string) (int, error),
	unacked func(ctx context.Context) (map[string]int, error),
	jobs func(ctx context.Context) (int, []resources.ReadyJob, error),
	revoke func(caps []string) []resources.Lease,
	setVoiceLease func(vramMB int64, owner string) (resources.Lease, bool),
	clearVoiceLease func() (resources.Lease, bool),
	pub Publisher,
	reg *prometheus.Registry,
	log *slog.Logger,
) *windowController {
	wc := &windowController{
		cfg: cfg, swap: swap, caps: caps, depthCaps: depthCaps,
		depth: depth, unacked: unacked, jobs: jobs, revoke: revoke,
		setVoiceLease: setVoiceLease, clearVoiceLease: clearVoiceLease,
		pub: pub, log: log,
		openGauge: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "resourced_window_open",
			Help: "1 while the brain swap window is open.",
		}),
		ageGauge: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "resourced_window_age_seconds",
			Help: "Age of the open swap window in seconds (0 when closed).",
		}),
		opensTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "resourced_window_opens_total",
			Help: "Swap windows opened by the controller, by trigger.",
		}, []string{"trigger"}),
		closesTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "resourced_window_closes_total",
			Help: "Swap windows closed by the controller, by close class.",
		}, []string{"reason"}),
	}
	// vc-4 preemption defaults — the unit overrides them with
	// VOICE_PREEMPT_* (specs/resourced.md, Configuration).
	wc.yieldTries = 3
	wc.yieldWait = 5 * time.Second
	wc.callEndGrace = 10 * time.Second
	wc.callEndPoll = time.Second
	wc.brainUp = httpBrainUp
	wc.now = time.Now
	reg.MustRegister(wc.openGauge, wc.ageGauge, wc.opensTotal, wc.closesTotal)
	return wc
}

// tick runs one controller pass: collect the facts, decide, act. A
// failed fact-collection holds the tick (the last known state stands);
// a failed swap is retried on the next tick.
func (wc *windowController) tick(ctx context.Context) {
	open, forCaps, openedAt, err := wc.swap.State()
	if err != nil {
		wc.log.Warn("window: cannot read the swap state — holding the tick", "err", err)
		return
	}
	// A game-owned window (for:["game"]) belongs to the stream
	// controller: it opened it (AcquireForGame) and closes it
	// (ReleaseFromGame) when the game ends. A voice-owned window
	// (for:["voice"]) belongs to the voice service: it opened it
	// (AcquireForVoice) and closes it (ReleaseFromVoice) when the call
	// ends. The queue/brain-wait policy must not run against either — a
	// drained or max decision would close the window under a running
	// game or a live call (the watchdog-maintenance deadline re-armed at
	// open is the failsafe for a wedged tenant).
	if open && (forContainsGame(forCaps) || forContainsVoice(forCaps)) {
		wc.mu.Lock()
		voiceUntil := wc.voiceUntil
		wc.mu.Unlock()
		// The voice call's time limit (vc-3): past the deadline the
		// window is released ("call time limit reached") — the failsafe
		// that keeps a wedged or forgotten call from stranding the brain
		// past its length. A voice window WITHOUT a deadline (voiceUntil
		// zero — a resourced restart dropped the in-memory value) is held
		// for the watchdog maintain window, armed at open with duration+30.
		if forContainsVoice(forCaps) && !voiceUntil.IsZero() && wc.now().After(voiceUntil) {
			wc.log.Info("window: voice call time limit reached — releasing the window", "until", voiceUntil)
			if err := wc.ReleaseFromVoice(ctx, "call time limit reached"); err != nil {
				wc.log.Warn("window: voice release failed — retrying next tick", "err", err)
			}
			return
		}
		now := wc.now().UTC()
		tenant := "the active game (the stream controller owns it)"
		if forContainsVoice(forCaps) {
			tenant = "the active voice call (the voice service owns it)"
		}
		wc.mu.Lock()
		wc.last = windowInfo{Open: true, For: forCaps, OpenedAt: openedAt,
			Reason: "held for " + tenant, LastTick: now, VoiceUntil: voiceUntil}
		wc.mu.Unlock()
		wc.openGauge.Set(1)
		if !openedAt.IsZero() {
			wc.ageGauge.Set(time.Since(openedAt).Seconds())
		}
		return
	}
	// A benchmark window (for:["gpu-bench"]) belongs to jarvis-benchrun,
	// which queues nothing on cap.*: without this the drained rule would
	// bring the brain back after MIN_WINDOW, mid-benchmark. It is held
	// only while the runner's marker is fresh — a dead runner's window
	// falls through to the normal policy and closes.
	if open && slices.Contains(forCaps, benchWindowTag) && wc.benchAlive() {
		wc.mu.Lock()
		wc.last = windowInfo{Open: true, For: forCaps, OpenedAt: openedAt,
			Reason: "held for the running benchmark (jarvis-benchrun owns it)", LastTick: wc.now().UTC()}
		wc.mu.Unlock()
		wc.openGauge.Set(1)
		return
	}
	if open && slices.Contains(forCaps, planningWindowTag) {
		wc.tickPlanning(ctx, forCaps, openedAt)
		return
	}
	// The depth snapshot covers every catalog capability (EVB-30: the
	// dashboard's per-capability depth comes from here, not from a
	// second management-API call); the decision's watched set is the
	// brain-out subset of it, so each queue is read once per tick.
	snap := make(map[string]int, len(wc.depthCaps))
	for _, cap := range wc.depthCaps {
		name := queue.CapQueueName(cap)
		n, err := wc.depth(ctx, name)
		if err != nil {
			wc.log.Warn("window: queue depth failed — holding the tick", "queue", name, "err", err)
			return
		}
		snap[cap] = n
	}
	uaKnown := true
	if ua, err := wc.unacked(ctx); err != nil {
		uaKnown = false
		// Without the unacked counts the drained check cannot tell
		// "empty" from "one delivery in flight", so this tick refuses
		// to close on a drained decision (below). The window then
		// closes at max_window or on the brain wait, whichever first —
		// both safe. In practice the management API and AMQP are the
		// same process, so this path is rare.
		wc.log.Warn("window: management API unreachable — no drained close this tick", "err", err)
	} else {
		for cap := range snap {
			snap[cap] += ua[queue.CapQueueName(cap)]
		}
	}
	depth := make(map[string]int, len(wc.caps))
	for _, cap := range wc.caps {
		depth[cap] = snap[cap]
	}
	running, ready, err := wc.jobs(ctx)
	if err != nil {
		wc.log.Warn("window: job store failed — holding the tick", "err", err)
		return
	}

	wc.mu.Lock()
	brainBackAt := wc.brainBackAt // M6.3b: the min_residency hold is measured from it
	wc.mu.Unlock()
	d := resources.DecideWindow(wc.cfg, resources.WindowInput{
		WindowOpen:   open,
		OpenedAt:     openedAt,
		Now:          time.Now(),
		CapDepth:     depth,
		RunningLocal: running,
		ReadyLocal:   ready,
		BrainBackAt:  brainBackAt,
		BrainUp:      open && wc.brainUp(ctx),
		SwapBusy:     wc.SwapStatus().Busy,
	})
	// A drained close with the unacked counts unknown is a guess: the
	// ready count says zero but a delivery may still be in flight.
	// Hold — the window closes at max_window or on the brain wait,
	// both of which are safe closes.
	if !uaKnown && d.Action == resources.WindowClose && strings.HasPrefix(d.Reason, "drained") {
		d = resources.WindowDecision{
			Action: resources.WindowHold,
			Reason: d.Reason + " (in-flight unknown: management API down)",
		}
	}
	now := time.Now().UTC()
	wc.mu.Lock()
	wc.last = windowInfo{Open: open, For: forCaps, OpenedAt: openedAt, Reason: d.Reason, LastTick: now, CapDepths: snap}
	wc.mu.Unlock()
	wc.openGauge.Set(boolFloat(open))
	if open && !openedAt.IsZero() {
		wc.ageGauge.Set(time.Since(openedAt).Seconds())
	} else {
		wc.ageGauge.Set(0)
	}
	switch d.Action {
	case resources.WindowOpen:
		wc.log.Info("window: opening", "for", d.For, "reason", d.Reason)
		if err := wc.openWindow(ctx, d.For, d.Reason, "queued"); err != nil {
			wc.log.Error("window: open failed — retrying next tick", "err", err)
			return
		}
	case resources.WindowClose:
		wc.log.Info("window: closing", "reason", d.Reason)
		if err := wc.closeWindow(ctx, d.Reason, closeClass(d.Reason)); err != nil {
			wc.log.Error("window: close failed — retrying next tick", "err", err)
			return
		}
	}
}

// openWindow runs one `jarvis-swap out` and records it (metric +
// window.opened event). Every swap operation goes through swapMu so the
// game watchdog's open/close (AcquireForGame/ReleaseFromGame) and a
// tick's open/close can never run jarvis-swap concurrently — a double
// `in` would race the brain's health check.
func (wc *windowController) openWindow(ctx context.Context, forCaps []string, reason, trigger string) error {
	defer wc.lockSwap()()
	if err := wc.swap.Open(ctx, forCaps, reason); err != nil {
		return err
	}
	wc.opensTotal.WithLabelValues(trigger).Inc()
	wc.publish(ctx, queue.WindowEvent("opened", map[string]any{"for": forCaps, "reason": reason}))
	return nil
}

// closeWindow runs one `jarvis-swap in` and records it. It re-checks the
// window state under swapMu: when another path closed the window first
// (the game watchdog racing a drained tick), the goal is already met and
// the call is a no-op — a second `jarvis-swap in` against a running
// brain is what the mutex exists to prevent.
func (wc *windowController) closeWindow(ctx context.Context, reason, cls string) error {
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if !open {
		wc.log.Info("window: already closed (another path won the race) — skipping", "reason", reason)
		return nil
	}
	// Revoke the window's capability leases BEFORE the brain comes home
	// (EVB-30): a worker holding a stale lease would consume the next
	// message the instant the queue delivers it — with the art service
	// already stopped by the close — and burn its attempts (the Phase 4
	// gate: the image worker pulled the new window's trigger message
	// across the close and dead-lettered it, so the new window never
	// saw its work). Revoke first so nothing is consumed while the brain
	// loads; the workers re-ask on their own poll tick (queued while the
	// brain is home, granted in the next window). The brain's standing
	// lease and the needs-brain-out=false capabilities (llm.small) keep
	// theirs while they fit beside it; once the brain is back and they do
	// not, GET /state marks them reclaim and the workers yield when idle.
	// If the close then fails, the window is still open and the
	// re-asks are granted again — the revocation self-heals.
	if wc.revoke != nil {
		for _, lease := range wc.revoke(wc.caps) {
			wc.publish(ctx, queue.LeaseEvent("released", map[string]any{
				"lease":  lease,
				"reason": "swap window closing: " + reason,
			}))
		}
	}
	// A voice window closed through this generic path (the tick
	// policy's drained/idle/max close, ELR-139) drops its GPU lease
	// with the window — the 4090 declaration goes when the tenant does.
	// The call's deadline goes with it too (vc-3): a late ExtendVoice
	// must not find a deadline for a window that is already closing.
	if forContainsVoice(forCaps) {
		wc.dropVoiceLease(ctx, "swap window closing: "+reason)
		wc.mu.Lock()
		wc.voiceSince = time.Time{}
		wc.voiceUntil = time.Time{}
		wc.mu.Unlock()
	}
	if err := wc.swap.Close(ctx, reason); err != nil {
		return err // the brain is not back — brainBackAt stays as it was
	}
	wc.closesTotal.WithLabelValues(cls).Inc()
	wc.publish(ctx, queue.WindowEvent("closed", map[string]any{"for": forCaps, "reason": reason}))
	// M6.3b: the brain is back — record when it came back, so the
	// min_residency hold keeps the next capability window from opening
	// on top of a fresh model load.
	now := time.Now()
	wc.mu.Lock()
	wc.brainBackAt = now
	wc.last = windowInfo{BrainBackAt: now, Reason: "closed: " + reason, LastTick: now.UTC()}
	wc.mu.Unlock()
	return nil
}

// ---------------- tenant priority (cards vc-4, pf-8) ----------------

// The 4090 has tenants and they are not equal (Nathan, 2026-12-12):
//
//	game  >  voice call  >  photo  >  capability  >  local agent round  >  chat
//
// A lower rank wins. A senior tenant preempting a junior one takes its
// lease, its window and — for a round — its turn at the brain. Since
// pf-8 the order is not a constant: it is the dashboard's GPU priority
// list (settings.GPUPriority, the drag-to-reorder list with a "locked"
// mark per tenant), read from the settings file and re-read when the
// file's mtime changes. A missing or invalid file falls back to the
// vc-4 default order (settings.Default(): game and voice locked) and
// says so in the log.
const (
	TenantGame       = "game"       // a Steam game: the VRAM is the game's
	TenantVoice      = "voice"      // a VoiceChat call in progress
	TenantPhoto      = "photo"      // a photo / capability swap window
	TenantCapability = "capability" // a capability worker's window
	TenantRound      = "round"      // a local agent round holding the brain
	TenantChat       = "chat"       // a chat turn on the brain
)

// gpuPriority is the configured tenant order, refreshed when the
// settings file changes. The zero value is unusable; build one with
// newGPUPriority. All access goes through the mutex — rank lookups
// happen on the tick and on request paths.
type gpuPriority struct {
	mu          sync.Mutex
	path        string // the settings file ("" = never reload: default order)
	log         *slog.Logger
	mtime       time.Time            // the file's mtime at the last load
	size        int64                // the file's size at the last load
	loaded      bool                 // a valid file load backs the current order
	order       []settings.GPUTenant // the active order (validated)
	fallbackFor string               // reason of the current fallback ("" = on the file)
}

// newGPUPriority builds the policy over the settings file at path. An
// empty path pins the vc-4 default order (no file to watch).
func newGPUPriority(path string, log *slog.Logger) *gpuPriority {
	if log == nil {
		log = slog.Default()
	}
	return &gpuPriority{path: path, log: log, order: defaultGPUPriority()}
}

// defaultGPUPriority is the vc-4 default order: the settings package's
// default (game and voice locked), which keeps vc-4's relative order
// game > voice > photo/capability > round and adds chat below.
func defaultGPUPriority() []settings.GPUTenant {
	return settings.Default().GPUPriority
}

// refresh reloads the settings file when its mtime or size changed
// since the last load; the caller holds mu. A missing or invalid file
// falls back to the default order and logs the transition (once per
// reason, not per lookup); a file that becomes valid again is logged
// too.
func (p *gpuPriority) refresh() {
	if p.path == "" {
		return
	}
	st, err := os.Stat(p.path)
	if err != nil {
		p.useFallback("settings file unreadable: " + err.Error())
		return
	}
	if p.loaded && st.ModTime().Equal(p.mtime) && st.Size() == p.size {
		return // unchanged since the last load
	}
	p.mtime, p.size = st.ModTime(), st.Size()
	s, err := settings.Load(p.path)
	if err != nil {
		p.useFallback(err.Error())
		return
	}
	order, err := validateGPUPriority(s.GPUPriority)
	if err != nil {
		p.useFallback(err.Error())
		return
	}
	p.order, p.loaded = order, true
	if p.fallbackFor != "" {
		p.log.Info("gpu priority: settings file valid again — back on the configured order", "path", p.path)
		p.fallbackFor = ""
	}
}

// useFallback switches to the default order and logs the reason once.
// The caller holds mu.
func (p *gpuPriority) useFallback(reason string) {
	p.order, p.loaded = defaultGPUPriority(), false
	if p.fallbackFor != reason {
		p.log.Warn("gpu priority: falling back to the vc-4 default order",
			"path", p.path, "reason", reason)
		p.fallbackFor = reason
	}
}

// validateGPUPriority checks the configured order: the six tenants once
// each, game first (the dashboard's settings page refuses anything else;
// a file that got here another way falls back to the default). Names are
// normalised (trimmed, lower-cased) into the returned copy.
func validateGPUPriority(list []settings.GPUTenant) ([]settings.GPUTenant, error) {
	if len(list) != len(settings.GPUTenants) {
		return nil, fmt.Errorf("gpu_priority wants the %d tenants once each, got %d rows",
			len(settings.GPUTenants), len(list))
	}
	out := make([]settings.GPUTenant, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, t := range list {
		name := strings.ToLower(strings.TrimSpace(t.Name))
		if name == "" {
			return nil, fmt.Errorf("gpu_priority has a row with an empty name")
		}
		known := false
		for _, g := range settings.GPUTenants {
			if name == g {
				known = true
				break
			}
		}
		if !known {
			return nil, fmt.Errorf("gpu_priority has an unknown tenant %q (want one of %v)", name, settings.GPUTenants)
		}
		if seen[name] {
			return nil, fmt.Errorf("gpu_priority lists %q twice", name)
		}
		seen[name] = true
		out = append(out, settings.GPUTenant{Name: name, Locked: t.Locked})
	}
	for _, g := range settings.GPUTenants {
		if !seen[g] {
			return nil, fmt.Errorf("gpu_priority is missing %q", g)
		}
	}
	if out[0].Name != TenantGame {
		return nil, fmt.Errorf("gpu_priority must keep game first (the game always owns the 4090); got %q", out[0].Name)
	}
	return out, nil
}

// gpuPri is the process-wide priority list; main points it at the
// dashboard's settings file (SETTINGS_FILE), tests replace it.
var gpuPri = newGPUPriority("", nil)

// setGPUPriority swaps the process-wide list (main wires it once at
// startup, before the server serves; tests swap and restore around a
// case). The old list is returned so a test can restore it. No mutex:
// the swap itself happens single-threaded — the per-policy mutex guards
// concurrent rank lookups inside it.
func setGPUPriority(p *gpuPriority) *gpuPriority {
	old := gpuPri
	gpuPri = p
	return old
}

// rank returns tenant's priority: lower wins. An unrecognised tenant
// ranks with the capability workers — the safe middle (vc-4): the
// lowest of the photo/capability ranks, so game and voice may preempt
// it and it never preempts them.
func (p *gpuPriority) rank(tenant string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh()
	name := strings.ToLower(strings.TrimSpace(tenant))
	for i, t := range p.order {
		if t.Name == name {
			return i
		}
	}
	best := len(p.order) - 1
	for _, n := range []string{TenantPhoto, TenantCapability} {
		for i, t := range p.order {
			if t.Name == n && i < best {
				best = i
			}
		}
	}
	return best
}

// locked reports whether the tenant is marked locked in the active
// order: a locked holder is never preempted by a lower-or-equal tenant
// (pf-8). An unrecognised tenant is never locked.
func (p *gpuPriority) locked(tenant string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh()
	name := strings.ToLower(strings.TrimSpace(tenant))
	for _, t := range p.order {
		if t.Name == name {
			return t.Locked
		}
	}
	return false
}

// tenantRank returns a tenant's priority in the active order (lower
// wins). It reads the dashboard's settings file and re-reads it when
// the file's mtime changes; the vc-4 default order stands when the file
// is missing or invalid (logged).
func tenantRank(tenant string) int { return gpuPri.rank(tenant) }

// tenantLocked reports whether the tenant is locked in the active order.
func tenantLocked(tenant string) bool { return gpuPri.locked(tenant) }

// windowTopTenant returns the highest-priority tenant an open window
// marker belongs to, and its rank. jarvis-swap writes one tenant per
// marker; the minimum over the entries is taken so a marker that ever
// lists two is judged by its most senior one. An empty marker ranks as
// the photo tier (the window's default tenant).
func windowTopTenant(forCaps []string) (string, int) {
	top, rank := TenantPhoto, gpuPri.rank(TenantPhoto)
	for _, f := range forCaps {
		if r := gpuPri.rank(f); r < rank {
			top, rank = strings.ToLower(strings.TrimSpace(f)), r
		}
	}
	return top, rank
}

// windowTenantRank ranks the tenant an open window marker belongs to.
func windowTenantRank(forCaps []string) int {
	_, rank := windowTopTenant(forCaps)
	return rank
}

// canPreemptWindow reports whether tenant `by` may take the window held
// for `holder` (pf-8):
//
//   - the holder's own tenant re-acquiring is not a preemption — it is
//     the stale-marker recovery path (a voice window with the brain
//     somehow up is cleared by the call that owns it);
//   - a strictly higher priority (lower rank) always wins, a LOCKED
//     holder included — the game is always first;
//   - an equal rank preempts an unlocked holder only;
//   - a locked holder is never preempted by a lower-or-equal tenant,
//     and a lower rank never preempts anyone.
func canPreemptWindow(holderCaps []string, by string) bool {
	challenger := strings.ToLower(strings.TrimSpace(by))
	for _, f := range holderCaps {
		if strings.ToLower(strings.TrimSpace(f)) == challenger {
			return true // the holder's own tenant: recovery, not preemption
		}
	}
	top, holderRank := windowTopTenant(holderCaps)
	switch r := gpuPri.rank(by); {
	case r < holderRank:
		return true // strictly higher: always, locked or not
	case r == holderRank:
		return !gpuPri.locked(top) // equal: only an unlocked holder yields
	default:
		return false // lower never preempts
	}
}

// AcquireForGame is the game watchdog's window path (plan §3.6 rule 2):
// a Steam game is running and the 4090's VRAM is the game's, so the
// brain goes OUT — jarvis-swap out --game stops the engine and marks
// the window for:["game"]; no photo service loads (the game wants the
// VRAM the art model would take). The steady state (window open for the
// game, brain down) is a no-op with no event, so the keepalive's
// periodic re-check stays quiet. An open photo window converts in
// place: the script stops the art service and rewrites the marker. The
// round guard inside jarvis-swap still holds (invariant 1) — the call
// fails while a round runs and the keepalive retries.
//
// owner is the game's owner (resolved at acquire time, mu-8). When a
// call is in progress, the cross-user gate (wc.userPreempt) decides: the
// game owner may take the GPU only when it carries can_preempt_gpu and
// its effective priority is strictly above the call owner's — equal or
// lower and the game waits (the window is NOT touched; the keepalive
// retries, FIFO). Same owner preempts as before (vc-4).
// ErrGamePreemptDenied is returned by AcquireForGame when the open call's
// owner may not be preempted by the game's owner (mu-8, docs/multi-user.md
// §5: equal or higher priority, or the game's owner lacks can_preempt_gpu).
// The window is left untouched — the game waits for the next keepalive.
var ErrGamePreemptDenied = errors.New("game preemption denied")

func (wc *windowController) AcquireForGame(ctx context.Context, reason, owner string) error {
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if open && forContainsGame(forCaps) && !wc.brainUp(ctx) {
		return nil // steady state: the game already has its VRAM
	}
	// vc-4: a game outranks a call (rank 0 over 1), so a call in progress
	// ends — and it says so first. The voice service gets the goodbye
	// handoff (it speaks "a game started, I have to hang up" and hangs
	// up, which releases the window through DELETE /window/voice) and the
	// wait for that is BOUNDED: a call that does not hang up in time loses
	// the 4090 anyway. A game always wins — UNLESS the mu-8 gate says the
	// game's owner may not preempt the call's owner (docs/multi-user.md
	// §5): then the call keeps the GPU and the game waits.
	if open && forContainsVoice(forCaps) {
		gameOwner := users.Resolve(owner)
		callOwner := users.Resolve(wc.last.Owner)
		if wc.userPreempt != nil && !wc.userPreempt(gameOwner, callOwner) {
			return fmt.Errorf("%w: call in progress owned by %s is not preemptible by %s — game waits",
				ErrGamePreemptDenied, callOwner, gameOwner)
		}
		notice := wc.displayName(gameOwner) + " started a game; your call ended"
		wc.preemptVoiceCall(ctx, reason, notice)
	}
	if err := wc.swap.OpenGame(ctx, reason); err != nil {
		return err
	}
	wc.opensTotal.WithLabelValues("game").Inc()
	wc.publish(ctx, queue.WindowEvent("opened", map[string]any{
		"for":     []string{"game"},
		"reason":  reason,
		"trigger": "game",
	}))
	return nil
}

// ReleaseFromGame is the game-end's window path: the window closes ONLY
// if it is the game's (for:["game"]). A photo window that opened while
// the game ran is left for the queue policy — the game's VRAM is free
// again, but the photo work still wants the brain out. No lease
// revocation here: the stream controller's hold prevented new grants
// for the whole game, so nothing is stale by the time the brain comes
// home.
func (wc *windowController) ReleaseFromGame(ctx context.Context, reason string) error {
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if !open {
		return nil
	}
	if !forContainsGame(forCaps) {
		wc.log.Info("window: open but not the game's — leaving it for the queue policy", "for", forCaps)
		return nil
	}
	if err := wc.swap.Close(ctx, reason); err != nil {
		return err
	}
	wc.closesTotal.WithLabelValues("game").Inc()
	wc.publish(ctx, queue.WindowEvent("closed", map[string]any{"for": forCaps, "reason": reason}))
	wc.mu.Lock()
	wc.last = windowInfo{Reason: "closed: " + reason, LastTick: time.Now().UTC()}
	wc.mu.Unlock()
	return nil
}

// voiceLeaseVRAMMB is what the voice window declares on the 4090
// (ELR-138): moshi's bf16 load, ~17.6 GB on the plan's box. Declared a
// shade under the top of the range — a slightly heavier load leaves a
// sliver of moshi's VRAM in the brain-lease subtraction (conservative
// for grants); a lighter one floors the subtraction at 0 (the
// standing-lease refresh clamps), so free VRAM is never overstated.
const voiceLeaseVRAMMB = 17500

// ensureVoiceLease puts the voice window's GPU lease in the ledger
// (ELR-138): while the window is open, moshi's footprint is declared,
// so the standing-lease refresh subtracts it from the measured usage
// (the brain is out — its lease floors to driver overhead) and the
// game watchdog's revocation (RevokeGPULeases) finds and drops it when
// a game starts. The steady-state branch calls it too: after a
// resourced restart the in-memory ledger is empty while the window —
// and moshi's VRAM — survive.
func (wc *windowController) ensureVoiceLease(ctx context.Context, owner string) {
	if wc.setVoiceLease == nil {
		return
	}
	lease, created := wc.setVoiceLease(voiceLeaseVRAMMB, owner)
	if created {
		wc.publish(ctx, queue.LeaseEvent("granted", map[string]any{
			"lease":  lease,
			"reason": "voice window open",
		}))
	}
}

// dropVoiceLease clears the voice window's GPU lease when the window
// closes (the mirror of ensureVoiceLease); (zero, false) from the
// clear means the window never registered one and no event goes out.
func (wc *windowController) dropVoiceLease(ctx context.Context, reason string) {
	if wc.clearVoiceLease == nil {
		return
	}
	lease, removed := wc.clearVoiceLease()
	if removed {
		wc.publish(ctx, queue.LeaseEvent("released", map[string]any{
			"lease":  lease,
			"reason": reason,
		}))
	}
}

// AcquireForVoice is the voice call's window path (docs/voice-call.md):
// the voice service heard a trigger phrase and the call engine wants the
// 4090 — jarvis-swap out --voice stops the brain and loads the call
// engine (:11436) instead of the photo services. The steady state
// (window open for voice, brain down) is a no-op with no event, so the
// voice service's periodic re-check stays quiet.
//
// The call PREEMPTS a window it outranks in the configured order (pf-8:
// settings.GPUPriority, vc-4's default is photo/capability below the
// call): the displaced workers' GPU leases are revoked the way the game
// path does (they stop and requeue), the window is closed, and the voice
// window opens on the clean slate. A window that refuses the call — a
// GAME (always first), or a LOCKED holder the order puts above or equal
// to the call — leaves it degrading to the normal LLM path. A local
// agent round below the call is asked to yield rather than waited for
// (see openVoiceWindow); one the order puts above keeps the brain.
//
// minutes is the call's time limit (vc-3): missing/non-positive → 60,
// clamped to 5..240. The deadline (voiceUntil) lands on the controller
// and the watchdog maintain window is armed at duration + 30 through
// jarvis-swap's --maintain. A steady-state re-check does NOT reset the
// deadline — a repeated request must not keep a call alive forever.
// owner (mu-4) is stamped on the window event and the voice GPU lease.
func (wc *windowController) AcquireForVoice(ctx context.Context, reason, owner string, minutes int) error {
	return wc.AcquireForVoiceEngine(ctx, reason, owner, minutes, "")
}

// AcquireForVoiceEngine is AcquireForVoice with the call engine the
// window should start (engine: moshi | voicechat | brain; "" =
// jarvis-swap's default). The LiveKit page asks for "brain" because its
// agent needs engine-voice's chat API, not Moshi. A window already open
// for voice is kept as is (steady state), whatever engine it runs.
func (wc *windowController) AcquireForVoiceEngine(ctx context.Context, reason, owner string, minutes int, engine string) error {
	mins := clampVoiceMinutes(minutes)
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if open {
		switch {
		case forContainsGame(forCaps):
			// The game owns the 4090 (rank 0): no conversion, no
			// revocation, no event — the call degrades to the normal LLM
			// path (on the iGPU) for as long as the game runs. jarvis-swap
			// keeps its own check for the manual path.
			return fmt.Errorf("a game owns the 4090 (rank %d beats the call's %d) — the call degrades to the normal LLM path",
				tenantRank(TenantGame), tenantRank(TenantVoice))
		case forContainsVoice(forCaps) && !wc.brainUp(ctx):
			wc.ensureVoiceLease(ctx, owner) // re-assert after a resourced restart
			return nil                      // steady state: the call already has its engine
		default:
			// A window the call outranks in the configured order
			// (pf-8): clear it. A LOCKED holder above or equal to the
			// call refuses — the call degrades to the normal LLM path
			// instead of stealing the 4090.
			if !canPreemptWindow(forCaps, TenantVoice) {
				return fmt.Errorf("the window for %v refuses the call (locked, or outranks it) — the call degrades to the normal LLM path",
					forCaps)
			}
			if err := wc.preemptWindow(ctx, forCaps, TenantVoice, reason); err != nil {
				return err
			}
		}
	}
	return wc.openVoiceWindow(ctx, reason, owner, engine, mins)
}

// preemptWindow clears a window the caller outranks (vc-4). The lease
// revocation is the game path's and the generic close's (EVB-30): the
// displaced capability workers get their lease released BEFORE the brain
// comes home, so nothing consumes across the swap and re-asks in the
// next window. Then `jarvis-swap in` — the brain comes home and goes out
// again for the new tenant: two brackets, not an in-place conversion,
// because the call's engine is one jarvis-swap only starts on a fresh
// open. The caller holds swapMu (it is mid-swap).
func (wc *windowController) preemptWindow(ctx context.Context, forCaps []string, by, reason string) error {
	if wc.revoke != nil {
		for _, lease := range wc.revoke(forCaps) {
			wc.publish(ctx, queue.LeaseEvent("released", map[string]any{
				"lease":  lease,
				"reason": by + " preempts the window: " + reason,
			}))
		}
	}
	if err := wc.swap.Close(ctx, "preempted by "+by+": "+reason); err != nil {
		return fmt.Errorf("preemption: closing the %v window failed: %w", forCaps, err)
	}
	wc.closesTotal.WithLabelValues("preempted").Inc()
	wc.publish(ctx, queue.WindowEvent("preempted", map[string]any{
		"for": forCaps, "by": by, "reason": reason,
	}))
	wc.publish(ctx, queue.WindowEvent("closed", map[string]any{
		"for": forCaps, "reason": "preempted by " + by + ": " + reason,
	}))
	// M6.3b: the brain was home for the length of the close, so the next
	// capability window respects min_residency from here.
	now := time.Now()
	wc.mu.Lock()
	wc.brainBackAt = now
	wc.last = windowInfo{BrainBackAt: now, Reason: "preempted by " + by, LastTick: now}
	wc.voiceSince, wc.voiceUntil = time.Time{}, time.Time{} // vc-3: the window is gone
	wc.mu.Unlock()
	return nil
}

// openVoiceWindow runs `jarvis-swap out --voice` and records the open.
// When the round guard (invariant 1) is what failed, a driver-local round
// is in flight: the call outranks it (rank 1 over 3), so the round is
// ASKED to yield — the agent-run restart-signal the game path writes —
// and the open is retried, instead of the swap waiting for the round to
// finish on its own (vc-4). The cut round is back in the ready queue in a
// second and `jarvis-jobs next` skips driver-local jobs while the brain
// is out, so it resumes after the call.
func (wc *windowController) openVoiceWindow(ctx context.Context, reason, owner, engine string, mins int) error {
	err := wc.swap.OpenVoice(ctx, reason, engine, voiceMaintain(mins))
	if err == nil {
		wc.recordVoiceOpen(ctx, reason, owner, mins)
		return nil
	}
	rounds := wc.runningRounds()
	if len(rounds) == 0 {
		return err // not a round: the failure is the caller's to handle
	}
	// pf-8: a round yields to a call only when the configured order puts
	// the round below it — a round reordered above voice keeps the brain.
	if !canPreemptWindow([]string{TenantRound}, TenantVoice) {
		return fmt.Errorf("%w — a local round outranks the call in the GPU priority list", err)
	}
	wc.log.Info("voice: a local round holds the brain — asking it to yield for the call", "rounds", rounds)
	wc.publish(ctx, queue.WindowEvent("preempted", map[string]any{
		"tenant": TenantRound, "by": TenantVoice, "rounds": rounds, "reason": reason,
	}))
	for try := 1; try <= wc.yieldTries; try++ {
		if wc.requestYield == nil {
			break // no signal dir wired (tests): nothing to ask with
		}
		if werr := wc.requestYield(rounds, reason); werr != nil {
			wc.log.Error("voice: could not ask the round(s) to yield — the open keeps failing until they end",
				"rounds", rounds, "try", try, "err", werr)
		}
		if !sleepCtx(ctx, wc.yieldWait) {
			return err
		}
		if rounds = wc.runningRounds(); len(rounds) == 0 {
			break // the round is gone: retry the open below
		}
	}
	if err2 := wc.swap.OpenVoice(ctx, reason, engine, voiceMaintain(mins)); err2 != nil {
		return fmt.Errorf("%w — local round(s) %v still in flight after %d yield ask(s)",
			err2, rounds, wc.yieldTries)
	}
	wc.recordVoiceOpen(ctx, reason, owner, mins)
	return nil
}

// recordVoiceOpen is the open's bookkeeping: the call's deadline (vc-3),
// the metric, the event and the window's GPU lease in the ledger
// (ELR-138), stamped with the call's owner (mu-4).
func (wc *windowController) recordVoiceOpen(ctx context.Context, reason, owner string, mins int) {
	now := wc.now()
	until := now.Add(time.Duration(mins) * time.Minute)
	wc.mu.Lock()
	wc.voiceSince = now
	wc.voiceUntil = until
	wc.last.VoiceUntil = until
	wc.last.Owner = owner // mu-8: cross-user preemption reads it
	wc.mu.Unlock()
	wc.opensTotal.WithLabelValues("voice").Inc()
	wc.publish(ctx, queue.WindowEvent("opened", map[string]any{
		"for":     []string{TenantVoice},
		"reason":  reason,
		"trigger": "voice",
		"minutes": mins,
		"until":   until,
		"owner":   owner,
	}))
	wc.ensureVoiceLease(ctx, owner) // the window's GPU goes in the ledger with it
}

// preemptVoiceCall is the game taking a call's window (vc-4): the call is
// told to say goodbye and hang up, its GPU lease leaves the ledger, and
// resourced waits — bounded by callEndGrace — for the call to release the
// window. Whatever happens, the caller goes on to OpenGame: a game always
// wins, and a call that never answers must not strand the GPU. The notice
// (mu-8) names the game's owner — "Nathan started a game; your call
// ended" — and rides the goodbye handoff; empty falls back to the
// voice service's default line.
func (wc *windowController) preemptVoiceCall(ctx context.Context, reason, notice string) {
	wc.publish(ctx, queue.WindowEvent("preempted", map[string]any{
		"tenant": TenantVoice, "by": TenantGame, "reason": reason,
	}))
	wc.dropVoiceLease(ctx, "a game started: "+reason)
	// vc-3: the call's deadline ends with its window — the game takes it.
	wc.mu.Lock()
	wc.voiceSince, wc.voiceUntil = time.Time{}, time.Time{}
	wc.last.VoiceUntil = time.Time{}
	wc.mu.Unlock()
	if wc.endCall != nil {
		if err := wc.endCall(ctx, reason, notice); err != nil {
			wc.log.Warn("voice: the goodbye handoff failed — the game takes the 4090 anyway", "err", err)
		}
	}
	deadline := time.Now().Add(wc.callEndGrace)
	for time.Now().Before(deadline) {
		open, forCaps, _, err := wc.swap.State()
		if err != nil || !open || !forContainsVoice(forCaps) {
			return // the call is over (or the state is unreadable): take it
		}
		if !sleepCtx(ctx, wc.callEndPoll) {
			return
		}
	}
	wc.log.Warn("voice: the call did not hang up in time — the game takes the 4090",
		"grace", wc.callEndGrace.String())
}

// displayName renders an owner id for the goodbye notice (mu-8): the
// wired userDisplay hook when present, the id itself otherwise.
func (wc *windowController) displayName(id string) string {
	if wc.userDisplay != nil {
		if name := wc.userDisplay(id); name != "" {
			return name
		}
	}
	return id
}

// runningRounds lists the driver-local rounds in flight (nil when the
// probe is not wired — the tests without a job store).
func (wc *windowController) runningRounds() []string {
	if wc.localRounds == nil {
		return nil
	}
	return wc.localRounds()
}

// writeYieldSignal is the ask a running round gets (vc-4): the agent-run
// restart-signal file the runner's signalWatcher polls every second
// (internal/agentjob/run.go — the same channel the !photonow and the game
// preemption use). The content names the tenant: anything but the
// "!fixnow" sentinel re-runs the job in a fresh conversation, which is
// what a round cut for a call wants (its context is stale mid-swap
// anyway). The round resumes after the call: it is back in the ready
// queue, and `jarvis-jobs next` skips driver-local jobs while the brain
// is out for the call engine.
func (wc *windowController) writeYieldSignal(rounds []string, reason string) error {
	if wc.signalDir == "" {
		return errors.New("no signal directory (set JARVIS_CONF)")
	}
	if err := os.MkdirAll(wc.signalDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(wc.signalDir, "restart-signal"),
		[]byte(TenantVoice+"-call"), 0o644)
}

// sleepCtx waits d, reporting false when ctx is done first (a cancelled
// preemption must not keep the swap held).
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ExtendVoice adds minutes to the current call's deadline (vc-3):
// voiceUntil += minutes, the total capped at voiceMaxMinutes (240) from
// the call start. It returns the new deadline. The watchdog maintain
// window is re-armed to the new total duration + 30 (the plan: "the
// maintain is always duration + 30") — without it the failsafe would
// re-arm the brain mid-call on an extended call. An error comes back
// when no voice call window is open or minutes is not positive.
func (wc *windowController) ExtendVoice(minutes int) (time.Time, error) {
	if minutes <= 0 {
		return time.Time{}, errors.New("minutes must be positive")
	}
	wc.mu.Lock()
	if wc.voiceUntil.IsZero() || wc.voiceSince.IsZero() {
		wc.mu.Unlock()
		return time.Time{}, errors.New("no voice call window is open")
	}
	cap := wc.voiceSince.Add(time.Duration(voiceMaxMinutes) * time.Minute)
	until := wc.voiceUntil.Add(time.Duration(minutes) * time.Minute)
	if until.After(cap) {
		until = cap
	}
	advanced := !until.Equal(wc.voiceUntil)
	wc.voiceUntil = until
	wc.last.VoiceUntil = until
	wc.mu.Unlock()
	if advanced && wc.rearmMaintain != nil {
		total := int(until.Sub(wc.voiceSince).Minutes())
		if err := wc.rearmMaintain(fmt.Sprintf("voice call extended to %dm", total), voiceMaintain(total)); err != nil {
			return until, fmt.Errorf("deadline extended to %s but the watchdog maintain re-arm failed: %w",
				until.Format(time.RFC3339), err)
		}
	}
	return until, nil
}

// ReleaseFromVoice is the call-end's window path: the window closes ONLY
// if it is voice's (for:["voice"]). A photo or game window that opened
// while the call ran is left for the queue policy / stream controller —
// the call is over, but that work still wants the brain out. No lease
// revocation here: voice capabilities do not lease the photo services.
func (wc *windowController) ReleaseFromVoice(ctx context.Context, reason string) error {
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if !open {
		return nil
	}
	if !forContainsVoice(forCaps) {
		wc.log.Info("window: open but not the voice call's — leaving it for the queue policy", "for", forCaps)
		return nil
	}
	if err := wc.swap.Close(ctx, reason); err != nil {
		return err
	}
	wc.closesTotal.WithLabelValues("voice").Inc()
	wc.publish(ctx, queue.WindowEvent("closed", map[string]any{"for": forCaps, "reason": reason}))
	// The window's GPU lease leaves the ledger with the window: the
	// brain is coming home and its VRAM belongs to it again.
	wc.dropVoiceLease(ctx, "voice window closed: "+reason)
	wc.mu.Lock()
	// The call's deadline dies with the window (vc-3).
	wc.voiceSince = time.Time{}
	wc.voiceUntil = time.Time{}
	wc.last = windowInfo{Reason: "closed: " + reason, LastTick: time.Now().UTC()}
	wc.mu.Unlock()
	return nil
}

// forContainsGame reports whether the window marker lists "game" — the
// marker the game watchdog writes (jarvis-swap out --game).
// benchWindowTag marks a window jarvis-benchrun opened
// (specs/jarvis-benchrun.md).
const benchWindowTag = "gpu-bench"

// benchAlive reports whether jarvis-benchrun's marker was refreshed in
// the last two minutes.
func (wc *windowController) benchAlive() bool {
	p := os.Getenv("BENCH_HOLD_FILE")
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		p = filepath.Join(home, ".local", "state", "jarvis", "bench-hold")
	}
	st, err := os.Stat(p)
	return err == nil && time.Since(st.ModTime()) < 2*time.Minute
}

func forContainsGame(forCaps []string) bool {
	for _, f := range forCaps {
		if f == "game" {
			return true
		}
	}
	return false
}

// forContainsVoice reports whether the window marker lists "voice" —
// the marker the voice service's window path writes (jarvis-swap out
// --voice).
func forContainsVoice(forCaps []string) bool {
	for _, f := range forCaps {
		if f == "voice" {
			return true
		}
	}
	return false
}

func (wc *windowController) publish(ctx context.Context, ev queue.Event) {
	if wc.pub == nil {
		return
	}
	if err := wc.pub.Publish(ctx, ev); err != nil {
		wc.log.Warn("window event not published", "key", ev.RoutingKey(), "err", err)
	}
}

// State is the window's last known shape (the "window" field of /state).
// BrainBackAt is always the controller's current value (M6.3b): the
// last's snapshot may predate the most recent close.
func (wc *windowController) State() windowInfo {
	wc.mu.Lock()
	defer wc.mu.Unlock()
	st := wc.last
	st.BrainBackAt = wc.brainBackAt
	return st
}

// closeClass buckets a close reason for the metric label (a bounded
// set, not free text).
func closeClass(reason string) string {
	switch {
	case strings.HasPrefix(reason, "max window"):
		return "max_window"
	case strings.HasPrefix(reason, "brain job"):
		return "brain_wait"
	case strings.HasPrefix(reason, "drained"):
		return "drained"
	case strings.HasPrefix(reason, "stale"):
		return "stale"
	default:
		return "other"
	}
}

// windowTickLoop runs the controller off the ledger's refresh loop: an
// open or a close takes minutes (model load both ways) and the refresh
// must keep running through it. The first tick happens at startup so a
// restarted resourced adopts a window that is already open (its state
// file survived the restart) instead of double-opening.
func windowTickLoop(ctx context.Context, wc *windowController, interval time.Duration) {
	// A swap the previous process never finished (a restart mid-swap)
	// comes first: bring the brain back before the tick decides anything.
	wc.recoverInterruptedSwap(ctx)
	wc.tick(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			wc.tick(ctx)
		}
	}
}
