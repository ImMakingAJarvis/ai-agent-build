// Package ops runs tool calls outside the model (ELR-1, M3.1a, card
// ELR-24): Runner.Start returns at once and the result arrives later
// through the Runner's OnDone callback, so a job can give its slot back
// while the command runs.
//
// A Tool's Run blocks until the tool finishes; the Runner makes it
// asynchronous. Each running op has one context: a deadline (the
// call's own Timeout if set, else the class default from Runner.Timeouts)
// or, for class Long, no deadline at all — the stall rule (card M8.5a)
// governs those instead. Hitting the deadline reports Status timeout,
// Runner.Cancel reports cancelled, a panic inside Run is recovered and
// reported as failed. Statuses use the agentjob op constants.
//
// With Runner.Heartbeat set, a non-Long op that produces no output for
// one Heartbeat is hung: a watchdog cancels its context and the result
// ends as a timeout carrying the hung reason (card M8.4b).
//
// A timeout result carries only the last 500 runes of its output plus a
// pointer to the op's log when it has one (card M8.4c); no other status
// is touched.
//
// With Runner.Lease set, an op whose Spec marks NeedsGPU checks out a
// lease from it before the tool starts and the Runner returns the lease
// exactly once when the op ends (card M8.4e). A nil Lease keeps today's
// behavior; a leaser that errors means Start fails and the op starts
// nothing.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// Class is a tool's size class, as declared in its Spec. The Runner maps
// the class to the default deadline; Long runs without one (M8.5a adds
// the stall rule).
type Class string

const (
	Quick  Class = "quick"
	Normal Class = "normal"
	Long   Class = "long"
)

// Spec describes one tool: what it is (Name, Description, Schema — the
// JSON Schema object of its arguments) and how the runtime should treat
// it.
type Spec struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Class       Class
	ExpectFast  bool
	NeedsGPU    bool
	// Resumable marks a tool whose work can be re-run after a daemon
	// restart and continue from its on-disk state (a download resumes
	// from its partial file): Recover restarts a running resumable op
	// instead of reporting it lost (card M8.5c).
	Resumable bool
}

// Call is one tool invocation. Name selects the tool in the Registry.
type Call struct {
	Name      string
	JobID     string
	OpID      string
	Workspace string
	Args      json.RawMessage
	LogPath   string
	Timeout   time.Duration
	// OnPID, when set, is called by the tool right after it starts the
	// command's process, so the caller can record the PID (the loop uses
	// it to adopt the process across a restart — card m3-1b).
	OnPID func(pid int)
}

// Result reports a finished op. Status uses the agentjob op constants:
// done, failed, timeout, cancelled.
type Result struct {
	Status   string
	Output   string
	ExitCode int
	Error    string
}

// Tool is one runnable tool. Run blocks until the tool finishes; the
// Runner makes it asynchronous. progress is called whenever the tool
// produces output (the Runner forwards it to its OnProgress callback).
type Tool interface {
	Spec() Spec
	Run(ctx context.Context, c Call, progress func()) Result
}

// Registry holds the tools by name.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

// NewRegistry registers the tools, keyed by each tool's Spec().Name.
func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{tools: make(map[string]Tool, len(tools))}
	for _, tool := range tools {
		r.tools[tool.Spec().Name] = tool
	}
	return r
}

// Get returns the tool registered under name.
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, ok := r.tools[name]
	return tool, ok
}

