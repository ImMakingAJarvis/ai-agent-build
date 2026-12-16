// tick.go runs ONE tick for ONE job (ELR-1, M3.4b, card ELR-30): get a
// slot, ask the model, save the result, start the tools, give the slot
// back. The tick never blocks on a tool: the ops run in the Runner's
// goroutines and the job comes back through HandleOpDone, which is why a
// waiting job holds no slot (gate_test.go proves the consequence).
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/router"
)

// ErrPreempted is the context cause a preempted tick's model round is
// cancelled with (card M5.3e), and the error tick returns for it: the
// partial reply is discarded (no message, no op, no token count), the
// slot goes back with the pre-tick token count, the job goes back to
// ready, and Step leaves it in the ready list.
var ErrPreempted = errors.New("loop: tick preempted")

// emptyReplyNote is the user message appended after a tick whose reply
// has neither text nor tool calls (card ELR-88): the job is not done,
// the model gets one more try, and the guard in Step fails it if the
// empty replies keep coming.
const emptyReplyNote = "[runtime] your reply was empty. Continue the task, or reply with a short summary if it is finished."

// clip500 shortens s to at most 500 runes, so a runtime note stays a
// small user message no matter how long the error text is.
func clip500(s string) string {
	r := []rune(s)
	if len(r) > 500 {
		return string(r[:500])
	}
	return s
}

// appendUserNote appends one user message holding a plain text note, in
// the JSON string shape every user message in the log has.
func (l *Loop) appendUserNote(jobID, note string) error {
	b, err := json.Marshal(note)
	if err != nil {
		return err
	}
	_, err = l.deps.Store.AppendMessages(jobID, agentjob.LoopMessage{Role: "user", Content: b})
	return err
}

// systemPrompt is the first message of every tick of every job. It must
// not change while a job runs: the engine's prompt cache depends on the
// prefix being byte-identical between ticks.
const systemPrompt = "You are an autonomous agent. Use the tools to do the task. When the task is finished, reply with a short summary and no tool call."

// assistantContent is the JSON object a tick stores as its assistant
// message's content: the reply text and the tool calls it made (the
// shape RecoverLoop decodes when rebuilding a torn checkpoint).
type assistantContent struct {
	Content   string            `json:"content,omitempty"`
	ToolCalls []engine.ToolCall `json:"tool_calls,omitempty"`
}

// toolContent is the JSON object stored as a tool message's content
// (card m3-4c writes it when an op finishes): which call it answers and
// the text the model reads.
type toolContent struct {
	ToolCallID string `json:"tool_call_id"`
	Content    string `json:"content"`
}

