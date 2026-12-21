// Package loop runs the jobs whose driver is "loop" (ELR-1, M3.4, cards
// ELR-29/ELR-30/ELR-31): one tick at a time, interleaving the ready jobs
// so that a job waiting on a slow tool call does not hold its engine slot
// while it waits — the whole point of the project (gate_test.go proves it).
//
// Card m3-4a wrote the API stub and the skipped Gate A test; card m3-4b
// added the tick (tick.go). Card m3-4c implemented Submit, HandleOpDone
// and Step and deleted the test's Skip: Submit keeps a FIFO of ready job
// ids and records the job's instructions as the conversation log's first
// message; HandleOpDone records a finished op (spilling a big result to a
// file), appends the tool message, and re-submits the job when every op
// of it is done; Step runs at most one tick for the first ready job,
// enforcing the tick and token budgets, and accounts the time the list
// sat non-empty with no tick running.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/fixmem"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/hooks"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lifecycle"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
)

// DeviceSet is one device's engine and slot set (card m6-5a).
type DeviceSet struct {
	Engine engine.Engine
	Slots  *slot.Manager
}

// Deps are the loop's collaborators: the model backend, the slot manager
// that assigns engine slots to ticks, the runner that executes tool calls
// outside the model, the registry of the tools the model may call, the
// job store, the runtime config, the clock, and the metrics (a nil
// *Metrics records nothing).
type Deps struct {
	Engine engine.Engine
	Slots  *slot.Manager
	// Devices holds one engine and one slot manager per registered
	// device (card m6-5b): a tick on a model that names a device runs
	// on that device's set, so tasks on different devices tick on
	// their own engines with their own slots.
	Devices  map[string]DeviceSet // device id -> set; empty = the legacy single Engine/Slots
	Runner   *ops.Runner
	Registry *ops.Registry
	// ReviewEngine and ReviewSlots are the review backend (card
	// l1-6-review-engine): a review child (Spec.IsReview) or a fix
	// child (Spec.IsReviewFix) ticks on this engine and these slots
	// when both are set and ReviewEngine.Health reports it serving, so
	// a review runs on a different model than the build it judges.
	// Both nil (the default) means review work runs on the primary
	// Engine/Slots pair, as before; a review job whose review engine
	// is unhealthy falls back to the primary for that tick — the
	// review still runs, in a fresh context, on the same model. The
	// two belong together: ReviewSlots is the slot manager built on
	// ReviewEngine, so the snapshot fingerprints each manager compares
	// are that engine's own Info and a review snapshot never restores
	// into the primary's slots.
	ReviewEngine engine.Engine
	ReviewSlots  *slot.Manager
	// Rules is the permission set the loop consults before every op
	// (card ELR-107): perm.Decide runs the call, refuses it, or parks it
	// for an approval. Empty rules leave the workspace and guard checks
	// as the only gate.
	Rules perm.Rules
	Store *agentjob.Store
	// NewWorkspace creates the worktree for a store-claimed loop job
	// that arrived without one (the cutover: only the API submit path
	// used to create worktrees, so a chat-ingested loop job would run
	// its ops in the daemon's cwd). It is called with the job ID, the
	// branch (the spec's, or loop/<id>) and the base ref; nil leaves
	// claim-path jobs without a worktree, as before.
	NewWorkspace func(ctx context.Context, jobID, branch, base string) (string, error)
	// WorkspaceBase is the ref store-claimed worktrees are cut from;
	// empty means HEAD.
	WorkspaceBase string
	// Memory is the fix-memory record store (card L2.2): nil = the loop
	// keeps no memory and injects no hints.
	Memory *fixmem.Store
	Config config.Config
	// Params carries the preemption rules chatPreempt consults to take a
	// slot back from a running tick (card m5-5e). A zero value — in
	// particular a nil Priorities map — means "never preempt", so a loop
	// built without it behaves as before.
	Params sched.Params
	// Sched carries the ready-queue priorities Queue reports (card m5-6e):
	// the order of the ready list, with a reason per position, from the
	// same inputs the loop orders by. A zero value — in particular a nil
	// Priorities map — means no priorities: every class counts base 0,
	// and the order is the ready age.
	Sched sched.Params
	// Rates is the measured-rate table the loop feeds (card L3.6): after
	// every chat stream it runs, the serving model's measured tokens per
	// second land here via Note. nil = no recording; callers that do not
	// set it are unchanged.
	Rates   *sched.Rates
	Now     func() time.Time
	Metrics *Metrics
	// Redact scrubs secrets from a finished op's output and error
	// before they are stored or shown (card ELR-91); nil means no
	// redaction.
	Redact func(string) string

	// Publish emits a loop event for a job (card ELR-110, data added in
	// ELR-115): the approval sweep publishes "approval.reminder" and the
	// park step publishes "approval.requested", each carrying the
	// approval id, its hash and a one-line request summary in data, so a
	// watcher can surface them. nil = no events are emitted.
	Publish func(jobID, typ string, data map[string]string)

	// Instructions builds the instruction text (card ELR-130, M4.9a)
	// that opens every root task's prompt as its first system message:
	// the configured instruction files plus the CLAUDE.md / AGENTS.md
	// of the job's working directory. The loop calls it once per job
	// and keeps the result (see Loop.instrText), so a later edit of one
	// of the files cannot change a running task's prefix. nil = the
	// prompt starts with the fixed system message, as before.
	Instructions func(workdir string) (string, error)

	// ReviewInstructions builds the reviewer's instruction text (card
	// l1-7-review-instructions) that opens a review child's (Spec.
	// IsReview) or a fix child's (Spec.IsReviewFix) conversation as its
	// first system message — the reviewer's own rules (the verdict
	// protocol and the house rules of the worktree), instead of the
	// builder's instruction text from Instructions. The loop calls it
	// once per review job and keeps the result with it, so a later edit
	// of the files cannot change a running review's prefix. nil = review
	// work runs with the normal Instructions, as before.
	ReviewInstructions func(workdir string) (string, error)

	// Catalog returns the capability catalog text the router's brain
	// classify (card m9-4g, M9.4g) puts in its prompt at the first tick
	// of an ambiguous job — the `jarvis-mq caps` listing, one line per
	// capability. cmd/loopd wires a default that runs the tool and
	// returns "" when it fails; a nil Catalog means the classify step
	// is not wired (tests, loopctl) and the tick never asks the brain
	// to classify.
	Catalog func() string

	// Hooks runs the .claude/settings.json hook commands a tick
	// triggers (card ELR-132, M4.9c): a PreToolUse hook may stop a tool
	// call before it starts, and a Stop hook may hold a task back from
	// the finish step (its blocks are capped by Config.MaxStopBlocks).
	// nil = no hooks; the loop runs as before.
	Hooks *hooks.Runner

	// Model is the registry id of the model this loop drives (card
	// m6-2c): while it is suspended (Store.ModelSuspended), Step starts
	// no tick and parks the ready jobs on the model. "" means the loop
	// is never suspended.
	Model string

	// ModelReg is the model registry (config/models.yaml): backendFor
	// (card m6-5b) reads the model's entry to find the device that
	// serves it, and resolves the device's set from Deps.Devices. nil =
	// no device resolution: every tick runs on the loop's own Engine
	// and Slots.
	ModelReg *registry.File

	// Conn is the broker connection; nil where no capability is used
	// (tests). EnsureCapConsumer (card m6-4b) consumes the task's
	// capability Results from taskreplies.<job-id> on it.
	Conn *queue.Conn

	// ClaimAllowed gates the scheduler's ClaimNext call (card
	// loopd-doorbell-claim): when set and it returns false, Step reports
	// no work and claims nothing — loopd claims only on a doorbell, the
	// loop_claim_poll timeout or a finished task (the rule lives in
	// cmd/loopd). nil claims as before.
	ClaimAllowed func() bool

	// StarveGrace bounds the local-lane yield gates in Step: a job that
	// has waited in the ready list this long ticks through them even
	// while a local job runs or outranks the loop. Zero means
	// defaultStarveGrace. The gates have no bound of their own, and a
	// local lane that always has work held loopd out for days (2026-12-16:
	// Plane card rounds never claimed, the task-runner's 45-minute harness
	// budget burned, cards blocked after 3 attempts).
	StarveGrace time.Duration

	// SnapshotWaiting, when set, is told when a job parks on the owner's
	// approval (true) and when the approval is decided (false): the
	// budget evicts a waiting task's snapshot before less recently used
	// ones (M7.2). nil = no budget.
	SnapshotWaiting func(jobID string, waiting bool)
}

