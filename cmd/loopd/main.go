// loopd is the event-loop agent runtime daemon. The ELR-6 skeleton
// served only /healthz and /metrics; card ELR-98 (M4.1f) makes it the
// daemon: it reads the bearer token (failing to start when the file is
// unusable), serves the runtime API, runs the scheduler loop, and on
// SIGTERM stops taking new work, waits for the running tick and its ops
// within the grace period, shuts the HTTP server down, and exits 0.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/approver"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planein"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/llamacpp"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/moe"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/vllm"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/fixmem"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/hooks"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/instructions"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lease"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ledger"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lock"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/loop"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/mcp"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/repomap"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/snaptier"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/web"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/workspace"
)

// version is what the API reports the daemon was built with.
const version = "dev"

// pollFloor is the shortest no-work sleep of the scheduler. The loop's
// IdleWhileReady reports the idle it has measured so far, which is zero
// on a fresh daemon — sleeping zero would busy-spin the scheduler.
const pollFloor = 200 * time.Millisecond

// pollCeil is the longest one. IdleWhileReady is a running total, so
// sleeping it unbounded doubles every wait while jobs sit ready.
const pollCeil = 5 * time.Second

// idleSleep bounds the measured idle to the scheduler's sleep.
func idleSleep(idle time.Duration) time.Duration {
	return min(max(idle, pollFloor), pollCeil)
}

// loopDriver is the part of the runtime the daemon drives: one tick at a
// time, the idle it has measured, the submit path the API hands new task
// ids to, and the op-done feed. *loop.Loop implements it; a test passes a
// fake.
type loopDriver interface {
	Step(ctx context.Context) (bool, error)
	IdleWhileReady() time.Duration
	Submit(jobID string) error
	HandleOpDone(jobID, opID string, res ops.Result) error
	// HandleApprovalDecided acts on an approval decision the API recorded
	// (card ELR-109): an approval starts the parked op, a denial finishes
	// it as a failed op.
	HandleApprovalDecided(jobID, approvalID string) error
	// HandleUserMessage acts on a user message the API appended to a job
	// (card C1, chat-first): a job waiting on the user wakes back to
	// ready; every other state is unchanged.
	HandleUserMessage(jobID string) error
}

