// recover.go recovers the operations of a loop job after loopd restarted
// (ELR-1, M3.1b, card ELR-32): the ops a torn checkpoint left missing are
// rebuilt by Store.RecoverLoop, an op whose process survived the restart
// is adopted (a watcher finishes it when the process exits), an op whose
// process is gone is finished from its .exit file or lost, a running
// capability op is re-attached to its Result on the durable taskreplies
// queue (card m6-4e), a pending op is started again, and every job that
// ends up ready is put back in the ready list.
package loop

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
)

// recoverPoll is how often the watcher of an adopted op checks whether
// its process is still alive.
const recoverPoll = 2 * time.Second

// recoveredHead is the first line of the output of an op that finished
// while loopd was down: the shell wrapper recorded its real exit code on
// disk, so the op is reported done or failed with that code (card
// ELR-90).
const recoveredHead = "[finished while loopd was restarting]"

// lostOpText is the error a lost op reports: the command may have taken
// effect before loopd died, so the model must check the result before
// repeating the operation (card ELR-90).
const lostOpText = "operation was lost when loopd restarted. It may or may not have taken effect. Check the result first (for example git status, git log origin/<branch>, gh pr list) and repeat it only if it did not happen."

// Recover puts every job back on the rails after loopd restarted:
// Store.RecoverLoop rebuilds the missing ops, each running op is adopted
// or lost, each pending op is started again through startOp, and every
// job whose status is ready is submitted.
func (l *Loop) Recover(jobIDs []string) error {
	for _, jobID := range jobIDs {
		if err := l.recoverJob(jobID); err != nil {
			return err
		}
	}
	return nil
}

// recoverJob recovers one job (see Recover).
func (l *Loop) recoverJob(jobID string) error {
	if err := l.deps.Store.RecoverLoop(jobID); err != nil {
		return err
	}
	jobOps, err := l.deps.Store.Ops(jobID)
	if err != nil {
		return err
	}
	for _, op := range jobOps {
		switch op.Status {
		case agentjob.OpRunning:
			if err := l.recoverRunningOp(jobID, op); err != nil {
				return err
			}
		case agentjob.OpPending:
			if err := l.startOp(context.Background(), jobID, op); err != nil {
				return err
			}
		}
	}
	// Every op is now finished, running under a watcher, or running in
	// the Runner: a job whose status is ready goes back in the ready
	// list (the jobs HandleOpDone woke are already submitted).
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	if j.Status == agentjob.Ready {
		return l.Submit(jobID)
	}
	if j.Status == agentjob.Done {
		// Card L1.4 (l1-4-queue-review): a restart between done and
		// queue must not lose the review — the dispatch re-queues the
		// missing review child, and EnsureReview is idempotent, so a
		// done job whose child already exists changes nothing.
		return l.onJobDone(jobID)
	}
	return nil
}

// recoverRunningOp disposes of one op that was running when loopd died:
// a capability op has no process to adopt — its waiter is re-attached
// and its Result's consumer re-established (card m6-4e); a shell op with
// its PID known and the process alive, a watcher adopts it and finishes
// it when the process exits; the PID missing (0) or the process gone, an
// op of a Resumable tool is restarted through startOp and continues from
// its on-disk state (card M8.5c), and every other op is finished right
// away (card ELR-90).
func (l *Loop) recoverRunningOp(jobID string, op agentjob.LoopOp) error {
	if op.Tool == "capability" {
		// The broker redelivers nothing: the Result is already on the
		// durable taskreplies.<jobID> queue, so the consumer that picks
		// it up must be re-established here, with the process-lifetime
		// context main's publish closure uses (context.Background() is
		// the loop's equivalent — it holds until the process exits, and
		// when the loop's context ends nothing is done: the op stays
		// recorded and the next restart re-attaches). A nil Conn
		// (broker down) is not a recovery failure: the waiter below
		// still stands and the op is re-attached on the next restart.
		_ = l.EnsureCapConsumer(context.Background(), jobID)
		// One waiter per op at a time: the AttachCapResult registration
		// is keyed by op id, and recover runs once per restart
		// (bootRecover), so this is the only attach the op ever gets in
		// this process — a second one would replace, never duplicate, a
		// live waiter.
		go l.waitRecoveredCapOp(jobID, op)
		return nil
	}
	if op.PID > 0 && processAlive(op.PID) {
		go l.watchRecoveredOp(jobID, op.ID, op.PID)
		return nil
	}
	// The process is gone (or was never recorded): an op of a tool whose
	// Spec marks it Resumable is restarted instead of being reported
	// lost (card M8.5c) — startOp re-runs the permission gate and the
	// PreToolUse hooks (a rule change can still deny or park it), flips
	// the op back to running with a fresh StartedAt, and the tool picks
	// up from its on-disk state (a download at its partial file). An
	// unknown or non-resumable tool keeps the old path: the .exit file,
	// else lost.
	if tool, known := l.deps.Registry.Get(op.Tool); known && tool.Spec().Resumable {
		return l.startOp(context.Background(), jobID, op)
	}
	return l.finishGoneOp(jobID, op.ID)
}