// Loop interleaves the ticks of the ready jobs.
//
// ready is the FIFO of job ids waiting for a tick, guarded by mu. For
// the idle metric: readySince is the time the list last became non-empty
// while no tick was running, and idle is the total time the list was
// non-empty while Step was not inside a tick. inTick is true from the
// moment Step settles the idle interval until the tick returns, so time
// inside a tick never counts as idle. tickJob (card m6-2d) is the id of
// the job in that tick: set with inTick and cleared with it, so
// TickJob reports who is ticking and WaitTickEnd can wait for it to end.
type Loop struct {
	// modelMu guards modelID: the cached ID of the model the serving
	// engine reports (card L3.6). Resolved lazily via deps.Engine.Info
	// on the first use; on an Info error the ID stays "" and recording
	// is skipped until Info succeeds.
	modelMu sync.Mutex
	modelID string
	deps    Deps

	mu         sync.Mutex
	ready      []string
	readySince time.Time
	idle       time.Duration
	inTick     bool
	tickJob    string

	// readyAt is when each id in ready first entered the list (card
	// m5-6e): QueueTasks reports it as the task's ReadySince, so the
	// queue view ages by the same clock the loop ticks by. Submit sets
	// it, Step deletes it when it removes the id (removeReadyLocked).
	// Guarded by mu; created lazily.
	readyAt map[string]time.Time

	// starveWarned records the jobs the starvation guard has already
	// logged about, so a job ticking past the local-lane gates warns
	// once, not on every Step. Guarded by mu; cleared with readyAt in
	// removeReadyLocked.
	starveWarned map[string]bool

	// lastSweep is when Step last looked for lost claims (sweepOrphans).
	// Only the scheduler goroutine touches it.
	lastSweep time.Time

	// chatPoll is how often Chat polls for a slot while none is free
	// (card m5-5d); New sets the 50ms default and tests shorten it.
	chatPoll time.Duration

	// opsMu guards opsLive: the set of op ids THIS process started in
	// the Runner. markOpFinished moves the ops gauge only for them — an
	// adopted op (M3.1b) or an unknown-tool failure finishes an op this
	// process never counted.
	opsMu   sync.Mutex
	opsLive map[string]struct{}

	// afterEdits holds the job ids whose last finished op was a
	// successful file edit (editTools) and whose next all-done pass
	// must therefore run the after_edit check (card ELR-37). Guarded by
	// mu; consumed by afterEditCheck.
	afterEdits map[string]bool
	// reclaims counts lost claims per job (requeueOrphans).
	reclaims map[string]int

	// instrMu guards instrText and reviewInstrText: the instruction text
	// (card ELR-130) and the reviewer's instruction text (card
	// l1-7-review-instructions), each computed once per job and stored
	// with it, so a later edit of an instruction file cannot change a
	// running task's prefix — the prefix stays byte-identical and the
	// engine's prompt cache holds. A job that has not been prompted yet
	// is simply absent.
	instrMu         sync.Mutex
	instrText       map[string]string
	reviewInstrText map[string]string

	// preemptMu guards preempt, ticking and swaps: the cancel function
	// of each job whose tick is in its model round (card M5.3e). The
	// tick registers it right after Acquire and unregisters it right
	// after ask returns, so Preempt can cancel only a mid-stream tick —
	// never one whose reply is already checkpointed or being
	// checkpointed. ticking holds, under the same lock, what chatPreempt
	// (card m5-5e) knows about each such tick, and swaps is the loop's
	// swap budget (sched.Swaps), recorded on every non-reserved
	// preemption the chat takes.
	preemptMu sync.Mutex
	preempt   map[string]context.CancelCauseFunc
	ticking   map[string]tickInfo
	swaps     sched.Swaps

	// capMu guards capWaiters (card m6-4b): the capability waiters,
	// keyed by capKey(jobID, opID) — one per op that waits for its
	// Result on taskreplies.<job-id>. Created lazily.
	capMu      sync.Mutex
	capWaiters map[string]*capWaiter

	// capConsumerMu guards capConsumers (card m6-4b): the job ids whose
	// taskreplies consumer goroutine (EnsureCapConsumer) is running —
	// the set a second EnsureCapConsumer call leaves alone, and the set
	// a dead consumer's goroutine removes on the way out. Created
	// lazily.
	capConsumerMu sync.Mutex
	capConsumers  map[string]struct{}
}