// deps is what run drives: the pieces of the runtime, built by newDeps in
// main and by a test alike.
type deps struct {
	store    *agentjob.Store
	runner   *ops.Runner
	broker   *api.Broker
	drainer  *api.Drainer
	redactor *redact.Redactor
	loop     loopDriver
	// chat is the API's Deps.Chat (card m5-5i): a function that calls the
	// loop's Chat and maps loop.ErrChatBusy to api.ErrChatBusy (wrapped
	// with %w so the API's errors.Is matches). It is a *loop.Loop method
	// closure, so it is set only when the loop is a real loop; the
	// fakeLoop-based tests leave it nil, and the API then answers /v1/chat
	// with 503 "chat is not served".
	chat    func(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error
	metrics *prometheus.Registry
	// ownerDiscord is the owner's Discord id (the config's
	// owner_discord_id): a POST /v1/tasks/{id}/approvals decided_by of the
	// form discord:<id> must name it, or it is 403 (card ELR-109).
	ownerDiscord string
	// chatMaxBytes is the cap on the POST /v1/chat body, taken from
	// Config.ChatMaxPromptBytes (card m5-5i); the handler hands it to the
	// API's Deps.ChatMaxBytes.
	chatMaxBytes int64
	// slots is the slot manager (card ELR-125): its Warm map feeds the
	// overview's slots.
	slots *slot.Manager
	// claimGate is the doorbell claim gate (card loopd-doorbell-claim):
	// the scheduler's idle sleep also wakes on its WaitCh, so a
	// dispatch doorbell shortens the wait for the next claim. newDeps
	// always sets it (listener-less without a broker); tests that build
	// deps directly leave it nil.
	claimGate *loop.ClaimGate
	// taskDone marks the claim state's "a task loopd is running just
	// ended" trigger (card loopd-doorbell-claim) — the runner's OnDone
	// calls it. nil means no signal (tests).
	taskDone func()
	// reviewEngine and reviewSlots are the review backend newDeps built
	// (card L1.8): the engine and slot manager for the cfg.Engines entry
	// cfg.ReviewModel names. Both nil when ReviewModel is empty — review
	// children then run on the primary engine and slots above.
	reviewEngine engine.Engine
	reviewSlots  *slot.Manager
	// fixMemory is the fix-memory record store newDeps opened (card
	// L2.5), handed to the loop as Deps.Memory: nil when the config
	// leaves fix memory off (fix_memory_enabled false).
	fixMemory *fixmem.Store
	// engineURL is the engine's base URL (card ELR-125): the overview's
	// models come from its /v1/models. That is engine.vllm_url when the
	// OpenAI-compatible backend is selected, engine.url otherwise.
	engineURL string
	// engineAPIKey is the Bearer credential for engineURL, read from
	// engine.vllm_api_key_file at wiring time (empty when the file is
	// unset or no key is required). engineModels sends it on its
	// /v1/models fetch; the engine client carries it on every request.
	engineAPIKey string
	// eng is the engine newDeps built (card l3-7-wire-docs, L3.7): the
	// llamacpp client, or the moe adapter wrapping it when the config
	// declares a MoE split. The loop and the slot manager drive it; the
	// field is what the daemon keeps the wrapped engine under (and what
	// the card's test reads the split back from).
	eng engine.Engine
	// rates is the per-model measured-rate table (card L3.4, wired by
	// L3.7): newDeps builds it from config.rate_alpha and hands it to
	// the loop (Deps.Rates, card L3.6); the overview's models hook reads
	// it to fill ModelInfo.TPS. Nil in a test-built deps — the models
	// hook then answers the rate-less shapes as before.
	rates *sched.Rates
	// engineState remembers the last failed /v1/models fetch (card
	// ELR-125): the overview's models hook records it and the alerts hook
	// reports it as "engine unreachable".
	engineState *engineState
	// suspender adapts the loop to api.Suspender (card m6-2k): the
	// /v1/models/{id}/suspend|resume|state routes act on it. It is a
	// *loop.Loop closure, so it is set only when the loop is a real
	// loop; the fakeLoop-based deps leave it nil, and the API then
	// answers 503 on those routes, like the other loop-tied hooks.
	suspender api.Suspender
	// tiersClose drains the snapshot tier store's write-behind (card
	// m7-1i): run calls it after the loop stops, before exit. It is a
	// no-op when tiering is off and nil in test-built deps.
	tiersClose func()
	// publishDurable is the durable half of the event fan-out (card
	// m9-2a): it builds a queue.LoopEvent and publishes it to the
	// loop.events queue. Set in newDeps only when RABBITMQ_URL is set
	// and the broker connection opened — otherwise the events stay
	// SSE-only, exactly as before the card.
	publishDurable func(jobID, typ, opID string, data map[string]string)
	// routes is the config's routing table (Config.Routes, card m9-4a):
	// the submit-time router reads it (card m9-4f) so a stored spec
	// already carries the routing its tags or keywords decide. Empty
	// means no routes — every job falls through to the fast classifier
	// and the defaults, exactly as before the table existed.
	routes []config.Route
	// workspaceBase is the config's workspace.base (Config.Workspace.Base):
	// the ref the submit path cuts a task's worktree from (shared-mainline
	// J3 — the deploy sets origin/main, which resolves in the bare store
	// at LOOPD_REPO; empty falls back to HEAD inside api.NewSubmit).
	workspaceBase string
	// mcpClients holds the external MCP stdio clients newDeps spawned
	// (card m9-5e): run closes them on shutdown so no server process
	// loopd started outlives the daemon. Empty when the config lists no
	// servers or every configured one failed to start.
	mcpClients []mcp.ToolCaller

	// secrets is loopd's secrets store (card m9-6l): the /v1/secrets
	// API routes and the Secrets page read, add and remove through it.
	// Nil when the store could not be opened — the routes then answer
	// 503 and the page shows its banner.
	secrets *secrets.Store
	// sessionTTL is how long a /ui/ login session stays valid (card
	// m9-6m): the config's loopd.session_hours, handed to web.New with
	// the bearer token. Zero in a test-built deps — those tests drive
	// the loopback path, which passes the guard without a session.
	sessionTTL time.Duration
}

// publishEvent fans one loop event out to both event streams (card
// m9-2a): the SSE broker always, and the durable loop.events queue when
// publishDurable is set. The durable half never fails this call — its
// errors are logged inside the closure, because the events are a UI
// outbox, not the source of truth.
func (d deps) publishEvent(typ, jobID, opID string, data map[string]string) {
	var raw []byte
	if data != nil {
		raw, _ = json.Marshal(data)
	}
	d.broker.Publish(api.Event{Type: typ, JobID: jobID, OpID: opID, Data: raw})
	if d.publishDurable != nil {
		d.publishDurable(jobID, typ, opID, data)
	}
}

// engineState is the shared memory behind the overview's engine hooks
// (card ELR-125): the models hook records a failed /v1/models fetch and
// clears it on the next success; the alerts hook turns the recorded error
// into the "engine unreachable" alert.
type engineState struct {
	mu   sync.Mutex
	err  error
	http *http.Client
}

func main() {
	cfg, err := config.Load(configPath())
	if err != nil {
		log.Fatalf("loopd: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("loopd: %v", err)
	}
	// One runtime at a time (card ELR-87): the lock lives in the job
	// store directory, the one directory loopd in its container and
	// loopctl on the host both see. The kernel releases the flock when
	// this process dies, so a crash never leaves a stale lock.
	lockPath := filepath.Join(agentjob.DataDir(), "loop.lock")
	lk, err := lock.Acquire(lockPath)
	if err != nil {
		if errors.Is(err, lock.ErrHeld) {
			fmt.Fprintf(os.Stderr, "loopd: another runtime holds %s: %s\n", lockPath, lock.Holder(lockPath))
			os.Exit(3)
		}
		log.Fatalf("loopd: lock %s: %v", lockPath, err)
	}
	defer lk.Release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := newDeps(cfg, ctx)
	if err != nil {
		log.Fatalf("loopd: %v", err)
	}
	if err := run(ctx, cfg, d); err != nil {
		log.Fatalf("loopd: %v", err)
	}
}

// configPath is the runtime config file: $LOOPD_CONFIG, defaulting to
// ~/.config/jarvis/loopd.yaml (M2.4, ELR-23) — the same file loopctl
// reads, so the daemon and the one-shot runner share one config.
func configPath() string {
	if p := os.Getenv("LOOPD_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".config/jarvis/loopd.yaml"
	}
	return filepath.Join(home, ".config", "jarvis", "loopd.yaml")
}

// loopSuspender adapts the loop to api.Suspender (card m6-2k): the api
// package must not import runtime/loop (models.go owns the interface),
// so the daemon converts the loop's results to the API's types here.
// The errors pass through unwrapped: the API maps the
// "loop: tick did not stop" prefix to 504, and wrapping would break the
// match.
type loopSuspender struct {
	l     *loop.Loop
	id    string
	grace time.Duration
}

// ModelID is the {id} of the /v1/models/{id} routes: the registry id of
// the model the loop drives.
func (s *loopSuspender) ModelID() string { return s.id }

// Suspend calls the loop's Suspend (cards m6-2e, m6-2f): grace < 0 means
// the request carried no grace_ms, so the config's suspend_grace_ms
// applies.
func (s *loopSuspender) Suspend(ctx context.Context, grace time.Duration) (api.SuspendOut, error) {
	if grace < 0 {
		grace = s.grace
	}
	res, err := s.l.Suspend(ctx, grace)
	return api.SuspendOut{Parked: res.Parked, Preempted: res.Preempted, Snapshots: res.Snapshots}, err
}

// Resume calls the loop's Resume (card m6-2g).
func (s *loopSuspender) Resume(ctx context.Context) (api.ResumeOut, error) {
	res, err := s.l.Resume(ctx)
	return api.ResumeOut{Released: res.Released, StillWaiting: res.StillWaiting}, err
}

// Suspended reports the loop's model marker in the store.
func (s *loopSuspender) Suspended() bool { return s.l.Suspended() }

// buildRunner wires the op runner's M8.4 knobs (card m8-4g): the
// heartbeat silence straight from config, and — when gpu_lease_capacity
// names a capacity — the NeedsGPU lease of a ledger of that many units
// (the GPU ledger, card m8-4d). A capacity of 0 means no ledger: the
// runner's Lease stays nil and NeedsGPU ops run without one (card
// m8-4e). The ledger is returned alongside so a caller — or a test —
// can watch its holders; it is nil when no ledger was built.
func buildRunner(reg *ops.Registry, cfg config.Config) (*ops.Runner, *lease.Ledger, error) {
	runner := &ops.Runner{
		Registry: reg,
		Timeouts: map[ops.Class]time.Duration{
			ops.Quick:  time.Duration(cfg.Timeouts.QuickSeconds) * time.Second,
			ops.Normal: time.Duration(cfg.Timeouts.NormalSeconds) * time.Second,
		},
		Heartbeat: cfg.HeartbeatSilence,
	}
	if cfg.GPULeaseCapacity > 0 {
		led, err := lease.New(cfg.GPULeaseCapacity)
		if err != nil {
			return nil, nil, fmt.Errorf("gpu lease: %w", err)
		}
		runner.Lease = func(ctx context.Context, opID string, spec ops.Spec) (func(), error) {
			return led.Acquire(ctx, "op:"+opID)
		}
		return runner, led, nil
	}
	return runner, nil, nil
}

// claimGateState joins the three claim triggers of card
// loopd-doorbell-claim into the ClaimAllowed hook loop.Deps carries:
// loopd claims a task only when (1) a dispatch doorbell raised the
// gate's claimWanted flag, (2) the loop_claim_poll timeout has expired
// since the last allowed claim, or (3) a task loopd is running just
// ended. allow() consumes whichever trigger fired and restarts the poll
// clock; taskDone() is the OnDone feed's signal. poll 0 claims on every
// step (the pre-gate behaviour).
type claimGateState struct {
	mu       sync.Mutex
	gate     *loop.ClaimGate
	poll     time.Duration
	last     time.Time
	finished bool
}

func (s *claimGateState) allow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gate.Wanted() || s.finished {
		s.last = time.Now()
		s.finished = false
		return true
	}
	if time.Since(s.last) >= s.poll {
		s.last = time.Now()
		return true
	}
	return false
}

// taskDone records that a task loopd is running just ended, so the next
// claim decision does not wait for the poll timeout.
func (s *claimGateState) taskDone() {
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
}

// newDeps builds the runtime pieces run drives: the store, the engine,
// the slot manager, the tool registry, the op runner, the broker and the
// drainer, the redactor, and the loop with its private metrics.
// processCtx is main's long-lived context, the one the scheduler and the
// other consumers run under: the capability tool's Publish closure passes
// it to the loop's cap consumer (card m6-4d), never an op's context, so
// one op finishing never stops the consumer the task's other ops still
// need.
func newDeps(cfg config.Config, processCtx context.Context) (deps, error) {
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return deps{}, fmt.Errorf("open store: %w", err)
	}

	// The fix-memory store (card L2.5): the file the loop's Deps.Memory
	// carries, opened beside the agentjob store. nil when the config
	// turns fix memory off — the loop then keeps no memory and injects
	// no hints. A store that will not open is fatal at start, like the
	// agentjob store above.
	var fixMem *fixmem.Store
	if cfg.FixMemoryEnabled {
		fixMem, err = fixmem.Open(filepath.Join(agentjob.DataDir(), "fix-memory.json"))
		if err != nil {
			return deps{}, fmt.Errorf("open fix memory: %w", err)
		}
	}

	// The primary engine: the OpenAI-compatible backend (vllm package)
	// when engine.vllm_url is set — the Strata case, whose /v1/* routes
	// sit behind a Bearer key read from engine.vllm_api_key_file — and
	// the llama.cpp client otherwise. See buildPrimaryEngine.
	vllmKey, err := readEngineAPIKey(cfg)
	if err != nil {
		return deps{}, fmt.Errorf("engine key file: %w", err)
	}
	eng, err := buildPrimaryEngine(cfg, vllmKey, newVLLMClient)
	if err != nil {
		return deps{}, fmt.Errorf("primary engine: %w", err)
	}
	if cfg.Engine.VLLMURL != "" {
		log.Printf("loopd: primary engine (openai-compatible) at %s with %d slot(s), chat slot %d", cfg.Engine.VLLMURL, len(cfg.Slots), cfg.ChatSlot)
	} else {
		log.Printf("loopd: primary engine (llama.cpp) at %s with %d slot(s), chat slot %d", cfg.Engine.URL, len(cfg.Slots), cfg.ChatSlot)
	}

	// The MoE adapter (card l3-1-moe-adapter, wired by L3.7): when the
	// config declares a MoE split, the engine the daemon drives is the
	// adapter over the llamacpp client — ExpertOffload on the caps and
	// the declared split as two ledger entries (put below, once the
	// unified budget exists). Both parts zero leaves the plain client.
	// A split moe.New rejects is a config error: newDeps fails and
	// loopd exits with the message.
	var moeAdapter *moe.Adapter
	if cfg.Engine.MoEVramMB > 0 || cfg.Engine.MoERamMB > 0 {
		if cfg.Engine.VLLMURL != "" {
			// The split describes the llama.cpp backend; an
			// OpenAI-compatible engine owns its own placement, and
			// wrapping it would advertise ExpertOffload the backend
			// cannot do. Warn and drive the vllm client unwrapped.
			log.Printf("loopd: engine.vllm_url set — ignoring the MoE split (it describes the llama.cpp backend)")
		} else {
			moeAdapter, err = moe.New(eng, moe.Split{
				VramBytes: int64(cfg.Engine.MoEVramMB) << 20,
				RamBytes:  int64(cfg.Engine.MoERamMB) << 20,
			})
			if err != nil {
				return deps{}, fmt.Errorf("moe split: %w", err)
			}
			eng = moeAdapter
			log.Printf("loopd: moe split vram=%dMB ram=%dMB", cfg.Engine.MoEVramMB, cfg.Engine.MoERamMB)
		}
	}

	// The loop's private registry, served at /metrics — the same registry
	// the skeleton already served (card ELR-33) — is built before the
	// slot managers: the tier store's metrics register into it too
	// (card m7-1i).
	m, metrics := loop.NewMetrics()
	// The snapshot tier store (card m7-1i): nil when snapshot.disk_dir is
	// empty (the default); a build error is fatal at start, like the
	// token-file error in run. The close func drains the write-behind in
	// run's shutdown path. The waiting hook (card m7-2f) goes on the
	// loop's Deps.SnapshotWaiting: nil together with the tiers when
	// tiering is off.
	tiers, waitingHook, tiersClose, err := buildTiers(cfg, metrics)
	if err != nil {
		return deps{}, fmt.Errorf("snapshot tiers: %w", err)
	}

	// The unified memory budget (card m7-3h): with memory.cap_mb set, the
	// ledger owns the cap the store had (M7.2) and tracks the engine's
	// model weights in the page cache as well; a zero cap leaves the
	// store's own cap in charge. The feed goroutine runs on a 1 s tick
	// for the life of the daemon.
	var ledgerStore *snaptier.Store
	if tiers != nil {
		ledgerStore = tiers.(*snaptier.Store)
	}
	memLedger := buildLedger(cfg, eng, ledgerStore, metrics, time.Second)
	// The MoE split joins the unified budget (card l3-7-wire-docs): with
	// the ledger wired (memory.cap_mb set) and a declared split, the
	// adapter's two holders — the VRAM-hot part (Resident, no fallback)
	// and the RAM-pinned part (Resident, the model file as fallback) —
	// go in under the model ID the ledger already uses, after the first
	// successful Info: the engine may still be loading, or in a swap
	// window, so the wait retries until processCtx ends.
	if moeAdapter != nil && memLedger != nil {
		go putMoELedger(processCtx, memLedger, moeAdapter)
	}
	log.Printf("loopd: unified memory budget cap=%dMB mlock=%v", cfg.Memory.CapMB, eng.Caps().MLock)
	if cfg.Memory.LockWeights && !eng.Caps().MLock {
		log.Printf("loopd: warning: memory.lock_weights is set but the engine is not declared mlocked (engine.mlock): the resident weights are not locked and may page out")
	}

	mgr := slot.New(
		slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens, Tiers: tiers},
		eng,
		storeJobs{store: store},
	)

	// The secondary engines (card l1-1-config, wired by L1.8): one
	// engine and one slot manager per entry of cfg.Engines, each over
	// its own slots, with OnSave wired to the existing snapshot metric
	// (SnapshotSaves, loopd_snapshot_saves_total). The pair
	// cfg.ReviewModel names becomes the loop's review backend (below);
	// an empty ReviewModel leaves the review pair nil and the review
	// children run on the primary. cfg.Validate rejects a review_model
	// that names no entry, so the loopd start path never reaches here
	// with a mismatch; a config built without Validate simply leaves
	// the review pair nil.
	var reviewEng engine.Engine
	var reviewSlots *slot.Manager
	for name, def := range cfg.Engines {
		e := llamacpp.New(def.URL)
		em := slot.New(
			slot.Config{
				Slots:             def.Slots,
				SnapshotMinTokens: cfg.SnapshotMinTokens,
				OnSave:            func() { m.SnapshotSaves.Inc() },
			},
			e,
			storeJobs{store: store},
		)
		log.Printf("loopd: engine %s at %s with %d slot(s)", name, def.URL, len(def.Slots))
		if name == cfg.ReviewModel {
			reviewEng = e
			reviewSlots = em
		}
	}

	// The model registry (card m6-1), loaded the way the worker loads it:
	// LOOPD_MODELS_FILE, else config/models.yaml. Its devices section (card
	// m6-5a) drives the per-device engines below. A missing or unreadable
	// file leaves modelReg nil and the daemon on the single engine above.
	modelsFile := os.Getenv("LOOPD_MODELS_FILE")
	if modelsFile == "" {
		modelsFile = "config/models.yaml"
	}
	var modelReg *registry.File
	if f, err := registry.Load(modelsFile); err != nil {
		log.Printf("loopd: model registry %s unreadable, single-engine wiring: %v", modelsFile, err)
	} else {
		modelReg = f
	}
	// One engine and one slot set per registered device (card m6-5d): a
	// tick on a model that names a device runs on that device's set. nil =
	// no devices, so the loop falls back to the legacy Engine/Slots above
	// and the wiring is unchanged.
	devices := devicesFromRegistry(modelReg,
		func(endpoint string) engine.Engine { return llamacpp.New(endpoint) },
		func(dev registry.Device, e engine.Engine) *slot.Manager {
			return slot.New(
				slot.Config{Slots: slotIDs(dev.Slots), SnapshotMinTokens: cfg.SnapshotMinTokens, Tiers: tiers},
				e,
				storeJobs{store: store},
			)
		},
	)
	if devices != nil {
		for _, dev := range modelReg.Devices {
			log.Printf("loopd: device %s at %s with %d slot(s)", dev.ID, dev.Endpoint, dev.Slots)
		}
	}

	// The daemon has no single workspace of its own: jobs carry theirs,
	// and the guard roots the file tools in the job store, the one
	// directory the daemon owns.
	guard := &perm.Guard{WorkDir: agentjob.DataDir()}

	// Tool output is scrubbed before it is stored or shown: the known
	// values come from the environment and the secrets store (card
	// ELR-91).
	redactValues := redact.FromEnv(os.Environ())
	if home, err := os.UserHomeDir(); err == nil {
		redactValues = append(redactValues, redact.FromDir(filepath.Join(home, ".config", "jarvis", "secrets"))...)
	}
	red := redact.New(redactValues)

	// The broker connection (card m6-4d): the capability tool publishes
	// its envelopes on it, and the loop's per-task cap consumer
	// (Deps.Conn) consumes the Results on it. When it is unreachable at
	// start — the container sets no RABBITMQ_URL, or the broker is
	// mid-restart — loopd waits up to LOOPD_BROKER_WAIT for it to come
	// back and only then stays up without it: a capability op fails
	// with EnsureCapConsumer's clear error, and a restart with the
	// broker back re-enables the tool.
	var conn *queue.Conn
	if c, err := dialBroker(processCtx, brokerWait()); err != nil {
		log.Printf("loopd: broker unavailable, capability tool off until restart: %v", err)
	} else {
		conn = c
	}

	// The claim gate (card loopd-doorbell-claim): the pool's dispatch
	// doorbells — dispatch.<pool>.any and dispatch.<pool>.<node> — wake
	// the scheduler's claims; loop_claim_poll is the fallback. Without a
	// broker the gate is listener-less and the claim rule degrades to
	// the poll timeout. LOOPD_POOL names the worker class (default
	// "loop"); LOOPD_NODE names this daemon (default the hostname).
	pool := os.Getenv("LOOPD_POOL")
	if pool == "" {
		pool = "loop"
	}
	node := os.Getenv("LOOPD_NODE")
	if node == "" {
		node, _ = os.Hostname()
	}
	claimGate := loop.NewClaimGate(processCtx, pool, node, conn)
	claimState := &claimGateState{gate: claimGate, poll: cfg.LoopClaimPoll, last: time.Now()}
	log.Printf("loopd: claim gate on (pool %q, node %q, poll %v)", pool, node, cfg.LoopClaimPoll)

	// The durable event publisher (card m9-2a): every loop event that
	// goes to the SSE broker also lands on the durable loop.events
	// queue, where the plane-sync listener (cards m9-2b..e) reads it.
	// It is on only when RABBITMQ_URL is set and the connection opened
	// above — with the env unset, nothing changes (SSE only). Publish
	// blocks until the broker confirms; a failure is logged, never
	// fatal.
	var publishDurable func(jobID, typ, opID string, data map[string]string)
	if conn != nil && os.Getenv("RABBITMQ_URL") != "" {
		publishDurable = func(jobID, typ, opID string, data map[string]string) {
			ev := queue.NewLoopEvent(typ, jobID)
			ev.OpID = opID
			if data != nil {
				raw, err := json.Marshal(data)
				if err != nil {
					log.Printf("loopd: durable event %s %s: %v", jobID, typ, err)
					return
				}
				ev.Payload = raw
			}
			if err := conn.PublishLoopEvent(processCtx, ev); err != nil {
				log.Printf("loopd: durable event %s %s: %v", jobID, typ, err)
			}
		}
	}

	// wakePlaneJob is the hook the planein consumer calls after it puts a
	// Plane comment on a job's log (chat-first card C4): a comment is the
	// owner talking to the job, so a job waiting on its user comes back.
	// The loop is built further down, so the handler sits behind this
	// mutex — the consumer's goroutine reads it on every comment, and
	// before the loop exists there is nothing to wake (the comment stays
	// in the log for the job's next prompt).
	var wakeMu sync.Mutex
	var wakeJob func(jobID string) error
	wakePlaneJob := func(jobID string) error {
		wakeMu.Lock()
		f := wakeJob
		wakeMu.Unlock()
		if f == nil {
			return nil
		}
		return f(jobID)
	}

	// The planein consumer (card m9-2h): planetask events from the
	// bridge's webhooks and the plan pipeline land on plane.inbound, and
	// this consumer applies them — plan and run job ingest + queue
	// publish, comments into the job message log, cancel. Same gate as
	// the durable publisher: only with RABBITMQ_URL set and the
	// connection open; with no broker the runtime simply does not hear
	// about board changes (the bridge catch-up re-triggers later).
	if conn != nil && os.Getenv("RABBITMQ_URL") != "" {
		// Placement reads memory from resourced (the one ledger): the
		// container has no nvidia-smi. Unset = the old live read.
		var fitSrc fit.Source
		if u := os.Getenv("RESOURCED_URL"); u != "" {
			fitSrc = fit.Resourced{URL: u}
		}
		consumer := planein.New(planein.Config{
			Fit:           fitSrc,
			Conn:          conn,
			Store:         store,
			Registry:      modelReg,
			PlanQueue:     queue.NewPlanPublisher(conn, queue.BackgroundQueue),
			LocationQueue: queue.NewLocationPublisher(conn),
			Wake:          wakePlaneJob,
			Log:           slog.New(slog.NewTextHandler(os.Stderr, nil)),
		})
		go func() {
			if err := consumer.Run(processCtx); err != nil && processCtx.Err() == nil {
				log.Printf("loopd: planein consumer stopped: %v", err)
			}
		}()
	}

	// The repo map (M8.6, card m8-6f): the mapper the repo_map tool
	// serves and the child briefs carry. When repo_map.cache_dir is empty
	// the per-commit inventory cache lives under the job store root, next
	// to the other daemon-owned state.
	mapper := &repomap.Mapper{
		CacheDir:      cfg.RepoMap.CacheDir,
		DefaultBudget: cfg.RepoMap.BriefTokens,
	}
	if mapper.CacheDir == "" {
		mapper.CacheDir = filepath.Join(agentjob.DataDir(), "repo-map")
	}

	toolList := make([]ops.Tool, 0, 8)
	toolList = append(toolList, tools.FileTools(guard)...)
	toolList = append(toolList, tools.ShellTool(guard))
	toolList = append(toolList, tools.FetchTool())
	// The download tool (card m8-5b): Class Long, resumable — it streams
	// a URL's body to a file, resuming from the partial after a stream
	// stall or a daemon restart. The stall rule that bounds it is wired
	// in run from timeouts.stall_minutes (card m8-5d).
	toolList = append(toolList, tools.DownloadTool(guard))
	// The spill store is the ops directory under each job dir: a spilled
	// handle is the path of the full text, so reading it back is a
	// ReadFile (the same wiring loopctl uses).
	toolList = append(toolList, tools.SearchOutput{Open: func(handle string) (string, error) {
		b, err := os.ReadFile(handle)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}})
	// memory_search (card ELR-134, M4.9e): the vector graph, the way a
	// Claude Code round searches it. URL and Client stay at the tool's
	// defaults (the MEMORY_URL env, else the compose name; 10 s bound).
	toolList = append(toolList, tools.MemorySearch{Redactor: red})
	// repo_map (card m8-6d): the ranked map of the op's own workspace,
	// served by the mapper above — a quick read, never a long op.
	toolList = append(toolList, tools.RepoMap{Mapper: mapper})
	// spawn_task (card m8-1b) and read_archive (card m8-1e), the task-tree
	// tools of M8.1: both are wired to the store newDeps opens — spawn_task
	// ingests a child job in it, read_archive reads a task's transcript from
	// its job directory. ClaimNext already claims driver-loop children, and
	// the hold logic already counts the waiting parent.
	spawn := tools.NewSpawnTask(store)
	// The child brief carries the parent's workspace map (card m8-6e):
	// nil paths, budgeted at repo_map.brief_tokens; spawn treats it as
	// best-effort. repo_map.enabled false leaves Map nil — the briefs are
	// the packed brief alone.
	if cfg.RepoMap.Enabled {
		spawn.Map = func(root string) (string, error) {
			return mapper.Map(context.Background(), root, nil, cfg.RepoMap.BriefTokens)
		}
	}
	toolList = append(toolList, spawn)
	toolList = append(toolList, tools.NewReadArchive(store))
	// capability (card m6-4d): the tool runs a capability and blocks on
	// its Result. The closures capture l — assigned below, the loop is
	// built from this registry, so the tool cannot hold it at build time
	// — and conn. Publish mirrors jarvis-mq submit: it ensures the
	// task's reply consumer (m6-4b), creates cap.<name> on demand, and
	// publishes to <queue>.default.
	var l *loop.Loop
	toolList = append(toolList, &tools.CapabilityTool{
		// The artifacts root is under the job-store root — the same
		// root the op log paths are built from — so the file tools,
		// rooted at the job store, can read a Result's artifact paths.
		ArtifactsRoot: filepath.Join(agentjob.DataDir(), "artifacts"),
		Publish: func(ctx context.Context, cap string, m queue.Message) error {
			if err := l.EnsureCapConsumer(processCtx, m.WakeJob); err != nil {
				return err
			}
			q := queue.CapQueueName(cap)
			if err := conn.EnsureCapQueue(q); err != nil {
				return err
			}
			return conn.Publish(m, q+".default")
		},
		Wait: func(jobID, opID string, deadline time.Time) (<-chan queue.Result, func()) {
			return l.AttachCapResult(jobID, opID, deadline)
		},
	})
	// The external MCP servers (card m9-5e): every mcp.servers entry is
	// spawned over stdio, its advertised tools become ops tools prefixed
	// with the server name, and the clients ride on deps so shutdown
	// closes them. A server that cannot be spawned, fails the handshake
	// or fails tools/list is logged and skipped — a dead MCP server never
	// stops loopd.
	var mcpClients []mcp.ToolCaller
	for _, srv := range cfg.MCP.Servers {
		client, err := mcp.NewStdioClient(srv)
		if err != nil {
			log.Printf("loopd: mcp server %s: %v", srv.Name, err)
			continue
		}
		mcpTools, err := mcp.NewAdapter(srv.Name, client).Tools(processCtx)
		if err != nil {
			client.Close()
			log.Printf("loopd: mcp server %s: %v", srv.Name, err)
			continue
		}
		toolList = append(toolList, mcpTools...)
		mcpClients = append(mcpClients, client)
		log.Printf("loopd: mcp server %s: %d tool(s) wired", srv.Name, len(mcpTools))
	}

	reg := ops.NewRegistry(toolList...)

	// The hooks (card ELR-132, M4.9c): the .claude/settings.json of the
	// task workdir — the daemon's own working directory, the checkout
	// the daemon runs from — is loaded once at start. A missing file
	// leaves the hooks off; a file that does not parse fails the start,
	// like any other config error. Hook commands run with the daemon's
	// environment, the known secret values redacted like any other tool
	// output, and a default 60s timeout so a hung hook cannot hold its
	// tick forever.
	workdir, werr := os.Getwd()
	if werr != nil {
		return deps{}, fmt.Errorf("loopd: workdir: %w", werr)
	}
	hookSettings, herr := hooks.LoadSettings(filepath.Join(workdir, ".claude", "settings.json"))
	if herr != nil {
		return deps{}, herr
	}
	hookEnv := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		hookEnv = append(hookEnv, red.Apply(kv))
	}
	hooksRunner := &hooks.Runner{
		Settings:       hookSettings,
		Dir:            workdir,
		Env:            hookEnv,
		DefaultTimeout: 60 * time.Second,
	}

	runner, _, err := buildRunner(reg, cfg)
	if err != nil {
		return deps{}, err
	}
	// The broker carries the event stream (card ELR-96) and the loop's
	// approval events (card ELR-115): the loop publishes through
	// Deps.Publish, and the API redacts the data on the way out.
	broker := api.NewBroker(64)
	// The loop's scheduling Params (card m5-4d) are built once, from the
	// config's sched section, and handed to the loop as loop.Deps.Params
	// (card m5-5e): chatPreempt reads them to decide whether a chat may
	// take a slot back from a running tick. A zero Params (nil Priorities)
	// would mean "never preempt", so this is what makes chat preemption
	// possible at all.
	params := sched.FromConfig(cfg)
	// The reviewer's instruction text (card l1-7-review-instructions,
	// wired by L1.8): the instructions.Load pattern over the review
	// instruction file of the daemon's checkout plus the CLAUDE.md /
	// AGENTS.md of the review child's own workdir, run through the same
	// redactor as everything else. The loop calls it once per review job
	// and keeps the result, so a later edit of the file cannot change a
	// running review's prefix.
	reviewFile := filepath.Join(workdir, "runtime", "instructions", "review.md")
	reviewInstr := func(childWorkdir string) (string, error) {
		return instructions.Load([]string{reviewFile}, childWorkdir, red)
	}
	// The measured-rate table (card L3.4, wired by L3.7): the loop
	// records every chat stream it runs into it (Deps.Rates, card L3.6)
	// and the overview's models hook reads it for ModelInfo.TPS. alpha
	// is config.rate_alpha (default 0.3); NewRates normalizes it.
	rates := sched.NewRates(cfg.RateAlpha)

	// publishLoopEvent is the loop's event fan-out (card m9-2a): the SSE
	// broker always, the durable loop.events queue when it is on. The
	// loop's deps and the plane comment wake below share it, so a Plane
	// comment reaches Plane's own view of the card the same way an API
	// message does.
	publishLoopEvent := func(jobID, typ string, data map[string]string) {
		var raw []byte
		if data != nil {
			raw, _ = json.Marshal(data)
		}
		broker.Publish(api.Event{Type: typ, JobID: jobID, Data: raw})
		if publishDurable != nil {
			publishDurable(jobID, typ, "", data)
		}
	}

	l = loop.New(loop.Deps{
		Engine: eng,
		Slots:  mgr,
		Rates:  rates,
		// The review backend (card l1-6-review-engine, wired by L1.8):
		// the engines entry cfg.ReviewModel names, both nil when
		// ReviewModel is empty — review children then tick on the
		// primary Engine/Slots pair above.
		ReviewEngine: reviewEng,
		ReviewSlots:  reviewSlots,
		// Devices and ModelReg (card m6-5d) let the loop run a task's model
		// on the device its registry entry names; empty Devices means every
		// tick uses the legacy Engine/Slots pair above.
		Devices:  devices,
		ModelReg: modelReg,
		Runner:   runner,
		Registry: reg,
		Store:    store,
		// Cutover: the claim path creates worktrees for store-ingested
		// loop jobs (chat, queue), which arrive without one — the API
		// submit path had the only creation before. Base is the ref the
		// deploy sets (workspace.base, default HEAD).
		NewWorkspace: func(ctx context.Context, jobID, branch, base string) (string, error) {
			return workspaceManager().Create(ctx, jobID, branch, base)
		},
		WorkspaceBase: cfg.Workspace.Base,
		// Memory is the fix-memory record store (card L2.5): nil when
		// fix memory is off, so the loop injects no hints.
		Memory: fixMem,
		Config: cfg,
		// Model is the registry id of the brain the daemon drives
		// (card m6-2k): its suspend marker in the store gates the
		// loop's ticks, and the API's /v1/models/{id} routes act on it.
		Model:  cfg.Engine.Model,
		Params: params,
		// Sched carries the same priorities the queue page reports
		// (card m5-6k): Loop.Queue runs sched.Explain over it, so the
		// daemon's GET /v1/queue shows the order the loop decides by.
		Sched:   params,
		Now:     time.Now,
		Metrics: m,
		Redact:  red.Apply,
		Hooks:   hooksRunner,
		// Conn is the broker connection the loop's per-task cap consumer
		// (card m6-4b) consumes capability Results on; nil when the
		// broker was unreachable at start (card m6-4d), in which case a
		// capability op fails with EnsureCapConsumer's clear error.
		Conn: conn,
		// ClaimAllowed is the claim gate (card loopd-doorbell-claim):
		// Step claims only on a doorbell, the loop_claim_poll timeout or
		// a finished task — the three triggers claimGateState joins.
		ClaimAllowed: claimState.allow,
		// Publish is the loop's event fan-out (card m9-2a): the SSE
		// broker always, the durable loop.events queue when it is on.
		// (The deps value is not built yet — the loop is — so the closure
		// captures the two pieces directly.)
		Publish: publishLoopEvent,
		// Catalog (card m9-4g, M9.4g): the capability catalog text the
		// router's brain classify prompts with at the first tick of an
		// ambiguous job. "" when the toolbox is missing or wedged, so a
		// failed catalog never blocks a tick.
		Catalog: defaultCatalog,
		// Instructions (card ELR-130, wired for the cutover): the
		// configured instruction files — instruction_files, e.g.
		// docs/agent-loop.md, the loop-edition agent brief — plus the
		// task worktree's CLAUDE.md / AGENTS.md open every root task's
		// prompt. nil before the cutover left every prompt at the fixed
		// system message.
		Instructions: func(workdir string) (string, error) {
			return instructions.Load(cfg.InstructionFiles, workdir, red)
		},
		// ReviewInstructions (card l1-7-review-instructions, wired by
		// L1.8): the reviewer's own instruction text opens a review or
		// fix child's conversation instead of the builder's.
		ReviewInstructions: reviewInstr,
		// SnapshotWaiting (card m7-2f): the loop tells the tier store
		// when a job parks on the owner's approval and when the approval
		// is decided, so the budget evicts a waiting task's snapshot
		// before less recently used ones. nil when tiering is off.
		SnapshotWaiting: waitingHook,
	})
	// chat is the API's Deps.Chat (card m5-5i): it calls the loop's Chat
	// and maps loop.ErrChatBusy to api.ErrChatBusy, wrapped with %w so the
	// API's errors.Is(err, api.ErrChatBusy) matches and answers 503 +
	// Retry-After. Everything else passes through as a 502.
	chat := func(ctx context.Context, class string, req engine.ChatRequest, emit func(engine.Chunk) error) error {
		if _, err := l.Chat(ctx, class, req, emit); err != nil {
			if errors.Is(err, loop.ErrChatBusy) {
				return fmt.Errorf("loopd: chat busy: %w", api.ErrChatBusy)
			}
			return err
		}
		return nil
	}

	// The suspend/resume adapter (card m6-2k): the API's
	// /v1/models/{id} routes act on the model this loop drives. The
	// grace is the config's suspend_grace_ms — the API passes -1 when
	// the request carries no grace_ms, and the adapter substitutes it.
	suspender := &loopSuspender{
		l:     l,
		id:    cfg.Engine.Model,
		grace: time.Duration(cfg.SuspendGraceMs) * time.Millisecond,
	}
	// The marker survives a restart (it lives in the store): when the
	// daemon comes back with its model still suspended, it stays so —
	// nothing is resumed, the log line tells the owner the ticks are
	// held (card m6-2k).
	if l.Suspended() {
		log.Printf("loopd: model %s is suspended; ticks are held", cfg.Engine.Model)
	}

	// The plane comment wake (chat-first card C4) is now whole: publish
	// user.message on the loop's fan-out — the event the API emits for
	// the same message, and the one planesync mirrors back onto the card
	// — then let the loop apply lifecycle rule 6 and submit the job.
	wakeMu.Lock()
	wakeJob = func(jobID string) error {
		publishLoopEvent(jobID, queue.EvUserMessage, map[string]string{"source": "plane"})
		return l.HandleUserMessage(jobID)
	}
	wakeMu.Unlock()

	// The secrets store (card m9-6l): encrypted secret files under
	// secrets.dir, keyed by the 0600 key file. A store that will not
	// open does not kill the daemon — like the MCP clients above it is
	// logged and the /v1/secrets routes answer 503.
	var secStore *secrets.Store
	opened, secErr := secrets.New(cfg.Secrets.Dir, cfg.Secrets.KeyFile)
	if secErr != nil {
		log.Printf("loopd: secrets store: %v", secErr)
	} else {
		secStore = opened
	}

	return deps{
		store:          store,
		runner:         runner,
		broker:         broker,
		drainer:        api.NewDrainer(),
		redactor:       red,
		loop:           l,
		chat:           chat,
		chatMaxBytes:   int64(cfg.ChatMaxPromptBytes),
		metrics:        metrics,
		ownerDiscord:   cfg.OwnerDiscordID,
		slots:          mgr,
		claimGate:      claimGate,
		taskDone:       claimState.taskDone,
		reviewEngine:   reviewEng,
		reviewSlots:    reviewSlots,
		fixMemory:      fixMem,
		eng:            eng,
		rates:          rates,
		engineURL:      engineBaseURL(cfg),
		engineAPIKey:   vllmKey,
		engineState:    &engineState{http: &http.Client{Timeout: 10 * time.Second}},
		suspender:      suspender,
		tiersClose:     tiersClose,
		publishDurable: publishDurable,
		routes:         cfg.Routes,
		workspaceBase:  cfg.Workspace.Base,
		mcpClients:     mcpClients,
		secrets:        secStore,
		sessionTTL:     time.Duration(cfg.Loopd.SessionHours) * time.Hour,
	}, nil
}