// waitRecoveredCapOp re-attaches the waiter of a capability op that was
// running when loopd died (card m6-4e): the same shape as the running
// op's original wait (the capability tool's), on a result channel
// instead of a PID. The op's recorded deadline bounds the wait, as the
// tool's deadline bounded the original — a record without one waits on
// the Result alone. When the Result is routed to the waiter, the op is
// finished through HandleOpDone with the same mapping the tool applies;
// the cancel is a no-op after the delivery claimed the waiter, and when
// the loop's context ends (the process exits) before that, nothing is
// done — the op stays recorded, and the next restart re-attaches.
func (l *Loop) waitRecoveredCapOp(jobID string, op agentjob.LoopOp) {
	deadline := time.Time{}
	if op.Deadline != nil {
		deadline = *op.Deadline
	}
	ch, cancel := l.AttachCapResult(jobID, op.ID, deadline)
	defer cancel()
	r := <-ch
	_ = l.HandleOpDone(jobID, op.ID, tools.CapabilityResultToOps(r))
}

// watchRecoveredOp polls the adopted process every recoverPoll and, when
// it is gone, finishes the op the same way as a process that was already
// gone at recovery time.
func (l *Loop) watchRecoveredOp(jobID, opID string, pid int) {
	for processAlive(pid) {
		time.Sleep(recoverPoll)
	}
	_ = l.finishGoneOp(jobID, opID)
}

// finishGoneOp reports an op whose process is gone (card ELR-90): the
// shell wrapper wrote the command's exit code to <log>.exit as soon as
// it finished, so a command that finished while loopd was down is
// reported done (code 0) or failed with the real code and the tail of
// its log; only when the file is missing was the op lost, and then the
// model is told to check the result before repeating it.
func (l *Loop) finishGoneOp(jobID, opID string) error {
	logPath := l.deps.Store.OpLogPath(jobID, opID)
	if code, ok := readExitFile(logPath + ".exit"); ok {
		res := ops.Result{Status: agentjob.OpDone, ExitCode: code}
		if code != 0 {
			res.Status = agentjob.OpFailed
			res.Error = fmt.Sprintf("command failed with exit code %d", code)
		}
		out := recoveredHead
		if tail := lastLogTail(logPath, 64<<10); tail != "" {
			out += "\n" + tail
		}
		res.Output = out
		return l.HandleOpDone(jobID, opID, res)
	}
	return l.HandleOpDone(jobID, opID, ops.Result{
		Status: agentjob.OpLost,
		Error:  lostOpText,
	})
}

// readExitFile reads the exit code the shell wrapper wrote to
// <log path>.exit (card ELR-90); ok is false when the file is missing
// or does not hold a number.
func readExitFile(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return code, true
}

// processAlive reports whether a process with pid exists.
func processAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// lastLogTail returns the last n bytes of the file at path, or "" when
// the file is missing or unreadable (the op never produced output).
func lastLogTail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}