// tickInfo is what chatPreempt (card m5-5e) knows about one tick that is
// in its model round: the job's class (the Spec's, 'build' when the spec
// has none), the slot the tick runs in, and when it started (the tick's
// start, as Deps.Now saw it).
type tickInfo struct {
	Class     string
	Slot      int
	StartedAt time.Time
}

// New returns a Loop with its collaborators. Now defaults to time.Now
// and chatPoll to 50ms (card m5-5d).
func New(d Deps) *Loop {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.StarveGrace <= 0 {
		d.StarveGrace = defaultStarveGrace
	}
	return &Loop{deps: d, chatPoll: 50 * time.Millisecond}
}

// defaultStarveGrace bounds how long the local-lane yield gates in Step
// (LocalRunning, LocalOutranksLoop) may hold loop work: a ready job older
// than this ticks through them. It sits well under the task-runner's
// 45-minute harness budget (taskrunner.DefaultLoopdTimeout) so a card
// round is ticked with time left to run, and over the claim gate's 30s
// poll so a busy local lane still yields first, as designed.
const defaultStarveGrace = 15 * time.Minute

// backendFor resolves the engine and slot manager that serve a model:
// the model's registry entry names the device, and the device's set
// comes from Deps.Devices. Any miss (no want-model, unknown model, no
// device named, or no devices registered) falls back to the loop's own
// Engine and Slots.
func (l *Loop) backendFor(model string) (engine.Engine, *slot.Manager) {
	if model != "" && l.deps.ModelReg != nil {
		if m, ok := l.deps.ModelReg.Get(model); ok && m.Device != "" {
			if ds, ok := l.deps.Devices[m.Device]; ok {
				return ds.Engine, ds.Slots
			}
		}
	}
	return l.deps.Engine, l.deps.Slots
}

// reviewBackend resolves the engine and slot manager pair a review child
// ticks on (card l1-6-review-engine): the configured review backend when
// the loop has one — ReviewEngine and ReviewSlots both set — and
// ReviewEngine.Health reports it ready to serve. It returns nil, nil when
// review work runs on the primary pair: no review backend configured, or
// the review engine unhealthy. The health gate is per tick, so a review
// engine that recovers serves the next review without a restart.
func (l *Loop) reviewBackend(ctx context.Context) (engine.Engine, *slot.Manager) {
	if l.deps.ReviewEngine == nil || l.deps.ReviewSlots == nil {
		return nil, nil
	}
	if l.deps.ReviewEngine.Health(ctx) != nil {
		return nil, nil
	}
	return l.deps.ReviewEngine, l.deps.ReviewSlots
}

// Preempt cancels jobID's running tick with cause ErrPreempted (card
// M5.3e): true when a tick is in its model round and was cancelled,
// false when the job has no tick in its model round — an unknown job,
// or a tick already past ask, whose reply is checkpointed or being
// checkpointed.
func (l *Loop) Preempt(jobID string) bool {
	l.preemptMu.Lock()
	cancel, ok := l.preempt[jobID]
	l.preemptMu.Unlock()
	if !ok {
		return false
	}
	cancel(ErrPreempted)
	return true
}

// markOpStarted records that this process started the op in the Runner
// and raises the ops-running gauge. markOpFinished lowers it when one of
// THOSE ops finishes; an op this process never started (an adopted op
// after a restart, an unknown-tool failure) leaves the gauge alone.
func (l *Loop) markOpStarted(opID string) {
	l.opsMu.Lock()
	if l.opsLive == nil {
		l.opsLive = make(map[string]struct{})
	}
	l.opsLive[opID] = struct{}{}
	l.opsMu.Unlock()
	if m := l.deps.Metrics; m != nil {
		m.OpsRunning.Inc()
	}
}

// markOpFinished lowers the ops-running gauge when a started op finishes.
func (l *Loop) markOpFinished(opID string) {
	l.opsMu.Lock()
	_, live := l.opsLive[opID]
	delete(l.opsLive, opID)
	l.opsMu.Unlock()
	if live && l.deps.Metrics != nil {
		l.deps.Metrics.OpsRunning.Dec()
	}
}

// Submit marks a job with driver loop as ready to run. A job whose
// conversation log is empty gets its instructions recorded as the log's
// first message, so the log reads as a whole conversation (prompt()
// takes the user line from the spec and skips the stored one).
func (l *Loop) Submit(jobID string) error {
	msgs, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		j, err := l.deps.Store.Get(jobID)
		if err != nil {
			return err
		}
		content, err := json.Marshal(j.Spec.Instructions)
		if err != nil {
			return err
		}
		if _, err := l.deps.Store.AppendMessages(jobID, agentjob.LoopMessage{
			Role:    "user",
			Content: content,
		}); err != nil {
			return err
		}
	}

	l.mu.Lock()
	for _, id := range l.ready {
		if id == jobID {
			l.mu.Unlock()
			return nil
		}
	}
	if len(l.ready) == 0 && !l.inTick {
		l.readySince = l.deps.Now()
	}
	if l.readyAt == nil {
		l.readyAt = make(map[string]time.Time)
	}
	l.readyAt[jobID] = l.deps.Now()
	l.ready = append(l.ready, jobID)
	l.mu.Unlock()
	// Card m9-2a: the task entered the ready list — publish the
	// task.submitted event. The publish is outside the lock: a slow
	// publisher must not hold the loop's mutex, and a re-submit (the job
	// already ready) publishes nothing.
	if l.deps.Publish != nil {
		l.deps.Publish(jobID, queue.EvTaskSubmitted, nil)
	}
	return nil
}