// putMoELedger waits for the first successful engine Info and Puts the
// MoE adapter's two ledger holders (card l3-7-wire-docs) under the model
// ID the ledger already uses for the model — the model file the Info
// reports. It returns once the holders are in, or when ctx ends first
// (the daemon is going down, or the engine never came up).
func putMoELedger(ctx context.Context, l *ledger.Ledger, a *moe.Adapter) {
	for {
		info, err := a.Info(ctx)
		if err == nil {
			for _, h := range a.LedgerEntries(info.ModelFile, time.Now()) {
				l.Put(h)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(moeLedgerRetry):
		}
	}
}

// moeLedgerRetry is how long putMoELedger waits between Info attempts
// while the engine is down or still loading.
const moeLedgerRetry = 5 * time.Second

// defaultCatalog returns the capability catalog text the loop's router
// brain classify (card m9-4g) prompts with: the `jarvis-mq caps` listing,
// one line per capability — where it runs, the cost, the queue depth, the
// typical runtime. It mirrors internal/agentjob's defaultCapabilities: a
// non-zero exit still yields output (the depths print as "-" when the
// broker is down), so it returns "" only when the tool is missing or
// prints no catalog, and never blocks a tick on a wedged toolbox.
func defaultCatalog() string {
	bin := "/usr/local/bin/jarvis-mq"
	if _, err := os.Stat(bin); err != nil {
		bin = "jarvis-mq"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "caps").CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return "" // never block a tick on a wedged catalog
	}
	if err != nil && !strings.Contains(s, "where=") {
		return "" // missing tool or no catalog lines
	}
	return s
}