// Specs returns the spec of every registered tool, sorted by name.
func (r *Registry) Specs() []Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	specs := make([]Spec, 0, len(r.tools))
	for _, tool := range r.tools {
		specs = append(specs, tool.Spec())
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

// Runner starts tool calls in the background and reports their results.
//
// OnProgress and OnDone are called from the op's goroutine, possibly
// concurrently for different ops; a nil callback is skipped.
type Runner struct {
	Registry *Registry
	Timeouts map[Class]time.Duration
	// Heartbeat, when > 0, is how long a non-Long op may stay silent
	// before its watchdog cancels it and reports it as a hung timeout
	// (card M8.4b). Zero is off — today's behavior.
	Heartbeat time.Duration
	// Stall, when > 0, is how long a Long op may make no progress before
	// its watchdog cancels it and reports it as a stalled timeout. A
	// Long op has no duration deadline, so only silence kills it — a
	// Long op that keeps ticking runs as long as it takes (card M8.5a).
	// Zero is off — today's behavior: a Long op runs until cancelled.
	Stall time.Duration
	// Lease, when set, is checked out by Start for every op whose Spec
	// marks NeedsGPU: it is called with the op's context before the tool
	// runs and must return release, the function that frees the unit.
	// The Runner calls release exactly once when the op ends — after the
	// result is computed, before OnDone. A nil Lease is today's
	// behavior: NeedsGPU ops run without a lease (card M8.4e).
	Lease      func(ctx context.Context, opID string, spec Spec) (func(), error)
	OnProgress func(jobID, opID string)
	OnDone     func(jobID, opID string, res Result)

	mu    sync.Mutex
	runs  map[string]run
	nonce int
}

// run is one live op: the cancel of its context and the nonce that
// identifies this Start, so a late finish cannot un-register a newer op
// that re-used the same OpID. release frees the op's GPU lease (M8.4e),
// nil when the op holds none. hung records that the heartbeat watchdog
// cancelled this op for silence (M8.4b); stalled records that the stall
// watchdog killed this Long op for making no progress (M8.5a); stop is
// the watchdog's exit signal, closed by finish.
type run struct {
	cancel  context.CancelFunc
	release func()
	nonce   int
	hung    bool
	stalled bool
	stop    chan struct{}
}

// Start runs c's tool in one goroutine and returns at once. An unknown
// tool name is an error and starts nothing.
//
// The op's deadline is c.Timeout when it is > 0, else Timeouts[class];
// for class Long there is no deadline (card M8.5a adds the stall rule).
// The result — with Status timeout when the deadline passed, cancelled
// when Cancel was called, failed with the panic text when Run panicked —
// is delivered through OnDone. With Heartbeat set and the class not Long,
// an op silent for one Heartbeat ends as a timeout with the hung reason
// instead (card M8.4b). With Stall set and the class Long, an op silent
// for one Stall ends as a timeout with the stalled reason instead — a
// Long op that keeps ticking runs as long as it takes (card M8.5a).
func (r *Runner) Start(c Call) error {
	tool, ok := r.Registry.Get(c.Name)
	if !ok {
		return fmt.Errorf("ops: unknown tool %q", c.Name)
	}
	spec := tool.Spec()
	ctx, cancel := r.contextFor(c, spec.Class)

	// M8.4e: a NeedsGPU op checks out the Runner's lease before the
	// tool starts, under the op's own context. A leaser error means the
	// op starts nothing — no run entry, no OnDone.
	var release func()
	if spec.NeedsGPU && r.Lease != nil {
		var err error
		release, err = r.Lease(ctx, c.OpID, spec)
		if err != nil {
			cancel()
			return err
		}
	}

	// M8.4b: a non-Long op with a Heartbeat runs under a watchdog;
	// M8.5a: a Long op with a Stall runs under the same shape of
	// watchdog, armed for Stall and re-armed on every progress tick, so
	// a Long op is killed for making no progress, never for running
	// long. rearm carries the tool's progress ticks to it; stop closes
	// when the op ends, so the watchdog never outlives its op.
	var rearm, stop chan struct{}
	switch {
	case r.Heartbeat > 0 && spec.Class != Long:
		rearm = make(chan struct{}, 1)
		stop = make(chan struct{})
	case r.Stall > 0 && spec.Class == Long:
		rearm = make(chan struct{}, 1)
		stop = make(chan struct{})
	}

	r.mu.Lock()
	if r.runs == nil { // the Runner may be built as a plain struct literal
		r.runs = make(map[string]run)
	}
	r.nonce++
	nonce := r.nonce
	r.runs[c.OpID] = run{cancel: cancel, release: release, nonce: nonce, stop: stop}
	r.mu.Unlock()

	if stop != nil {
		if spec.Class == Long {
			go r.stall(c.OpID, nonce, cancel, rearm, stop)
		} else {
			go r.heartbeat(c.OpID, nonce, cancel, rearm, stop)
		}
	}

	go func() {
		res := runTool(ctx, tool, c, r.progress(c, rearm))
		if err := ctx.Err(); err != nil {
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				res.Status = agentjob.OpTimeout
			case errors.Is(err, context.Canceled):
				switch {
				case r.hung(c.OpID, nonce):
					// The heartbeat watchdog cancelled this op for
					// silence: a timeout with the hung reason, not a
					// user cancel.
					res.Status = agentjob.OpTimeout
					res.Error = "hung: no output for " + r.Heartbeat.String()
				case r.stalled(c.OpID, nonce):
					// The stall watchdog cancelled this Long op for
					// making no progress: a timeout with the stalled
					// reason, not a user cancel.
					res.Status = agentjob.OpTimeout
					res.Error = "stalled: no progress for " + r.Stall.String()
				default:
					res.Status = agentjob.OpCancelled
				}
			}
		}
		if res.Status == "" {
			res.Status = agentjob.OpDone
		}
		// M8.4c: only a timeout ends with a short result — the last
		// 500 runes plus a pointer to the full log. Every other status
		// keeps its output untouched.
		if res.Status == agentjob.OpTimeout {
			res = shortenTimeoutOutput(res, c.LogPath)
		}
		r.finish(c.OpID, nonce, cancel)
		if release != nil {
			// M8.4e: free the unit after the result is computed, before
			// OnDone, so the unit frees even if OnDone blocks.
			release()
		}
		if r.OnDone != nil {
			r.OnDone(c.JobID, c.OpID, res)
		}
	}()
	return nil
}