// afterEditIDPrefix prefixes the internal check ops (card ELR-37); the
// ids are after-edit-1, after-edit-2, ... per job.
const afterEditIDPrefix = "after-edit-"

// afterEditPassed and afterEditFailed are the user messages a finished
// check op produces (card ELR-37).
const (
	afterEditPassed = "[automatic check after your edits] passed"
	afterEditFailed = "[automatic check after your edits] exit code %d\n%s"
)

// editTools are the tools whose success means the job changed files, so
// the after_edit check (card ELR-37) must run before the job ticks
// again.
var editTools = map[string]bool{"write_file": true, "edit_file": true, "apply_edits": true}

// HandleOpDone records a finished op and wakes its job when every op of
// it is done. It is called by the Runner's OnDone, from the op's
// goroutine. A repeated event — an op already finished — changes nothing.
// An op with no tool call is internal (the after_edit check): its result
// is a plain user message, not a tool message. When this loop's model is
// suspended, the wake parks the job on the model instead of making it
// ready (card m6-2h): Resume releases it.
func (l *Loop) HandleOpDone(jobID, opID string, res ops.Result) error {
	op, err := l.deps.Store.GetOp(jobID, opID)
	if err != nil {
		return err
	}
	if op.Finished() {
		return nil
	}
	// Scrub the output and the error before anything of res reaches the
	// store, the message log, the .full file, or the model (card
	// ELR-91).
	if l.deps.Redact != nil {
		res.Output = l.deps.Redact(res.Output)
		res.Error = l.deps.Redact(res.Error)
	}
	op.Status = res.Status
	result, err := json.Marshal(res)
	if err != nil {
		return err
	}
	op.Result = result
	if err := l.deps.Store.PutOp(jobID, op); err != nil {
		return err
	}
	l.markOpFinished(op.ID)

	// A job killed or parked while its op ran stays that way: the result
	// is recorded, nothing wakes it.
	held, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	stopped := held.Status == agentjob.Skipped || held.Status == agentjob.Parked

	// An acceptance op (card ELR-89) settles the job itself — a pass
	// makes it done, a fail sends it back to the model or fails it —
	// before the generic internal-op path below.
	if stopped && (op.ToolCallID == "" || strings.HasPrefix(op.ID, acceptIDPrefix)) {
		return nil
	}
	if strings.HasPrefix(op.ID, acceptIDPrefix) {
		return l.finishAcceptanceOp(jobID, op.ID, res)
	}

	// An internal op (no tool call) answers no model call: its result is
	// a plain user message and it wakes the job on its own (card ELR-37).
	if op.ToolCallID == "" {
		return l.finishAfterEditOp(jobID, op.ID, res)
	}

	// A big or repeated error is offloaded to a fix child (card m8-2d)
	// instead of spilled into the parent's context: the parent's tool
	// message is one short status line naming the saved error's handle
	// and the spawned child, and the parent parks on the open child
	// (M8.1c); the child reads the error back with search_output.
	line, spawned, err := l.errorSideTask(context.Background(), jobID, op, res)
	if err != nil {
		return err
	}
	var content json.RawMessage
	if spawned {
		content, err = json.Marshal(toolContent{ToolCallID: op.ToolCallID, Content: line})
		if err != nil {
			return err
		}
	} else {
		// The text the model reads: the output, or the error.
		text := res.Output
		if res.Status != agentjob.OpDone {
			text = "ERROR: " + res.Error
		}
		spilled, err := tools.Spill(text, l.deps.Config.SpillBytes, l.spillSave(jobID, op.ID))
		if err != nil {
			return err
		}
		content, err = json.Marshal(toolContent{ToolCallID: op.ToolCallID, Content: spilled.Text})
		if err != nil {
			return err
		}
	}
	if _, err := l.deps.Store.AppendMessages(jobID, agentjob.LoopMessage{
		Role:    "tool",
		Content: content,
	}); err != nil {
		return err
	}

	if stopped {
		return nil
	}

	// A successful edit means this job changed files: when every op is
	// finished, the after_edit check runs before the job may tick again
	// (card ELR-37).
	if editTools[op.Tool] && res.Status == agentjob.OpDone {
		l.mu.Lock()
		if l.afterEdits == nil {
			l.afterEdits = make(map[string]bool)
		}
		l.afterEdits[jobID] = true
		l.mu.Unlock()
	}

	// Every op finished: the job is ready for its next tick — unless the
	// after_edit check runs first (card ELR-37).
	allDone, err := l.allOpsFinished(jobID)
	if err != nil {
		return err
	}
	if !allDone {
		return nil // still waiting on the other ops
	}
	chk, live, err := l.afterEditCheck(jobID)
	if err != nil {
		return err
	}
	if live {
		return nil // the other finishing op's check op is running; it wakes the job
	}
	if chk.ID != "" {
		return l.startOp(context.Background(), jobID, chk)
	}

	// The parent parks on its open children (card m8-1c): every op is done,
	// but a child is still open — the job waits with wait_reason child
	// instead of going ready; a child reaching a terminal status wakes it
	// (card m8-1d). No open children: the settle runs as before.
	open, err := l.deps.Store.OpenChildren(jobID)
	if err != nil {
		return err
	}
	if open > 0 {
		j, err := l.deps.Store.Get(jobID)
		if err != nil {
			return err
		}
		st := j.State
		st.Status = agentjob.Waiting
		st.WaitReason = agentjob.WaitChild
		if err := l.deps.Store.SetStatus(jobID, st); err != nil {
			return err
		}
		return nil
	}

	// A suspended model outranks the settle (card m6-2h; per model from
	// card m6-5c): the ops finished while the job's model is suspended,
	// so the job parks on it (lifecycle rule 3) and Resume releases it —
	// going ready now would only park it one Step later. With devices the
	// check is the job's own model, so a job on an unsuspended model goes
	// ready; without, the loop's model (card m6-2c).
	var susp bool
	{
		j0, err := l.deps.Store.Get(jobID)
		if err != nil {
			return err
		}
		susp = l.Suspended()
		if len(l.deps.Devices) > 0 {
			m := j0.Spec.WantModel
			if m == "" {
				m = l.deps.Model
			}
			susp = l.modelSuspended(m)
		}
	}
	if susp {
		j, err := l.deps.Store.Get(jobID)
		if err != nil {
			return err
		}
		out := lifecycle.Transition(lifecycle.In{
			Status:     j.State.Status,
			WaitReason: j.State.WaitReason,
			Event:      queue.EvModelSuspended,
		})
		if !out.Changed {
			return nil // already parked on the model
		}
		st := j.State
		st.Status = out.Status
		st.WaitReason = out.WaitReason
		st.WaitingSince = l.deps.Now().UTC().Format(time.RFC3339)
		if err := l.deps.Store.SetStatus(jobID, st); err != nil {
			return err
		}
		return nil
	}

	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	st := j.State
	st.Status = agentjob.Ready
	st.WaitReason = ""
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	return l.Submit(jobID)
}