// run drives the daemon until ctx ends: it loads the token (failing to
// start when the file is unusable), serves the API on loopd.listen (the
// old LOOPD_ADDR env still overrides it), and runs the scheduler. On the
// way out it starts the drain, waits up to cfg.Loopd.ShutdownGraceSeconds
// for the running tick and its ops (the ones left are named in the log
// line), shuts the HTTP server down, and returns nil — main releases the
// lock and the process exits 0.
func run(ctx context.Context, cfg config.Config, d deps) error {
	token, err := api.LoadToken(cfg.Loopd.TokenFile)
	if err != nil {
		return fmt.Errorf("token: %w", err)
	}

	listen := cfg.Loopd.Listen
	if env := os.Getenv("LOOPD_ADDR"); env != "" {
		listen = env // the old env override (ELR-6) still wins.
	}

	// The runner's callbacks feed the event stream (card ELR-96): every
	// progress and done is published, and a done op feeds its result
	// back to the loop.
	l := d.loop
	d.runner.OnProgress = func(jobID, opID string) {
		d.publishEvent(queue.EvOpProgress, jobID, opID, nil)
	}
	d.runner.OnDone = func(jobID, opID string, res ops.Result) {
		d.publishEvent(queue.EvOpDone, jobID, opID, map[string]string{"status": res.Status})
		if err := l.HandleOpDone(jobID, opID, res); err != nil {
			log.Printf("loopd: HandleOpDone(%s, %s): %v", jobID, opID, err)
		}
		// A task loopd is running just ended (card loopd-doorbell-
		// claim): the claim gate's finished-task trigger fires, so the
		// next claim decision does not wait for the poll timeout.
		if d.taskDone != nil {
			d.taskDone()
		}
	}
	// The stall rule (card m8-5a) is config-driven: timeouts.stall_minutes
	// is how long a Class Long op may make no progress before the runner
	// kills it. 0 means the rule is off — a Long op runs until cancelled.
	d.runner.Stall = time.Duration(cfg.Timeouts.StallMinutes) * time.Minute

	// TLS (card m9-6n): when both loopd.tls_cert and loopd.tls_key are
	// set the listener is wrapped so /ui/ (and the API) are reachable
	// beyond localhost over HTTPS — Validate requires the pair for a
	// non-loopback listen. A bad pair fails startup with the pair's own
	// error; the login guard is unchanged either way.
	var tlsConf *tls.Config
	if cfg.Loopd.TLSCert != "" && cfg.Loopd.TLSKey != "" {
		pair, err := tls.LoadX509KeyPair(cfg.Loopd.TLSCert, cfg.Loopd.TLSKey)
		if err != nil {
			return fmt.Errorf("tls key pair: %w", err)
		}
		tlsConf = &tls.Config{Certificates: []tls.Certificate{pair}}
	}

	srv := &http.Server{Addr: listen, Handler: d.handler(token, listen)}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listen, err)
	}
	if tlsConf != nil {
		ln = tls.NewListener(ln, tlsConf)
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("loopd: serve: %v", err)
		}
	}()
	if tlsConf != nil {
		log.Printf("loopd listening on %s (tls)", listen)
	} else {
		log.Printf("loopd listening on %s", listen)
	}

	// The Discord approver (card ELR-115): when discord.approver is on,
	// the daemon follows its own event stream and asks the owner to
	// decide parked approvals with Approve and Deny buttons. The bot
	// credentials come from the same config the jarvis-discord CLI
	// reads; a misconfiguration keeps the approver off without taking
	// the daemon down.
	if cfg.Discord.Approver {
		loadDiscordEnvFile()
		ownerID := os.Getenv("DISCORD_OWNER_ID")
		if ownerID == "" {
			ownerID = cfg.OwnerDiscordID
		}
		disc, err := chat.NewDiscord(chat.Config{
			Token: os.Getenv("DISCORD_BOT_TOKEN"), OwnerID: ownerID,
		})
		if err != nil {
			log.Printf("loopd: discord approver: %v (stays off)", err)
		} else {
			go func() {
				defer disc.Close()
				port := listenPort(listen)
				a := &approver.Approver{
					LoopdURL: "http://127.0.0.1:" + port,
					Token:    token,
					OwnerID:  ownerID,
					Send:     discordSender{discord: disc, owner: ownerID},
					// The link lands on the owner's phone, not on the
					// box: the box's LAN address, never localhost.
					LinkBase: "http://111.1.2.27:" + port,
				}
				if err := a.Run(ctx); err != nil && ctx.Err() == nil {
					log.Printf("loopd: approver: %v", err)
				}
			}()
			log.Printf("loopd: discord approver on (port %s)", listenPort(listen))
		}
	}

	// The scheduler: one tick at a time. When Step reports no work it
	// sleeps the idle the loop has measured (floored so a fresh daemon
	// does not busy-spin), and it stops starting ticks once the drain
	// has begun — a tick already running finishes and checkpoints
	// (ELR-97).
	var tickRunning atomic.Bool
	go func() {
		for {
			if ctx.Err() != nil || d.drainer.Draining() {
				return
			}
			tickRunning.Store(true)
			ran, err := l.Step(ctx)
			tickRunning.Store(false)
			if err != nil {
				log.Printf("loopd: step: %v", err)
			}
			if ran {
				d.broker.Publish(api.Event{Type: "tick"}) // end of the tick.
				continue
			}
			s := idleSleep(l.IdleWhileReady())
			// The claim gate's wake (card loopd-doorbell-claim): a
			// dispatch doorbell arriving during the sleep ends it, so
			// the claim happens when the doorbell says work arrived,
			// not at the next poll. A nil channel (no gate) never
			// fires — the sleep runs to its timeout as before.
			var wake <-chan struct{}
			if d.claimGate != nil {
				wake = d.claimGate.WaitCh()
			}
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-time.After(s):
			}
		}
	}()

	<-ctx.Done()

	// SIGTERM: stop taking new work, then wait for the running tick and
	// its ops to finish within the grace period.
	d.drainer.Begin()
	gctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Loopd.ShutdownGraceSeconds)*time.Second)
	left := d.drainer.Wait(gctx, func() []string {
		running := d.runner.Running()
		if tickRunning.Load() {
			running = append([]string{"tick"}, running...)
		}
		return running
	})
	cancel()
	if len(left) > 0 {
		log.Printf("loopd: shutdown deadline reached; still running: %v", left)
	}

	// The loop has stopped, so no more snapshots are written: drain the
	// tier store's write-behind, flushing the last copies to disk before
	// exit (card m7-1i).
	if d.tiersClose != nil {
		d.tiersClose()
	}

	// The external MCP servers loopd spawned are closed before exit, so
	// no server process outlives the daemon (card m9-5e).
	for _, c := range d.mcpClients {
		if err := c.Close(); err != nil {
			log.Printf("loopd: mcp client close: %v", err)
		}
	}

	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := srv.Shutdown(sctx); err != nil {
		log.Printf("loopd: server shutdown: %v", err)
	}
	scancel()
	d.broker.Close()
	return nil
}