// contextFor builds the op's context: c.Timeout if set, else the class
// default; Long runs without a deadline.
func (r *Runner) contextFor(c Call, class Class) (context.Context, context.CancelFunc) {
	if c.Timeout > 0 {
		return context.WithTimeout(context.Background(), c.Timeout)
	}
	if class != Long {
		if d := r.Timeouts[class]; d > 0 {
			return context.WithTimeout(context.Background(), d)
		}
	}
	return context.WithCancel(context.Background())
}

// runTool runs the tool, recovering a panic as a failed result.
func runTool(ctx context.Context, tool Tool, c Call, progress func()) (res Result) {
	defer func() {
		if p := recover(); p != nil {
			res = Result{Status: agentjob.OpFailed, Error: fmt.Sprintf("panic: %v", p)}
		}
	}()
	return tool.Run(ctx, c, progress)
}

// shortenTimeoutOutput caps a timeout result's Output at its last 500
// runes and points at the op's log (card M8.4c): the full output is
// already streamed to the log, so the result only needs a short tail.
// The pointer line is appended only when the op has a log. Output of
// 500 runes or less — and every non-timeout result, which never calls
// here — is returned unchanged.
func shortenTimeoutOutput(res Result, logPath string) Result {
	const limit = 500
	out := []rune(res.Output)
	if len(out) > limit {
		res.Output = string(out[len(out)-limit:])
		if logPath != "" {
			res.Output += "\n[truncated; full output in " + logPath + "]"
		}
	}
	return res
}

// progress forwards the tool's output ticks to the runner's OnProgress
// callback and, when the op runs a heartbeat watchdog, re-arms its
// silence timer. The send is non-blocking: a tick that arrives after the
// watchdog has fired or exited must not stall the tool.
func (r *Runner) progress(c Call, rearm chan struct{}) func() {
	return func() {
		if r.OnProgress != nil {
			r.OnProgress(c.JobID, c.OpID)
		}
		if rearm != nil {
			select {
			case rearm <- struct{}{}:
			default:
			}
		}
	}
}