// afterEditCheck decides, for a job whose every op is finished, whether
// the after_edit check (card ELR-37) runs: it returns the op this caller
// must start when it created one, live when a check op already runs
// (created by an op that finished in the same instant), and (zero,
// false) when no check is due and the job may go ready. The decision and
// the op's creation run under l.mu, so two ops finishing concurrently
// create exactly one check op and no caller makes the job ready while
// one is live.
func (l *Loop) afterEditCheck(jobID string) (op agentjob.LoopOp, live bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	pending := l.afterEdits[jobID]
	if pending {
		delete(l.afterEdits, jobID)
	}
	if live, err = l.liveAfterEditOp(jobID); err != nil {
		return agentjob.LoopOp{}, false, err
	}
	if live || !(pending && len(l.deps.Config.AfterEdit) > 0) {
		return op, live, nil
	}
	id, err := l.nextAfterEditID(jobID)
	if err != nil {
		return agentjob.LoopOp{}, false, err
	}
	args, err := json.Marshal(map[string]any{
		"cmd":             strings.Join(l.deps.Config.AfterEdit, " && "),
		"timeout_seconds": l.deps.Config.AfterEditTimeoutSeconds,
	})
	if err != nil {
		return agentjob.LoopOp{}, false, err
	}
	op = agentjob.LoopOp{ID: id, Tool: "shell", Args: args, Status: agentjob.OpPending}
	if err = l.deps.Store.PutOp(jobID, op); err != nil {
		return agentjob.LoopOp{}, false, err
	}
	return op, false, nil
}

// finishAfterEditOp records the result of a finished after_edit check op
// (card ELR-37) as a plain user message — the op answered no tool call,
// so a tool message would be wrong — and wakes the job: the check op was
// its last op.
func (l *Loop) finishAfterEditOp(jobID, opID string, res ops.Result) error {
	content := afterEditPassed
	if res.Status != agentjob.OpDone {
		body := res.Output
		if body == "" {
			body = res.Error
		}
		spilled, err := tools.Spill(body, l.deps.Config.SpillBytes, l.spillSave(jobID, opID))
		if err != nil {
			return err
		}
		content = fmt.Sprintf(afterEditFailed, res.ExitCode, spilled.Text)
	}
	b, err := json.Marshal(content)
	if err != nil {
		return err
	}
	if _, err := l.deps.Store.AppendMessages(jobID, agentjob.LoopMessage{
		Role:    "user",
		Content: b,
	}); err != nil {
		return err
	}
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	st := j.State
	st.Status = agentjob.Ready
	st.WaitReason = ""
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	return l.Submit(jobID)
}

// finishAcceptanceOp settles a finished acceptance-check op (card
// ELR-89): exit 0 makes the job done; anything else counts the job's
// failed accept- ops — at the configured limit the job fails, below it
// the model gets the output as a user message and the job goes back to
// ready. The count includes the op that just finished: its result is
// stored before this runs.
func (l *Loop) finishAcceptanceOp(jobID, opID string, res ops.Result) error {
	if res.Status == agentjob.OpDone {
		return l.acceptancePass(jobID)
	}
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	jobOps, err := l.afterEditOps(jobID)
	if err != nil {
		return err
	}
	failed := 0
	for _, op := range jobOps {
		if strings.HasPrefix(op.ID, acceptIDPrefix) && op.Status == agentjob.OpFailed {
			failed++
		}
	}
	st := j.State
	if failed >= l.deps.Config.MaxAcceptanceFails {
		st.Status = agentjob.Failed
		st.WaitReason = ""
		st.Error = fmt.Sprintf("acceptance check failed %d times", failed)
		if err := l.deps.Store.SetStatus(jobID, st); err != nil {
			return err
		}
		l.emitTaskDone(jobID, j, agentjob.Failed)
		return nil
	}
	body := res.Output
	if body == "" {
		body = res.Error
	}
	spilled, err := tools.Spill(body, l.deps.Config.SpillBytes, l.spillSave(jobID, opID))
	if err != nil {
		return err
	}
	note := fmt.Sprintf(
		"[acceptance check failed] exit code %d\n%s\nThe task is not finished. Fix the cause and reply again when done.",
		res.ExitCode, spilled.Text)
	b, err := json.Marshal(note)
	if err != nil {
		return err
	}
	if _, err := l.deps.Store.AppendMessages(jobID, agentjob.LoopMessage{
		Role:    "user",
		Content: b,
	}); err != nil {
		return err
	}
	st.Status = agentjob.Ready
	st.WaitReason = ""
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	return l.Submit(jobID)
}

// acceptancePass makes the job done with the text of its last assistant
// message as its summary (card ELR-89): the model said the task is
// finished and the acceptance commands agreed.
func (l *Loop) acceptancePass(jobID string) error {
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	msgs, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return err
	}
	var summary string
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "assistant" {
			continue
		}
		var a assistantContent
		if err := json.Unmarshal(msgs[i].Content, &a); err != nil {
			// A content that is a bare JSON string is a plain answer.
			var s string
			if serr := json.Unmarshal(msgs[i].Content, &s); serr != nil {
				return err
			}
			summary = s
		} else {
			summary = a.Content
		}
		break
	}
	st := j.State
	st.Status = agentjob.Done
	st.WaitReason = ""
	st.Summary = summary
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	l.emitTaskDone(jobID, j, agentjob.Done)
	// Card L1.4 (l1-4-queue-review): the task is done — queue its review
	// child (idempotent; a no-op while the review loop is disabled).
	return l.onJobDone(jobID)
}