// handler is the daemon's root handler: the API's guarded mux, the
// loop's private /metrics registry (the skeleton's route, kept), and the
// web shell at /ui/ (card ELR-129, M4.8f) — the pages, reading the API
// through the daemon's own loopback listener, so the browser never holds
// the bearer token. Access is web's session guard (card m9-6m): loopback
// passes, a browser beyond loopback signs in at /ui/login with the token
// and carries the session cookie, X-Forwarded-For is refused. The API's
// Guard still protects /v1. The overview's hooks (card
// ELR-125) are nil when the deps carry no slot manager or engine — a
// test-built deps does — so the endpoints answer empty lists instead of
// panicking. The MCP server role (card m9-5h) is mounted at POST /mcp
// under the same bearer-token guard as /v1.
func (d deps) handler(token, listen string) http.Handler {
	root := http.NewServeMux()
	root.Handle("GET /metrics", promhttp.HandlerFor(d.metrics, promhttp.HandlerOpts{}))
	root.Handle("/ui/", web.New(web.NewHTTPClient("http://127.0.0.1:"+listenPort(listen), token, nil), token, d.sessionTTL))
	var slotsFn func() map[int]string
	if d.slots != nil {
		slotsFn = d.slots.Warm
	}
	var modelsFn func(ctx context.Context) []api.ModelInfo
	var alertsFn func() []api.Alert
	if d.engineState != nil {
		modelsFn = d.engineModels
		alertsFn = d.engineAlerts
	}
	// Queue serves GET /v1/queue with the ready order the loop decides by
	// (card m5-6k): the loop's Queue over its own Sched and the free slots
	// the slot manager reports. It is a *loop.Loop method, so it is set
	// only when the loop is a real loop (and a slot manager is present);
	// the fakeLoop-based tests leave it nil, and the API then answers an
	// empty queue.
	var queueFn func() ([]sched.Entry, error)
	if lp, ok := d.loop.(*loop.Loop); ok && d.slots != nil {
		queueFn = func() ([]sched.Entry, error) {
			return lp.Queue(d.freeSlots())
		}
	}
	// submit is the function POST /v1/tasks runs; the MCP server's submit
	// tool (card m9-5h) calls the same one, so a task submitted over MCP
	// takes the same workspace and routing path as one over HTTP.
	submit := api.NewSubmit(d.store, workspaceManager(), d.routes, d.workspaceBase, d.loop.Submit)
	// The MCP server role (card m9-5h): the three tools the server
	// advertises at POST /mcp, wired to the same store, submit function
	// and approval callback the API's Deps get. The Guard runs before the
	// handler, so /mcp needs the bearer token exactly like /v1.
	mcpTools := (&mcp.LoopdDeps{
		Store:             d.store,
		Submit:            submit,
		OnApprovalDecided: d.loop.HandleApprovalDecided,
	}).Tools()
	root.Handle("POST /mcp", api.Guard(token, mcp.NewServer("loopd", version, mcpTools...)))
	// history is the finished-jobs feed GET /v1/history serves (card
	// m9-6c): the store's done and failed jobs, most recent first.
	historyFn := func(limit int) (api.History, error) {
		return api.HistoryFromStore(d.store, limit)
	}
	// connsFn is the topology feed GET /v1/connections serves (card
	// m9-6e): loopd itself, the configured engine, the workspace root,
	// the job store and one node per broker subscriber, each linked back
	// to loopd. The plugin node's Detail carries the broker SubInfo
	// counters in the "<events> events, <dropped> dropped" shape the
	// Plugins page (card m9-6e) parses back into its table.
	connsFn := func() api.Conns {
		var cc api.Conns
		add := func(n api.ConnNode) {
			cc.Nodes = append(cc.Nodes, n)
			cc.Edges = append(cc.Edges, api.Edge{From: "loopd", To: n.ID})
		}
		add(api.ConnNode{ID: "loopd", Type: "loopd", Name: version})
		if d.engineState != nil && d.engineURL != "" {
			models := d.engineModels(context.Background())
			add(api.ConnNode{ID: "engine", Type: "engine", Name: d.engineURL,
				Detail: fmt.Sprintf("%d models", len(models))})
		}
		if d.broker != nil {
			for _, s := range d.broker.Subs() {
				add(api.ConnNode{ID: "plugin-" + s.ID, Type: "plugin", Name: s.ID,
					Detail:    fmt.Sprintf("%d events, %d dropped", s.Events, s.Dropped),
					Since:     s.Since,
					LastEvent: s.LastEvent})
			}
		}
		add(api.ConnNode{ID: "workspace", Type: "workspace", Name: workspaceManager().Root})
		if d.store != nil {
			add(api.ConnNode{ID: "store", Type: "store", Name: agentjob.DataDir()})
		}
		return cc
	}
	root.Handle("/", api.New(api.Deps{
		Store:             d.store,
		Runner:            d.runner,
		Redactor:          d.redactor,
		Token:             token,
		Version:           version,
		Submit:            submit,
		Submitter:         d.loop.Submit,
		Broker:            d.broker,
		Drainer:           d.drainer,
		OwnerDiscordID:    d.ownerDiscord,
		OnApprovalDecided: d.loop.HandleApprovalDecided,
		OnUserMessage:     d.loop.HandleUserMessage,
		Slots:             slotsFn,
		Models:            modelsFn,
		Alerts:            alertsFn,
		Chat:              d.chat,
		ChatMaxBytes:      d.chatMaxBytes,
		Queue:             queueFn,
		// History is the finished-jobs feed (card m9-6c): GET
		// /v1/history serves the store's done and failed jobs.
		History: historyFn,
		// Conns is the topology feed (card m9-6d/6e): GET
		// /v1/connections serves the graph the Connections and
		// Plugins pages render.
		Conns: connsFn,
		// ConfigPath is the file loopd loaded its config from (card
		// m9-6i): GET /v1/config serves it with a parse-and-validate
		// verdict, POST /v1/config replaces it once the posted yaml
		// validates.
		ConfigPath: configPath(),
		// Secrets is loopd's secrets store (card m9-6l): the
		// /v1/secrets routes list, add and remove through it and
		// never return a value. Nil when the store did not open.
		Secrets: d.secrets,
		// Suspender adapts the loop to the API (card m6-2k); nil in
		// fakeLoop-based deps answers 503 on the model routes.
		Suspender: d.suspender,
		// PublishEvent is the API's own event fan-out (card m9-2a):
		// task.submitted from POST /v1/tasks and user.message from POST
		// /v1/tasks/{id}/messages take the same two streams as the
		// loop's events.
		PublishEvent: func(typ, jobID string, data map[string]string) {
			d.publishEvent(typ, jobID, "", data)
		},
	}).Handler())
	return root
}

