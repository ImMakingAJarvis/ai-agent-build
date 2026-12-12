// errorsidewire.go is card m8-2d: the wiring of the M8.2 decision into
// the error path of HandleOpDone. When a failed or timed-out op's error
// is big (longer than error_inline_bytes) or repeated (the identical
// call has now failed error_repeat times) and on_error is side_task,
// the error is saved to a handle the search_output tool reads back and a
// fix child is spawned through spawn_task (M8.1) with the packed brief
// (M8.2c); the parent's tool message is one short status line naming
// the handle and the child, and the parent parks on the open child
// (M8.1c). When neither trigger fires, the existing inline spill path in
// HandleOpDone runs unchanged.
package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// errorSideTask is the offload half of the M8.2 error path (card
// m8-2d): it returns the short status line the parent's tool message
// carries ("" when nothing is spawned), spawned whether a fix child was
// created, and an error. It does nothing unless the op failed or timed
// out and on_error is "side_task"; the decision itself is
// decideErrorSideTask (card m8-2b), with repeats counted over the job's
// stored ops — the failing op is already put with its failed status by
// HandleOpDone before this runs, so it counts in its own repeat count.
func (l *Loop) errorSideTask(ctx context.Context, jobID string, op agentjob.LoopOp, res ops.Result) (string, bool, error) {
	if res.Status != agentjob.OpFailed && res.Status != agentjob.OpTimeout {
		return "", false, nil
	}
	if l.deps.Config.OnError != "side_task" {
		return "", false, nil
	}
	errText := "ERROR: " + res.Error
	jops, err := l.afterEditOps(jobID)
	if err != nil {
		return "", false, err
	}
	sig := agentjob.ApprovalHash(op.Tool, op.Args)
	repeats := repeatCount(jops, sig)
	dec := decideErrorSideTask(l.deps.Config, true, len(errText), repeats)
	if !dec.Spawn {
		return "", false, nil
	}
	// The full error goes to a handle the search_output tool reads
	// back — the same store the inline spill path uses.
	handle, err := l.spillSave(jobID, op.ID)(errText)
	if err != nil {
		return "", false, err
	}
	brief := packFixBrief(op.Tool, handle, repeats, collectApproaches(jops))
	tool, ok := l.deps.Registry.Get("spawn_task")
	if !ok {
		return "", false, fmt.Errorf("error side-task: spawn_task is not registered")
	}
	args, err := json.Marshal(map[string]string{"brief": brief})
	if err != nil {
		return "", false, err
	}
	out := tool.Run(ctx, ops.Call{
		Name:  "spawn_task",
		JobID: jobID,
		OpID:  op.ID,
		Args:  args,
	}, nil)
	if out.Status != agentjob.OpDone {
		return "", false, fmt.Errorf("error side-task: spawn_task %s: %s", out.Status, out.Error)
	}
	const prefix = "spawned "
	i := strings.Index(out.Output, prefix)
	if i < 0 {
		return "", false, fmt.Errorf("error side-task: spawn output %q names no child", out.Output)
	}
	childID := strings.TrimSpace(out.Output[i+len(prefix):])
	line := fmt.Sprintf("[error %s] %s failed (%d time(s), %s); fix side-task %s spawned",
		handle, op.Tool, repeats, dec.Reason, childID)
	return line, true, nil
}

// collectApproaches lists the approaches the parent already tried for
// the fix brief: the last up to 5 finished error ops (failed or timed
// out), oldest first, one "<tool> <args>" line each with the args
// clipped to 120 runes. The ops come from afterEditOps, which reads the
// ops directory in id order, so they are already oldest first.
func collectApproaches(ops []agentjob.LoopOp) []string {
	var errs []agentjob.LoopOp
	for _, o := range ops {
		if o.Status == agentjob.OpFailed || o.Status == agentjob.OpTimeout {
			errs = append(errs, o)
		}
	}
	if len(errs) > 5 {
		errs = errs[len(errs)-5:]
	}
	out := make([]string, 0, len(errs))
	for _, o := range errs {
		args := string(o.Args)
		if r := []rune(args); len(r) > 120 {
			args = string(r[:120])
		}
		out = append(out, o.Tool+" "+args)
	}
	return out
}