// emitTaskDone publishes the task.done loop event (card m9-2a) for a job
// that just finished: status done or failed, and a summary — the text of
// the last assistant message with words in it, truncated to 200 chars, or
// the job's title when there is none. It is a no-op when Publish is nil
// (tests, a loop built without a publisher), and it runs outside l.mu:
// the publishers it feeds (SSE, the durable queue) must not hold the
// loop's mutex.
func (l *Loop) emitTaskDone(jobID string, j agentjob.Job, status string) {
	if l.deps.Publish == nil {
		return
	}
	l.deps.Publish(jobID, queue.EvTaskDone, map[string]string{
		"status":  status,
		"summary": clip200(l.lastAssistantText(jobID, j)),
	})
}

// lastAssistantText is the text of the job's last assistant message that
// carries one — walking the log backwards, a content that is a bare JSON
// string is a plain answer, and a tool-call message carries no text. A
// log with no assistant text answers the job's title (card m9-2a).
func (l *Loop) lastAssistantText(jobID string, j agentjob.Job) string {
	msgs, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return j.Spec.Title
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "assistant" {
			continue
		}
		var a assistantContent
		if err := json.Unmarshal(msgs[i].Content, &a); err != nil {
			var s string
			if serr := json.Unmarshal(msgs[i].Content, &s); serr != nil {
				return j.Spec.Title
			}
			if s != "" {
				return s
			}
		} else if a.Content != "" {
			return a.Content
		}
	}
	return j.Spec.Title
}

// clip200 shortens s to at most 200 chars (the task.done summary cap,
// card m9-2a).
func clip200(s string) string {
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200])
	}
	return s
}

// afterEditOps lists the job's ops by walking the ops directory like
// allOpsFinished: the spilled .full texts live in the same directory and
// only the .json files are ops.
func (l *Loop) afterEditOps(jobID string) ([]agentjob.LoopOp, error) {
	dir := filepath.Join(l.deps.Store.JobDir(jobID), "ops")
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []agentjob.LoopOp
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		op, err := l.deps.Store.GetOp(jobID, strings.TrimSuffix(name, ".json"))
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

// liveAfterEditOp reports whether the job has an after_edit check op
// that has not finished (card ELR-37): an op with no tool call. The
// callers hold l.mu.
func (l *Loop) liveAfterEditOp(jobID string) (bool, error) {
	ops, err := l.afterEditOps(jobID)
	if err != nil {
		return false, err
	}
	for _, op := range ops {
		if op.ToolCallID == "" && !op.Finished() {
			return true, nil
		}
	}
	return false, nil
}

// nextAfterEditID returns the id of the next after_edit check op:
// after-edit-<n> with n one past the highest existing one (card
// ELR-37). The callers hold l.mu.
func (l *Loop) nextAfterEditID(jobID string) (string, error) {
	ops, err := l.afterEditOps(jobID)
	if err != nil {
		return "", err
	}
	max := 0
	for _, op := range ops {
		if !strings.HasPrefix(op.ID, afterEditIDPrefix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(op.ID, afterEditIDPrefix))
		if err != nil {
			continue
		}
		if n > max {
			max = n
		}
	}
	return afterEditIDPrefix + strconv.Itoa(max+1), nil
}

// spillSave returns the save function that keeps the full text of a
// spilled op result at <JobDir>/ops/<opID>.full; the spilled handle is
// the path, so the model can read it back.
func (l *Loop) spillSave(jobID, opID string) func(string) (string, error) {
	return func(content string) (string, error) {
		name := "ops/" + opID + ".full"
		if err := os.MkdirAll(filepath.Join(l.deps.Store.JobDir(jobID), "ops"), 0o755); err != nil {
			return "", err
		}
		if err := l.deps.Store.WriteFile(jobID, name, []byte(content)); err != nil {
			return "", err
		}
		return filepath.Join(l.deps.Store.JobDir(jobID), name), nil
	}
}

// failGuard fails a job for an unusable-reply or repeat run (card
// ELR-88) and removes it from the ready list, with the same bookkeeping
// as the budget path in Step: the running idle interval settles, the job
// drops off the list, the metrics settle.
func (l *Loop) failGuard(jobID string, j agentjob.Job, reason string) (bool, error) {
	st := j.State
	st.Status = agentjob.Failed
	st.Error = reason
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return false, err
	}
	l.mu.Lock()
	l.settleIdleLocked()
	l.removeReadyLocked(jobID)
	l.afterTickLocked()
	l.deps.Metrics.setReadyJobs(len(l.ready))
	l.mu.Unlock()
	l.emitTaskDone(jobID, j, agentjob.Failed)
	return true, nil
}

// modelSuspended reports whether the given model is suspended (the marker
// from card m6-2b). An empty model means the loop's own model — the
// single-model behaviour from before devices existed.
func (l *Loop) modelSuspended(model string) bool {
	if model == "" {
		model = l.deps.Model
	}
	return model != "" && l.deps.Store.ModelSuspended(model)
}

// parkReadySuspendedModels parks every ready job whose own model is
// suspended (card m6-5c): with devices, a suspension is per model, so a
// job on an unsuspended model keeps ticking. It mirrors
// parkReadyForModel but filters on each job's model (Spec.WantModel, else
// the loop's own). It returns the ids it parked; a job whose state already
// carries the wait is left and not listed.
func (l *Loop) parkReadySuspendedModels() ([]string, error) {
	l.mu.Lock()
	ids := append([]string(nil), l.ready...)
	l.mu.Unlock()

	parked := []string{}
	for _, id := range ids {
		j, err := l.deps.Store.Get(id)
		if err != nil {
			return parked, err
		}
		model := j.Spec.WantModel
		if model == "" {
			model = l.deps.Model
		}
		if !l.modelSuspended(model) {
			continue // this job's model is not suspended: it keeps ticking
		}
		out := lifecycle.Transition(lifecycle.In{
			Status:     j.State.Status,
			WaitReason: j.State.WaitReason,
			Event:      queue.EvModelSuspended,
		})
		if !out.Changed {
			continue
		}
		st := j.State
		st.Status = out.Status
		st.WaitReason = out.WaitReason
		st.WaitingSince = l.deps.Now().UTC().Format(time.RFC3339)
		if err := l.deps.Store.SetStatus(id, st); err != nil {
			return parked, err
		}
		l.mu.Lock()
		l.removeReadyLocked(id)
		l.mu.Unlock()
		parked = append(parked, id)
	}
	return parked, nil
}