// freeSlots is the number of slots the scheduler may start a tick in
// right now (card m5-6k): the configured slots minus the ones a running
// tick holds. The slot manager's Resident report is the source for both
// halves — it has one entry per configured slot, and Running is true
// while the slot runs a tick (its holder is set) — so the configured
// count is len of the same list and no config is needed here. A nil
// manager (a test-built deps) has no slots, so it answers 0.
func (d deps) freeSlots() int {
	if d.slots == nil {
		return 0
	}
	free := 0
	for _, r := range d.slots.Resident() {
		if !r.Running {
			free++
		}
	}
	return free
}

// engineModels is the overview's models hook (card ELR-125, M4.8b): it
// reads GET <engine url>/v1/models — the OpenAI-compatible list llama.cpp
// serves — and names each model with the slot it is loaded in (0: the
// list carries no slot of its own), filled with the model's measured
// tokens per second from the rate table (card l3-7-wire-docs; 0 — the
// field omits — when unmeasured). An unreachable engine, or an
// unparseable reply, answers the empty list and records the error, which
// engineAlerts then reports.
func (d deps) engineModels(ctx context.Context) []api.ModelInfo {
	var raw struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.engineURL+"/v1/models", nil)
	if err != nil {
		d.engineState.setErr(err)
		return []api.ModelInfo{}
	}
	if d.engineAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+d.engineAPIKey)
	}
	resp, err := d.engineState.http.Do(req)
	if err != nil {
		d.engineState.setErr(err)
		return []api.ModelInfo{}
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		d.engineState.setErr(err)
		return []api.ModelInfo{}
	}
	d.engineState.setErr(nil)
	out := make([]api.ModelInfo, 0, len(raw.Data))
	for _, m := range raw.Data {
		info := api.ModelInfo{Name: m.ID, Slot: 0}
		// The measured rate (card l3-7-wire-docs): the per-model tokens
		// per second the loop records (Deps.Rates), 0 — the field
		// omits — while the model has no samples. The table is keyed by
		// the model ID, the same /v1/models id this list reports.
		if d.rates != nil {
			if tps, ok := d.rates.Get(m.ID); ok {
				info.TPS = tps
			}
		}
		out = append(out, info)
	}
	return out
}