// prRe matches a GitHub pull-request link (card ELR-113); the same
// pattern the Runner's finish in internal/agentjob uses.
var prRe = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+`)

// firstPRURL returns the first pull-request link in the job's messages,
// then in reply (card ELR-113): the tick's own assistant message is
// checkpointed after the finish fields are set, so it is scanned
// separately, last. "" when no message carries a link.
func (l *Loop) firstPRURL(jobID, reply string) string {
	msgs, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return ""
	}
	for _, m := range msgs {
		if u := prRe.FindString(string(m.Content)); u != "" {
			return u
		}
	}
	return prRe.FindString(reply)
}

// acceptIDPrefix is the id of an acceptance-check op (card ELR-89):
// accept-<n>, with the commands taken from the job's spec (M1.2a),
// never from the model.
const acceptIDPrefix = "accept-"

// nextAcceptID returns the id of the job's next acceptance op:
// accept-<n> with n one past the count of its existing accept- ops
// (card ELR-89).
func (l *Loop) nextAcceptID(jobID string) (string, error) {
	ops, err := l.afterEditOps(jobID)
	if err != nil {
		return "", err
	}
	n := 0
	for _, op := range ops {
		if strings.HasPrefix(op.ID, acceptIDPrefix) {
			n++
		}
	}
	return acceptIDPrefix + strconv.Itoa(n+1), nil
}

// tick runs one tick for jobID in the given order: acquire a slot, mark
// the job running, ask the model, checkpoint the result (message, ops,
// state), release the slot, start the tools. slot.ErrNoSlot is returned
// unchanged: the job stays where it is and the next ready job may take
// the slot.
func (l *Loop) tick(ctx context.Context, jobID string) error {
	// Keep the runtime hold marker in step with this pass (card ELR-116):
	// the deferred call runs on every return path, after the pass's state
	// has been written.
	defer l.syncHold()
	start := l.deps.Now()
	job, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	// The backend of the device the job's model names (card m6-5b): the
	// job's model is Spec.WantModel when set, else the loop's own model
	// — the same value the park gate (card m6-2c) uses. The tick
	// acquires and releases its slot on that backend's slot manager and
	// asks that backend's engine, so a task on one device runs
	// alongside a task on another, each with its own slots.
	model := job.Spec.WantModel
	if model == "" {
		model = l.deps.Model
	}
	eng, slots := l.backendFor(model)
	// Review children tick on the review backend when the loop has one
	// and it is healthy (card l1-6-review-engine): a different model
	// reviews the build it judges, on its own slots, with its own
	// engine fingerprint — the slot manager compares that engine's own
	// Info, so a review snapshot never restores into the primary's
	// slots. The resolution happens once, before the first engine or
	// slot call, and is threaded through every one below: Acquire, the
	// classify rounds, compaction, ask, the snapshot erase and Release.
	// Everything else — and a review job whose review engine is
	// unhealthy or unconfigured — runs on the primary pair above: a dead
	// review engine falls back per tick, the review still runs in a
	// fresh context on the same model.
	if job.IsReview() || job.IsReviewFix() {
		if reng, rslots := l.reviewBackend(ctx); reng != nil {
			eng, slots = reng, rslots
		}
	}
	lease, err := slots.Acquire(ctx, jobID)
	if err != nil {
		return err // no slot, no tick: nothing to record
	}
	oldTokens := job.State.Tokens

	// The tick is preemptable while it is in its model round (card
	// M5.3e): the derived context is registered under the job, so
	// Preempt can cancel it with cause ErrPreempted. The registration
	// also drops right after ask returns — a tick past the model round
	// cannot be preempted, its reply is checkpointed or being
	// checkpointed — and the defer keeps the maps honest on the return
	// paths before ask. ticking records what chatPreempt (card m5-5e)
	// sees: the class ('build' when the spec has none), the slot and
	// the start time.
	ctx, cancel := context.WithCancelCause(ctx)
	l.preemptMu.Lock()
	if l.preempt == nil {
		l.preempt = make(map[string]context.CancelCauseFunc)
	}
	l.preempt[jobID] = cancel
	if l.ticking == nil {
		l.ticking = make(map[string]tickInfo)
	}
	class := job.Spec.Class
	if class == "" {
		class = agentjob.ClassBuild
	}
	l.ticking[jobID] = tickInfo{Class: class, Slot: lease.Slot, StartedAt: start}
	l.preemptMu.Unlock()
	defer func() {
		l.preemptMu.Lock()
		delete(l.preempt, jobID)
		delete(l.ticking, jobID)
		l.preemptMu.Unlock()
		cancel(nil)
	}()

	// The tick is recorded when it ends, by which time the outcome is
	// known (final, tool_calls, error). A closure: defer evaluates its
	// arguments when the defer statement runs, so a plain call would
	// record the defaults, not the values the tick settled on.
	var (
		outcome   = tickOutcomeError
		promptTok int
		outputTok int
	)
	defer func() {
		l.deps.Metrics.recordTick(outcome, l.deps.Now().Sub(start), promptTok, outputTok, lease.Warm, lease.Restored)
	}()

	// giveBack rolls the tick back when the model round does not finish:
	// the slot goes back with the tokens the job had BEFORE this tick,
	// and the job goes back to ready, so Step can offer it again.
	giveBack := func() {
		slots.Release(lease, oldTokens)
		st := job.State
		st.Status = agentjob.Ready
		_ = l.deps.Store.SetStatus(jobID, st)
	}

	// The job is running from here until the checkpoint lands or the
	// tick rolls back.
	st := job.State
	st.Status = agentjob.Running
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		giveBack()
		return err
	}

	// The router's brain fallback (card m9-4g, M9.4g): when the loop is
	// wired with a capability catalog (Deps.Catalog — loopd sets it; the
	// tests and loopctl pass nil, so they never make the classify call)
	// and the submit-time steps (explicit fields, routes, fast pass)
	// left the work item without a capability and without a model, ask
	// the brain what it is — once, here, in this tick's own slot, between
	// mark-Running and the task's ask. The decision persists on the spec
	// (SetRouting; empty parts are no-ops). Afterwards the slot is erased
	// whatever Classify returned: it holds the classify conversation or a
	// partial one, and ask must start clean. The router is a hint, not a
	// gate — a failed or unparseable answer leaves the spec untouched and
	// the tick proceeds on the default local model. The engine is the one
	// that serves this tick's slot: with no want-model that is the
	// backend of the loop's own model, the loop's Engine unless it names
	// a device.
	if l.deps.Catalog != nil && job.Spec.Capability == "" && job.Spec.WantModel == "" {
		catalog := l.deps.Catalog()
		if d, cerr := router.Classify(ctx, eng, lease.Slot, catalog, job); cerr == nil {
			if serr := l.deps.Store.SetRouting(jobID, d.Capability, d.Model); serr != nil {
				_ = eng.EraseSlot(ctx, lease.Slot)
				giveBack()
				return serr
			}
		}
		if eerr := eng.EraseSlot(ctx, lease.Slot); eerr != nil {
			giveBack()
			return eerr
		}
	}

	// Compaction of a long-lived conversation (card m8-3e): right after
	// the job is marked running, before the model round — when the
	// job's context has grown past compact_at, the oldest messages are
	// replaced by one summary and the job's snapshot and warm slot are
	// invalidated, so the ask below re-prefills the compacted
	// conversation cold. A failure is returned without a runtime note:
	// the log is untouched, giveBack rolls the tick back, and the next
	// tick retries on the same log.
	compacted, err := l.compactIfNeeded(ctx, jobID, eng, slots, lease)
	if err != nil {
		giveBack()
		return err
	}
	if compacted {
		// The compaction cleared the snapshot reference in the store:
		// the checkpoint builds from the current state, or its
		// whole-state write would write the pre-compaction reference
		// back.
		if job, err = l.deps.Store.Get(jobID); err != nil {
			giveBack()
			return err
		}
	}

	// Ask the model and read the stream to the Done chunk.
	reply, promptTok, outputTok, err := l.ask(ctx, jobID, eng, lease.Slot)
	// The model round is over: the tick is no longer preemptable.
	l.preemptMu.Lock()
	delete(l.preempt, jobID)
	delete(l.ticking, jobID)
	l.preemptMu.Unlock()
	if err != nil {
		if errors.Is(context.Cause(ctx), ErrPreempted) {
			// A preemption (card M5.3e): nothing of the partial reply is
			// recorded — no message, no op, no token count, and no
			// runtime note. The slot goes back with the pre-tick count
			// and the job goes back to ready; Step keeps it in the
			// ready list.
			outcome = tickOutcomePreempted
			giveBack()
			return ErrPreempted
		}
		// The model round could not be used (card ELR-88): before the job
		// goes back to ready, leave the model one note about it, so the
		// next tick can answer the failure instead of just retrying blind.
		if nerr := l.appendUserNote(jobID, "[runtime] your last reply could not be used: "+clip500(err.Error())+". Reply again."); nerr != nil {
			giveBack()
			return nerr
		}
		giveBack()
		return err
	}
	tokens := promptTok + outputTok

	// The checkpoint: one assistant message, one pending op per tool
	// call, and the new state — waiting on the calls, or done with the
	// reply as its summary.
	content, err := json.Marshal(assistantContent{Content: reply.Content, ToolCalls: reply.ToolCalls})
	if err != nil {
		giveBack()
		return err
	}
	tickOps := make([]agentjob.LoopOp, 0, len(reply.ToolCalls))
	for _, tc := range reply.ToolCalls {
		tickOps = append(tickOps, agentjob.LoopOp{
			ID: tc.ID, ToolCallID: tc.ID, Tool: tc.Name, Args: tc.Arguments, Status: agentjob.OpPending,
		})
	}
	cs := job.State
	cs.Tokens = tokens
	// stopNote carries the Stop hook's block note into the post-checkpoint
	// step (card ELR-132): set when the finish step is blocked, the note
	// replaces emptyReplyNote as the user message appended after the
	// checkpoint.
	stopNote := ""
	switch {
	case len(tickOps) > 0:
		cs.Status = agentjob.Waiting
		cs.WaitReason = agentjob.WaitOperation
		outcome = tickOutcomeToolCalls
	case len(job.Spec.Acceptance) > 0 && strings.TrimSpace(reply.Content) != "":
		// The model claims the task is done, but the job carries
		// acceptance commands (M1.2a): a job is done only when they
		// pass, so the runtime runs them itself as one internal shell
		// op and the op's result settles the job (card ELR-89).
		id, aerr := l.nextAcceptID(jobID)
		if aerr != nil {
			giveBack()
			return aerr
		}
		args, aerr := json.Marshal(map[string]any{
			"cmd": strings.Join(job.Spec.Acceptance, " && "),
		})
		if aerr != nil {
			giveBack()
			return aerr
		}
		tickOps = append(tickOps, agentjob.LoopOp{
			ID: id, Tool: "shell", Args: args, Status: agentjob.OpPending,
		})
		cs.Status = agentjob.Waiting
		cs.WaitReason = agentjob.WaitOperation
		outcome = tickOutcomeToolCalls
	case strings.TrimSpace(reply.Content) != "":
		cs.Status = agentjob.Done
		cs.WaitReason = ""
		// The model claims the job is done (card ELR-113). A Stop hook,
		// when one is configured, gets the last word (card ELR-132): it
		// runs with the job id as its session and stop_hook_active set
		// from the second consecutive block on — the same field Claude
		// Code sends, the one the notes hook reads. A block keeps the
		// task going with the hook's reason as a user note; after
		// MaxStopBlocks consecutive blocks the task is finished as
		// failed with the hook's last reason, so a hook that never lets
		// go cannot loop it forever.
		if l.deps.Hooks != nil {
			blocks, herr := l.stopBlocks(jobID)
			if herr != nil {
				giveBack()
				return herr
			}
			res, herr := l.deps.Hooks.Run(ctx, "Stop", map[string]any{
				"session_id":       jobID,
				"stop_hook_active": blocks > 0,
			})
			if herr != nil {
				giveBack()
				return herr
			}
			if res.Blocked {
				if blocks+1 >= l.deps.Config.MaxStopBlocks {
					cs.Status = agentjob.Failed
					cs.Error = fmt.Sprintf("stop hook blocked the finish %d times in a row: %s",
						blocks+1, clip500(strings.TrimSpace(res.Reason)))
					outcome = tickOutcomeError
				} else {
					cs.Status = agentjob.Ready
					stopNote = stopBlockNote(res.Reason)
					outcome = tickOutcomeError
				}
			}
		}
		if cs.Status != agentjob.Done {
			break
		}
		// The job is done: the finish is written through the
		// Checkpoint's SetStatus — the same call jarvis-jobs finish
		// uses — with the summary clipped, the first PR link in the
		// task's messages, and the loop's own bookkeeping.
		cs.Summary = clip500(reply.Content)
		cs.PRURL = l.firstPRURL(jobID, reply.Content)
		cs.RanWith = agentjob.DriverLoop
		now := l.deps.Now().UTC()
		cs.FinishedAt = now.Format(time.RFC3339)
		if st0, perr := time.Parse(time.RFC3339, cs.StartedAt); perr == nil {
			cs.Duration = now.Sub(st0).Round(time.Second).String()
		}
		outcome = tickOutcomeFinal
	default:
		// An empty reply is not a finished job (card ELR-88): the tick is
		// checkpointed like any other, the job goes back to ready, and a
		// note (below) tells the model what to do next. The guard in Step
		// fails the job if the empty replies keep coming.
		cs.Status = agentjob.Ready
		cs.WaitReason = ""
		outcome = tickOutcomeError
	}
	if err := l.deps.Store.Checkpoint(jobID, agentjob.Checkpoint{
		Messages: []agentjob.LoopMessage{{Role: "assistant", Content: content, Tokens: tokens}},
		Ops:      tickOps,
		State:    cs,
	}); err != nil {
		giveBack()
		return err
	}
	if cs.Status == agentjob.Done {
		// Card L1.4 (l1-4-queue-review): the task is done — the loop
		// queues its review child here, after the Checkpoint that wrote
		// Done. The dispatch is idempotent, and a queuing error fails the
		// tick like any other step error: the job stays done, and Recover
		// re-queues the missing review after a restart.
		if err := l.onJobDone(jobID); err != nil {
			return err
		}
	}
	if cs.Status == agentjob.Ready {
		// The job goes back to ready; a note tells the model why. The
		// Stop hook's block note replaces the empty-reply note when the
		// finish step was what got blocked (card ELR-132).
		note := emptyReplyNote
		if stopNote != "" {
			note = stopNote
		}
		if err := l.appendUserNote(jobID, note); err != nil {
			slots.Release(lease, tokens)
			return err
		}
	}

	// The slot is free for the next ready job; it keeps the job's KV
	// cache with the tokens this tick left in it.
	slots.Release(lease, tokens)

	// Start the tools, one Runner call per op.
	for _, op := range tickOps {
		if err := l.startOp(ctx, jobID, op); err != nil {
			return err
		}
	}
	return nil
}

// startOp starts one op of the job: a call for a tool the registry does
// not hold is not started (its result is an immediate failure the model
// reads on the next tick); a known tool is marked running with a
// started_at and handed to the Runner, which reports the result through
// HandleOpDone. The tool's OnPID callback records the command's PID on
// the op, so a restart can adopt the process (card m3-1b).
func (l *Loop) startOp(ctx context.Context, jobID string, op agentjob.LoopOp) error {
	var argsObj map[string]any
	if err := json.Unmarshal(op.Args, &argsObj); err != nil {
		// A call whose arguments are not a JSON object is not started
		// (card ELR-88): the failure reaches the model on the next tick,
		// the same way an unknown tool does, so the model can resend the
		// call with valid JSON.
		return l.HandleOpDone(jobID, op.ID, ops.Result{
			Status: agentjob.OpFailed,
			Error:  "arguments are not a JSON object: " + err.Error() + ". Send the call again with valid JSON.",
		})
	}
	if _, known := l.deps.Registry.Get(op.Tool); !known {
		return l.HandleOpDone(jobID, op.ID, ops.Result{
			Status: agentjob.OpFailed,
			Error:  "unknown tool " + op.Tool,
		})
	}
	job, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	// The permission gate (card ELR-107): for the tools the permission
	// layer targets, Decide runs before the op starts. Allow falls
	// through to the start below; Deny finishes the op at once with the
	// denial as its tool result; Ask parks the op as awaiting_approval
	// with a pending approval, and the job waits on it — the tick
	// released the slot before startOp, so a parked job holds none.
	if d, call := permGate(l.deps.Rules, op.Tool, argsObj, job.Spec.Workspace); d != perm.Allow {
		if d == perm.Deny {
			return l.HandleOpDone(jobID, op.ID, ops.Result{
				Status: agentjob.OpFailed,
				Error:  deniedReason(l.deps.Rules, call),
			})
		}
		return l.parkForApproval(jobID, op)
	}
	// The PreToolUse hook (card ELR-132): with a runner configured, the
	// matching hooks run before the op starts. A block is an immediate
	// failure with the hook's reason as the op's result — the same shape
	// as the unknown-tool failure above, so the model reads it on the
	// next tick — and the op never starts. It fires for the model's tool
	// calls only: the runtime's internal ops (the after_edit check)
	// answer no call and no hook gates them.
	if l.deps.Hooks != nil && op.ToolCallID != "" {
		res, herr := l.deps.Hooks.Run(ctx, "PreToolUse", map[string]any{
			"tool_name":  op.Tool,
			"tool_input": argsObj,
		})
		if herr != nil {
			return herr
		}
		if res.Blocked {
			reason := strings.TrimSpace(res.Reason)
			if reason == "" {
				reason = "blocked by a PreToolUse hook"
			}
			return l.HandleOpDone(jobID, op.ID, ops.Result{
				Status: agentjob.OpFailed,
				Error:  reason,
			})
		}
	}
	now := l.deps.Now()
	op.Status = agentjob.OpRunning
	op.StartedAt = &now
	if err := l.deps.Store.PutOp(jobID, op); err != nil {
		return err
	}
	err = l.deps.Runner.Start(ops.Call{
		Name:      op.Tool,
		JobID:     jobID,
		OpID:      op.ID,
		Workspace: job.Spec.Workspace,
		Args:      op.Args,
		LogPath:   l.deps.Store.OpLogPath(jobID, op.ID),
		OnPID: func(pid int) {
			cur, err := l.deps.Store.GetOp(jobID, op.ID)
			if err != nil {
				return
			}
			cur.PID = pid
			_ = l.deps.Store.PutOp(jobID, cur)
		},
	})
	if err != nil {
		return err
	}
	l.markOpStarted(op.ID)
	return nil
}

// permGate returns the permission decision for the call (card ELR-107)
// and the ToolCall Decide saw. Only the tools the permission layer
// targets are gated: the shell — its "cmd" presented under the
// "command" key Decide reads — and the file tools, which Decide reads
// by their "path". A tool outside the layer's model, or a call with no
// command or path to match, is not gated: it runs as today.
func permGate(rules perm.Rules, tool string, argsObj map[string]any, workspace string) (perm.Decision, perm.ToolCall) {
	call := perm.ToolCall{Tool: tool, Workspace: workspace}
	switch tool {
	case "shell":
		cmd, ok := argsObj["cmd"].(string)
		if !ok || cmd == "" {
			return perm.Allow, call
		}
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			return perm.Allow, call
		}
		call.Args = b
	case "read_file", "write_file", "edit_file":
		p, ok := argsObj["path"].(string)
		if !ok || p == "" {
			return perm.Allow, call
		}
		// The path is the only field Decide reads; the rest of the args
		// (content, ...) stay out of the decision.
		b, err := json.Marshal(map[string]string{"path": p})
		if err != nil {
			return perm.Allow, call
		}
		call.Args = b
	default:
		return perm.Allow, call
	}
	return perm.Decide(rules, call), call
}

// deniedReason names the rule behind a Deny decision (card ELR-107):
// "denied: <tool> <pattern>" for the deny rule that matched, or the
// guard's refusal when a shell command was blocked that no rule named.
// Decide itself is pure and names no rule, so the rescan mirrors perm's
// matching over the same target Decide saw: the command (shell) or the
// path (file tools).
func deniedReason(rules perm.Rules, call perm.ToolCall) string {
	var target string
	var m map[string]any
	if json.Unmarshal(call.Args, &m) == nil {
		switch call.Tool {
		case "shell":
			target, _ = m["command"].(string)
		case "read_file", "write_file", "edit_file":
			target, _ = m["path"].(string)
		}
	}
	for _, r := range rules.Deny {
		if r.Tool != call.Tool || target == "" {
			continue
		}
		if ok, _ := path.Match(r.Pattern, target); ok {
			return "denied: " + r.Tool + " " + r.Pattern
		}
	}
	return "denied: " + call.Tool + " command blocked by the guard"
}

// parkForApproval parks an op the permission gate sent to the owner
// (card ELR-107): the op waits awaiting_approval, a pending LoopApproval
// carries the call, its hash and the remind and expiry times, and the
// job checkpoints Waiting on the approval. The slot was released by the
// tick before startOp, so the parked job holds none.
func (l *Loop) parkForApproval(jobID string, op agentjob.LoopOp) error {
	now := l.deps.Now()
	op.Status = agentjob.OpAwaitingApproval
	if err := l.deps.Store.PutOp(jobID, op); err != nil {
		return err
	}
	remindAt := now.Add(time.Duration(l.deps.Config.ApprovalRemindMinutes) * time.Minute)
	expiresAt := now.Add(time.Duration(l.deps.Config.ApprovalExpiryHours) * time.Hour)
	req, err := json.Marshal(struct {
		Tool string          `json:"tool"`
		Args json.RawMessage `json:"args"`
	}{op.Tool, op.Args})
	if err != nil {
		return err
	}
	a := agentjob.LoopApproval{
		ID:        op.ID,
		OpID:      op.ID,
		Request:   req,
		Status:    agentjob.ApprovalPending,
		Hash:      agentjob.ApprovalHash(op.Tool, op.Args),
		RemindAt:  &remindAt,
		ExpiresAt: &expiresAt,
	}
	if err := l.deps.Store.PutApproval(jobID, a); err != nil {
		return err
	}
	// The parked approval goes on the event stream (card ELR-115): the
	// Discord approver follows it and asks the owner.
	l.publishRequested(jobID, a)
	job, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	st := job.State
	st.Status = agentjob.Waiting
	st.WaitReason = agentjob.WaitApproval
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	// The job now waits on the owner's approval: the snapshot budget
	// hears it, after the status write, so the task's snapshot can be
	// evicted before less recently used ones (M7.2e).
	if l.deps.SnapshotWaiting != nil {
		l.deps.SnapshotWaiting(jobID, true)
	}
	return nil
}

// ask builds the prompt, sends it to the model in the leased slot and
// reads the stream to the Done chunk, which carries the complete reply
// and the prompt and output token counts. The engine is the backend of
// the device the job's model names (card m6-5b): the tick resolves it
// with backendFor and passes it in.
func (l *Loop) ask(ctx context.Context, jobID string, eng engine.Engine, slotNum int) (engine.Message, int, int, error) {
	msgs, err := l.prompt(jobID)
	if err != nil {
		return engine.Message{}, 0, 0, err
	}
	speclist := l.deps.Registry.Specs()
	tools := make([]engine.ToolSpec, 0, len(speclist))
	for _, s := range speclist {
		tools = append(tools, engine.ToolSpec{Name: s.Name, Description: s.Description, Schema: s.Schema})
	}

	// start brackets the stream for the measured-rate table (card L3.6):
	// output tokens over this duration is one model sample.
	start := time.Now()
	stream, err := eng.Chat(ctx, engine.ChatRequest{
		Slot:        slotNum,
		Messages:    msgs,
		Tools:       tools,
		MaxTokens:   l.deps.Config.TickMaxTokens,
		CachePrompt: true,
	})
	if err != nil {
		return engine.Message{}, 0, 0, err
	}
	defer stream.Close()

	var (
		reply     engine.Message
		promptTok int
		outputTok int
		done      bool
	)
	for {
		ch, rerr := stream.Recv()
		switch {
		case rerr != nil && !errors.Is(rerr, io.EOF):
			err = rerr
		case ch.Err != nil:
			err = ch.Err
		case ch.Done:
			if ch.Message != nil {
				reply = *ch.Message
			}
			promptTok = ch.PromptTokens
			outputTok = ch.OutputTokens
			done = true
			if l.deps.Rates != nil && outputTok > 0 {
				l.recordStreamRate(outputTok, time.Since(start))
			}
		case errors.Is(rerr, io.EOF):
			err = errors.New("engine: stream ended before the done chunk")
		}
		if err != nil || done {
			break
		}
	}
	return reply, promptTok, outputTok, err
}

// prompt builds the messages of one tick: the instruction text (card
// ELR-130, when Deps.Instructions is set) — the reviewer's text instead
// (card l1-7-review-instructions, when Deps.ReviewInstructions is set)
// for a review or fix child — the fixed system message, the job's
// instructions, then one engine.Message per saved LoopMessage. The
// fixed prefix is byte-identical on every tick of the same job (the
// engine's prompt cache depends on it): the instruction text is
// computed once per job and kept, and nothing that changes — no time,
// no status — goes in it.
func (l *Loop) prompt(jobID string) ([]engine.Message, error) {
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return nil, err
	}
	msgs := []engine.Message{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: j.Spec.Instructions},
	}
	// A review child and a fix child open with the reviewer's
	// instruction text instead of the builder's (card l1-7-review-
	// instructions); every other job keeps the Instructions text (or
	// none), and a review job of a loop without ReviewInstructions
	// runs with the normal Instructions.
	if l.deps.ReviewInstructions != nil && (j.IsReview() || j.IsReviewFix()) {
		text, err := l.reviewInstructionsFor(jobID, j.Spec.Workspace)
		if err != nil {
			return nil, err
		}
		if text != "" {
			msgs = append([]engine.Message{{Role: "system", Content: text}}, msgs...)
		}
	} else if l.deps.Instructions != nil {
		text, err := l.instructionsFor(jobID, j.Spec.Workspace)
		if err != nil {
			return nil, err
		}
		if text != "" {
			msgs = append([]engine.Message{{Role: "system", Content: text}}, msgs...)
		}
	}
	saved, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return nil, err
	}
	for _, m := range saved {
		var out engine.Message
		switch m.Role {
		case "assistant":
			var a assistantContent
			if err := json.Unmarshal(m.Content, &a); err != nil {
				// A content that is a bare JSON string is a plain
				// answer with no tool calls.
				var s string
				if serr := json.Unmarshal(m.Content, &s); serr != nil {
					return nil, err
				}
				a.Content = s
			}
			out = engine.Message{Role: "assistant", Content: a.Content, ToolCalls: a.ToolCalls}
		case "tool":
			var tc toolContent
			if err := json.Unmarshal(m.Content, &tc); err != nil {
				return nil, err
			}
			out = engine.Message{Role: "tool", ToolCallID: tc.ToolCallID, Content: tc.Content}
		case "user":
			var s string
			if err := json.Unmarshal(m.Content, &s); err != nil {
				return nil, err
			}
			if s == j.Spec.Instructions {
				continue // the instructions are already the second message
			}
			// A user message the model did not ask for — the after_edit
			// check result (card ELR-37) reaches the model here.
			out = engine.Message{Role: "user", Content: s}
		default:
			continue // the system message comes from the constant, not the log
		}
		msgs = append(msgs, out)
	}
	return msgs, nil
}

// instructionsFor returns the instruction text (card ELR-130) for the
// job, calling Deps.Instructions once and storing the result with the
// job: a later edit of one of the instruction files does not change a
// running task's prefix, so its prompt stays byte-identical tick to
// tick and the engine's prompt cache holds.
func (l *Loop) instructionsFor(jobID, workdir string) (string, error) {
	l.instrMu.Lock()
	defer l.instrMu.Unlock()
	if l.instrText == nil {
		l.instrText = map[string]string{}
	}
	if text, ok := l.instrText[jobID]; ok {
		return text, nil
	}
	text, err := l.deps.Instructions(workdir)
	if err != nil {
		return "", err
	}
	l.instrText[jobID] = text
	return text, nil
}

// reviewInstructionsFor returns the reviewer's instruction text (card
// l1-7-review-instructions) for a review or fix child, calling
// Deps.ReviewInstructions once and storing the result with the job —
// the same cache rule as instructionsFor: a later edit of the reviewer's
// instruction files does not change a running review's prefix, so its
// prompt stays byte-identical tick to tick and the engine's prompt cache
// holds.
func (l *Loop) reviewInstructionsFor(jobID, workdir string) (string, error) {
	l.instrMu.Lock()
	defer l.instrMu.Unlock()
	if l.reviewInstrText == nil {
		l.reviewInstrText = map[string]string{}
	}
	if text, ok := l.reviewInstrText[jobID]; ok {
		return text, nil
	}
	text, err := l.deps.ReviewInstructions(workdir)
	if err != nil {
		return "", err
	}
	l.reviewInstrText[jobID] = text
	return text, nil
}

// recordStreamRate folds one finished chat stream into the measured-rate
// table (card L3.6): the serving model's measured tokens per second are
// noted in the table and mirrored into the gauge. The model ID is the
// serving engine's, cached by servingModelID; an empty ID (Info has not
// answered yet) skips the recording.
func (l *Loop) recordStreamRate(outputTok int, d time.Duration) {
	modelID := l.servingModelID()
	if modelID == "" {
		return
	}
	l.deps.Rates.Note(modelID, outputTok, d)
	if rate, ok := l.deps.Rates.Get(modelID); ok {
		l.deps.Metrics.setModelRate(modelID, rate)
	}
}