// Step runs at most ONE tick for the first ready job; ran is false when
// nothing ran. A job over its tick or token budget is failed and removed
// instead of ticking. On slot.ErrNoSlot the list is left as it is and
// ran is false; on success the job is removed (it is now waiting or done)
// and ran is true.
// starveCheck reports whether any job in the ready list has waited past
// deps.StarveGrace — the local-lane yield gates in Step stand down when
// it does. It logs the first time each job crosses the threshold, so a
// persistent bypass is visible in the daemon log without spamming it
// every scheduler pass. The scheduler goroutine calls it; removeReady-
// Locked clears the warning with the ready interval.
func (l *Loop) starveCheck() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	starved := false
	for _, id := range l.ready {
		ts, ok := l.readyAt[id]
		if !ok || l.deps.Now().Sub(ts) < l.deps.StarveGrace {
			continue
		}
		starved = true
		if l.starveWarned == nil {
			l.starveWarned = make(map[string]bool)
		}
		if !l.starveWarned[id] {
			l.starveWarned[id] = true
			log.Printf("loopd: %s has waited in the ready list past %s; ticking it past the local-lane gates", id, l.deps.StarveGrace)
		}
	}
	return starved
}

func (l *Loop) Step(ctx context.Context) (bool, error) {
	// The approval sweep runs before the step picks work (card ELR-110):
	// a due reminder fires and an expired approval is denied "expired"
	// even when no job is ready to tick.
	if err := l.SweepApprovals(); err != nil {
		return false, err
	}
	// Child results (card m8-1d), like the approval sweep, run before the
	// step picks work: a terminal child delivers its one capped note to
	// the parent that waits on it, and a parent whose last child finished
	// wakes.
	if err := l.SweepChildren(); err != nil {
		return false, err
	}
	if err := l.sweepOrphans(); err != nil {
		return false, err
	}
	// The suspend gate (card m6-2c; per model from card m6-5c): with
	// devices registered a suspension is per task model, so only the
	// ready jobs whose own model is suspended park (lifecycle rule 3)
	// and the rest keep ticking — this is what lets the box run photo
	// work on the 4090 while the iGPU helper keeps working. With no
	// devices it is the single-model gate: while the loop's model is
	// suspended, nothing is assigned a tick, every ready job parks, and
	// ClaimNext below is not reached, so no new job is claimed either.
	if len(l.deps.Devices) > 0 {
		if _, err := l.parkReadySuspendedModels(); err != nil {
			return false, err
		}
		l.mu.Lock()
		empty := len(l.ready) == 0
		l.mu.Unlock()
		if empty {
			l.deps.Metrics.setReadyJobs(0)
			return false, nil
		}
	} else if l.Suspended() {
		if _, err := l.parkReadyForModel(); err != nil {
			return false, err
		}
		l.deps.Metrics.setReadyJobs(0)
		return false, nil
	}
	// The starvation guard: the two yield gates below have no bound of
	// their own, and a local lane that always has a running or ready job
	// held loopd out indefinitely — 41 loop jobs sat ready for days while
	// agent-run churned fix jobs, and Plane card rounds (the task-runner's
	// harness gives one 45 minutes) burned their whole budget unclaimed
	// and blocked the card (2026-12-16). A job that has waited in the
	// ready list past deps.StarveGrace ticks through both gates: one
	// round overlapping a local round is the price of the bound, and the
	// engine serves both — it already serves several chat rounds at once.
	starved := l.starveCheck()
	// Slot 0 is shared with agent-run until M5 (card ELR-118): while a
	// live local job runs, Step claims nothing and starts no tick —
	// ran stays false, so the scheduler sleeps the growing idle
	// (IdleWhileReady backs off). Ops already running keep going; their
	// results come back through HandleOpDone, which this gate does not
	// touch.
	if !starved && l.deps.Store.LocalRunning() {
		return false, nil
	}
	// A ready local job that outranks everything the loop has queued goes
	// first: no claim, no tick, and the hold comes off so agent-run takes
	// it. Without this a build review at priority 0 held a fix at
	// priority 1000 for as long as the loop had work.
	if !starved && l.deps.Store.LocalOutranksLoop() {
		if err := l.syncHold(); err != nil {
			return false, err
		}
		return false, nil
	}
	l.mu.Lock()
	if len(l.ready) == 0 {
		l.mu.Unlock()
		// No job has work (card ELR-113): the scheduler takes the next
		// ready loop job itself, straight from the store. The claim is
		// not a tick, so Step reports false; the job is now ready, so
		// the scheduler's next entry ticks it.
		//
		// The claim gate (card loopd-doorbell-claim): when Deps.
		// ClaimAllowed is set and refuses, Step keeps waiting instead
		// of polling the store — the claim happens on a doorbell, the
		// poll timeout or a finished task, not on every idle step.
		if l.deps.ClaimAllowed != nil && !l.deps.ClaimAllowed() {
			l.deps.Metrics.setReadyJobs(0)
			return false, nil
		}
		l.deps.Metrics.claimAttempt()
		if _, err := l.ClaimNext(); err != nil {
			return false, err
		}
		l.deps.Metrics.setReadyJobs(0)
		return false, nil
	}
	// The FIFO head: the fallback when the scheduler names nothing
	// (card m5-6f).
	firstFIFO := l.ready[0]
	l.mu.Unlock()

	// The next tick follows the scheduler's order over the ready list
	// (card m5-6f) — the same order the Queue page shows: a pinned job
	// before an unpinned one, a fix before a build, and an aged job
	// overtaking a fresh one of its class only up to the cap. When
	// Decide names nothing, the FIFO head runs, as before.
	jobID := firstFIFO
	if tasks, err := l.readyTasks(); err == nil {
		if ids := sched.Decide(l.deps.Sched, l.deps.Now(), tasks, 1); len(ids) > 0 {
			jobID = ids[0]
		}
	}

	// The budgets: the tick cap on the conversation length, the token cap
	// on the state.
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return false, err
	}
	// Killed or parked while it sat in the list: it does not run.
	if j.Status == agentjob.Skipped || j.Status == agentjob.Parked {
		l.mu.Lock()
		l.removeReadyLocked(jobID)
		l.mu.Unlock()
		return false, nil
	}
	msgs, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return false, err
	}
	if len(msgs) >= l.deps.Config.MaxTicks*2 || j.State.Tokens >= l.deps.Config.MaxTaskTokens {
		st := j.State
		st.Status = agentjob.Failed
		st.Error = "budget: tick or token limit reached"
		if err := l.deps.Store.SetStatus(jobID, st); err != nil {
			return false, err
		}
		l.mu.Lock()
		l.settleIdleLocked()
		l.removeReadyLocked(jobID)
		l.afterTickLocked()
		l.deps.Metrics.setReadyJobs(len(l.ready))
		l.mu.Unlock()
		l.emitTaskDone(jobID, j, agentjob.Failed)
		return true, nil
	}

	// Unusable replies (card ELR-88): the runtime notes appended in a row
	// at the end of the log. The model has been answered that many times
	// and still cannot produce a usable reply — fail the job instead of
	// burning more ticks.
	if bad := trailingBad(msgs); bad >= l.deps.Config.MaxBadReplies {
		return l.failGuard(jobID, j, fmt.Sprintf("model gave %d unusable replies in a row", bad))
	}

	// Repeated tool calls (card ELR-88): the identical calls at the end
	// of the log. At repeat_warn the model gets one warning note; at
	// repeat_fail the job is failed.
	same := trailingSame(msgs)
	if same >= l.deps.Config.RepeatFail {
		return l.failGuard(jobID, j, fmt.Sprintf("model repeated the same tool call %d times", same))
	}
	if same == l.deps.Config.RepeatWarn && !isRepeatWarn(msgs, same) {
		if err := l.appendUserNote(jobID, repeatWarnNote(same)); err != nil {
			return false, err
		}
	}

	// A tick starts: the running idle interval ends here, and time inside
	// the tick never counts as idle.
	l.mu.Lock()
	l.settleIdleLocked()
	l.inTick = true
	l.tickJob = jobID
	l.mu.Unlock()

	err = l.tick(ctx, jobID)

	l.mu.Lock()
	l.inTick = false
	l.tickJob = ""
	switch {
	case errors.Is(err, slot.ErrNoSlot), errors.Is(err, ErrPreempted):
		// Nothing ran (no slot), or the tick was preempted mid-stream
		// and rolled back (card M5.3e): not an error, the job stays
		// first in the ready list.
		l.afterTickLocked()
		l.deps.Metrics.setReadyJobs(len(l.ready))
		l.mu.Unlock()
		return false, nil
	case err != nil:
		l.afterTickLocked()
		l.deps.Metrics.setReadyJobs(len(l.ready))
		l.mu.Unlock()
		return false, err
	default:
		l.removeReadyLocked(jobID)
		l.afterTickLocked()
		l.deps.Metrics.setReadyJobs(len(l.ready))
		l.mu.Unlock()
		// A tick can end with the job ready again INSIDE the tick: an
		// empty reply (card ELR-88) or a tool call that failed before it
		// started (unknown tool, invalid arguments). Their resubmit was a
		// no-op while the job was still first in the list, and the drop
		// above removed that entry — put it back, or the loop would never
		// tick the job again.
		if j, err := l.deps.Store.Get(jobID); err == nil && j.State.Status == agentjob.Ready {
			_ = l.Submit(jobID)
		}
		return true, nil
	}
}