// readEngineAPIKey reads the Bearer credential for the OpenAI-compatible
// engine from engine.vllm_api_key_file, trimmed of the trailing newline
// key files conventionally carry. It returns "" when the path is unset
// (the plain vLLM case: no credential), and fails when the path is set
// but unreadable — a missing key file is a config error, not something
// to paper over with an anonymous request that would 401 later.
func readEngineAPIKey(cfg config.Config) (string, error) {
	if cfg.Engine.VLLMAPIKeyFile == "" {
		return "", nil
	}
	b, err := os.ReadFile(cfg.Engine.VLLMAPIKeyFile)
	if err != nil {
		return "", fmt.Errorf("read engine.vllm_api_key_file: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// newVLLMClient builds the vllm client for url with the API key; it is
// the injected seam buildPrimaryEngine tests drive.
func newVLLMClient(url, apiKey string) *vllm.Client {
	c := vllm.New(url)
	c.APIKey = apiKey
	return c
}

// buildPrimaryEngine returns the engine the daemon drives: the
// OpenAI-compatible vllm client over engine.vllm_url (the Strata case;
// apiKey is the Bearer credential readEngineAPIKey found, empty for an
// unauthenticated server) when the URL is set, and the llama.cpp client
// otherwise — the unchanged default. vllmNew is the constructor seam,
// not used on the llama.cpp path.
func buildPrimaryEngine(cfg config.Config, apiKey string, vllmNew func(url, apiKey string) *vllm.Client) (engine.Engine, error) {
	if cfg.Engine.VLLMURL != "" {
		return vllmNew(cfg.Engine.VLLMURL, apiKey), nil
	}
	return llamacpp.New(cfg.Engine.URL).WithMLock(cfg.Engine.MLock), nil
}

// engineBaseURL is the base URL the overview probes (card ELR-125): the
// selected engine's — engine.vllm_url when the OpenAI-compatible
// backend is wired, engine.url otherwise.
func engineBaseURL(cfg config.Config) string {
	if cfg.Engine.VLLMURL != "" {
		return cfg.Engine.VLLMURL
	}
	return cfg.Engine.URL
}

// engineAlerts is the overview's alerts hook (card ELR-125, M4.8b): it
// reports the last failed /v1/models fetch as "engine unreachable" — the
// only alert the daemon adds; the built-ins are computed by the API
// itself.
func (d deps) engineAlerts() []api.Alert {
	if err := d.engineState.getErr(); err != nil {
		return []api.Alert{{Level: "error", Text: "engine unreachable"}}
	}
	return nil
}

// setErr records the last engine error (nil clears it).
func (e *engineState) setErr(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.err = err
}

// getErr returns the last engine error (nil when the engine answered).
func (e *engineState) getErr() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

// workspaceManager builds the task worktree manager (card ELR-104,
// M4.2d): the worktrees live under the job store — the one directory
// the container mounts, so they survive a restart — and are cut from
// the repo at $LOOPD_REPO. Since the shared-mainline J3 that is the
// bare store /var/lib/jarvis/repos/ai-agent-build.git (kept fresh by
// jarvis-repo-refresh.timer), not the working checkout, and the
// worktrees are cut from workspace.base (origin/main), which resolves
// in the store; the checkout's HEAD would not.
func workspaceManager() *workspace.Manager {
	return &workspace.Manager{
		Repo: os.Getenv("LOOPD_REPO"),
		Root: filepath.Join(agentjob.DataDir(), "workspaces"),
	}
}

// discordSender is the approver.Sender over the Discord button path the
// jarvis-discord CLI uses (card ELR-115): chat.Discord.Ask sends the
// question with the buttons and blocks until the owner presses one —
// the chat handler ignores presses by anyone else — so the press it
// reports is always the owner's.
type discordSender struct {
	discord *chat.Discord
	owner   string
}

// Ask implements approver.Sender.
func (s discordSender) Ask(ctx context.Context, text string, buttons []string) (string, string, error) {
	choice, err := s.discord.Ask(ctx, text, buttons)
	return choice, s.owner, err
}

// listenPort is the port the listen address serves on: the approver
// dials the API there, and the links it posts point at it.
func listenPort(listen string) string {
	if _, port, err := net.SplitHostPort(listen); err == nil && port != "" {
		return port
	}
	return "9110"
}

// loadDiscordEnvFile is the jarvis-discord CLI's config fallback
// (card ELR-115): the KEY=value lines of $JARVIS_DISCORD_ENV (default
// ~/.config/jarvis/discord.env) fill the env vars that are not set yet.
func loadDiscordEnvFile() {
	path := os.Getenv("JARVIS_DISCORD_ENV")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".config", "jarvis", "discord.env")
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || strings.HasPrefix(line, "#") || os.Getenv(k) != "" {
			continue
		}
		os.Setenv(k, strings.Trim(strings.TrimSpace(v), `"'`))
	}
}

// storeJobs is the slot.Jobs view over the agent job store: the slot
// manager reads a job's recorded slot state and writes back the warm slot
// and the snapshot it assigns (card ELR-34; the same adapter loopctl
// uses).
type storeJobs struct{ store *agentjob.Store }

// Get returns the job's recorded slot state.
func (j storeJobs) Get(id string) (slot.JobState, error) {
	job, err := j.store.Get(id)
	if err != nil {
		return slot.JobState{}, err
	}
	js := slot.JobState{
		ID:      id,
		Running: job.Status == agentjob.Running,
		Tokens:  job.Tokens,
	}
	if job.Snapshot != nil {
		js.Snapshot = job.Snapshot.File
		js.SnapshotFingerprint = job.Snapshot.Fingerprint
	}
	return js, nil
}

// SetSnapshot records the snapshot the job's cache was saved to.
func (j storeJobs) SetSnapshot(id, file, fingerprint string, tokens int) error {
	job, err := j.store.Get(id)
	if err != nil {
		return err
	}
	job.Snapshot = &agentjob.SnapshotRef{File: file, Fingerprint: fingerprint, Tokens: tokens}
	job.Tokens = tokens
	return j.store.SetStatus(id, job.State)
}

// SetWarmSlot records the slot the job's cache is warm in; nil clears it.
func (j storeJobs) SetWarmSlot(id string, s *int) error {
	job, err := j.store.Get(id)
	if err != nil {
		return err
	}
	job.WarmSlot = s
	return j.store.SetStatus(id, job.State)
}

// brokerWaitDefault is how long dialBroker retries the broker dial before
// loopd starts broker-less. A stack restart brings RabbitMQ up tens of
// seconds after loopd's container starts; the old one-shot dial left
// loopd degraded for as long as it stayed up — no capability tool, no
// loop.events publisher or consumer, no plane.inbound consumer (the
// 2026-12-17 incident: two hours of it, the capability tool silently
// off while the GPU workers sat idle). The compose file also holds
// loopd behind rabbitmq's healthcheck; this wait is the in-process half
// for hosts that do not use compose ordering.
const brokerWaitDefault = 180 * time.Second

// brokerRetryInterval is the pause between dial attempts in dialBroker.
const brokerRetryInterval = 5 * time.Second

// brokerWait reads LOOPD_BROKER_WAIT (a Go duration): how long the
// startup dial retries before loopd gives up and runs degraded. Empty or
// unparsable = the default; <= 0 = a single attempt, the pre-fix
// behavior, for operators who want the degraded start immediately.
func brokerWait() time.Duration {
	v := os.Getenv("LOOPD_BROKER_WAIT")
	if v == "" {
		return brokerWaitDefault
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Printf("loopd: LOOPD_BROKER_WAIT %q unparsable (%v), using %v", v, err, brokerWaitDefault)
		return brokerWaitDefault
	}
	return d
}

// dialBroker dials the broker, retrying every brokerRetryInterval until
// wait has elapsed or ctx ends. It returns the error of the last attempt
// when the deadline passes, so main logs the reason it stayed degraded.
// A unit with NO broker URL configured is not a race to win: it fails on
// the first attempt (the pre-wait behavior — loopd deliberately runs
// without a broker there, and the tests start it that way).
func dialBroker(ctx context.Context, wait time.Duration) (*queue.Conn, error) {
	if wait <= 0 {
		return queue.NewConn()
	}
	if _, err := queue.ResolveURL(); err != nil {
		return queue.NewConn() // fails fast with the not-configured error
	}
	start := time.Now()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	retry := time.NewTicker(brokerRetryInterval)
	defer retry.Stop()
	var lastErr error
	for attempt := 0; ; attempt++ {
		c, err := queue.NewConn()
		if err == nil {
			if attempt > 0 {
				log.Printf("loopd: connected to broker after %d retries (%v)", attempt, time.Since(start).Round(time.Second))
			}
			return c, nil
		}
		lastErr = err
		if attempt == 0 {
			log.Printf("loopd: broker not reachable yet, retrying every %s for %s: %v", brokerRetryInterval, wait, err)
		}
		select {
		case <-ctx.Done():
			return nil, lastErr
		case <-timer.C:
			return nil, fmt.Errorf("no broker after %v: %w", wait, lastErr)
		case <-retry.C:
		}
	}
}