// hung reports whether this Start's watchdog fired (the op was marked
// hung for silence). It must be read before finish deletes the entry.
func (r *Runner) hung(opID string, nonce int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.runs[opID]
	return ok && cur.nonce == nonce && cur.hung
}

// stalled reports whether this Start's stall watchdog fired (the op was
// marked stalled for making no progress). It must be read before finish
// deletes the entry.
func (r *Runner) stalled(opID string, nonce int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.runs[opID]
	return ok && cur.nonce == nonce && cur.stalled
}

// heartbeat is the M8.4b watchdog for one op: a timer armed for
// Heartbeat, re-armed on every progress tick on rearm. When the timer
// fires the op is hung — the run entry is marked hung and the op's
// context cancelled, so its result ends as a timeout with the hung
// reason. It exits when stop closes (the op ended) or right after it
// fires; finish closes stop, so it never leaks.
func (r *Runner) heartbeat(opID string, nonce int, cancel context.CancelFunc, rearm, stop chan struct{}) {
	timer := time.NewTimer(r.Heartbeat)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-rearm:
			// A tick: the op is still talking, re-arm the silence timer.
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(r.Heartbeat)
		case <-timer.C:
			// Silent for one Heartbeat: hung. Mark this Start's entry —
			// the nonce keeps a re-used OpID from being mis-marked — and
			// cancel the op's context.
			r.mu.Lock()
			if cur, ok := r.runs[opID]; ok && cur.nonce == nonce {
				cur.hung = true
				r.runs[opID] = cur
			}
			r.mu.Unlock()
			cancel()
			return
		}
	}
}

// stall is the M8.5a watchdog for one Long op: a timer armed for Stall,
// re-armed on every progress tick on rearm. When the timer fires the op
// has made no progress for a full Stall — the run entry is marked
// stalled and the op's context cancelled, so its result ends as a
// timeout with the stalled reason. A Long op that keeps ticking is
// re-armed on every tick and runs as long as it takes. It exits when
// stop closes (the op ended) or right after it fires; finish closes
// stop, so it never leaks.
func (r *Runner) stall(opID string, nonce int, cancel context.CancelFunc, rearm, stop chan struct{}) {
	timer := time.NewTimer(r.Stall)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-rearm:
			// A tick: the op is still making progress, re-arm the timer.
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(r.Stall)
		case <-timer.C:
			// No progress for one Stall: stalled. Mark this Start's
			// entry — the nonce keeps a re-used OpID from being
			// mis-marked — and cancel the op's context.
			r.mu.Lock()
			if cur, ok := r.runs[opID]; ok && cur.nonce == nonce {
				cur.stalled = true
				r.runs[opID] = cur
			}
			r.mu.Unlock()
			cancel()
			return
		}
	}
}

// finish un-registers a finished op (only if this Start still owns the
// OpID), closes its watchdog stop channel (the watchdog, if any, exits)
// and releases its context.
func (r *Runner) finish(opID string, nonce int, cancel context.CancelFunc) {
	r.mu.Lock()
	if cur, ok := r.runs[opID]; ok && cur.nonce == nonce {
		if cur.stop != nil {
			close(cur.stop)
		}
		delete(r.runs, opID)
	}
	r.mu.Unlock()
	cancel()
}

// Cancel cancels the context of a running op; its result has Status
// cancelled. It reports whether an op with that ID is running.
func (r *Runner) Cancel(opID string) bool {
	r.mu.Lock()
	run, ok := r.runs[opID]
	r.mu.Unlock()
	if !ok {
		return false
	}
	run.cancel()
	return true
}

// Running returns the op ids that are running now, sorted.
func (r *Runner) Running() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.runs))
	for id := range r.runs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