// allOpsFinished reports whether every op of the job has finished. It
// walks the ops directory itself and reads only the .json op files: the
// spilled <opID>.full texts and the .log streams live in the same
// directory and are not ops (Store.Ops would try to parse them).
func (l *Loop) allOpsFinished(jobID string) (bool, error) {
	dir := filepath.Join(l.deps.Store.JobDir(jobID), "ops")
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil // no ops at all — nothing to wait for
		}
		return false, err
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		op, err := l.deps.Store.GetOp(jobID, strings.TrimSuffix(name, ".json"))
		if err != nil {
			return false, err
		}
		if !op.Finished() {
			return false, nil
		}
	}
	return true, nil
}

// afterTickLocked ends (or restarts) the idle interval after a tick or a
// failed attempt: no tick is running, so the list being non-empty means
// idle time accumulates again from now. The callers hold l.mu.
func (l *Loop) afterTickLocked() {
	if len(l.ready) > 0 {
		l.readySince = l.deps.Now()
	} else {
		l.readySince = time.Time{}
	}
}

// settleIdleLocked folds the running idle interval into idle and, with
// it, into the idle counter. The callers hold l.mu.
func (l *Loop) settleIdleLocked() {
	if !l.readySince.IsZero() {
		d := l.deps.Now().Sub(l.readySince)
		l.idle += d
		l.readySince = time.Time{}
		l.deps.Metrics.addIdle(d)
	}
}

// IdleWhileReady is the total time jobs sat ready while no tick ran.
func (l *Loop) IdleWhileReady() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.idle
	if !l.readySince.IsZero() {
		d += l.deps.Now().Sub(l.readySince)
	}
	return d
}

// servingModelID returns the cached ID of the model the serving engine
// reports (card L3.6). The ID is resolved lazily — on the first call
// that needs it — via deps.Engine.Info; while Info has not succeeded the
// ID stays "", callers skip recording, and the next call retries.
func (l *Loop) servingModelID() string {
	l.modelMu.Lock()
	id := l.modelID
	l.modelMu.Unlock()
	if id != "" {
		return id
	}
	info, err := l.deps.Engine.Info(context.Background())
	if err != nil || info.ID == "" {
		return ""
	}
	l.modelMu.Lock()
	if l.modelID == "" {
		l.modelID = info.ID
	}
	id = l.modelID
	l.modelMu.Unlock()
	return id
}
