// errorside.go is card m8-2b: the pure decision for one failed call —
// spawn a fix child (M8.1 spawn_task) instead of spilling the error into
// the parent's context, and why — plus the counter of how many times the
// same call has already failed. The decision is side-effect free: it
// reads the config and the op list and returns a value, so the wiring in
// HandleOpDone (card m8-2c) and the tests stay separate.
package loop

import (
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// errorSideTask is the offload decision for one failed call. Spawn false
// is the zero value: nothing fires, and the existing inline spill path
// runs unchanged. Reason is "", "big", "repeat" or "big+repeat" — the
// non-empty trigger parts, in that order, joined with "+".
type errorSideTask struct {
	Spawn  bool
	Reason string
}

// decideErrorSideTask returns the offload decision for one failed call:
// cfg carries the M8.2a fields, isErr whether the op failed or timed
// out, errBytes the length of its error text and repeats how many times
// the identical call (same tool and args, keyed by
// agentjob.ApprovalHash) has failed, this one included. It returns the
// zero value when OnError is not "side_task", the call did not fail, or
// neither trigger fires — big is the error text longer than
// ErrorInlineBytes, repeat is the call having failed ErrorRepeat times.
func decideErrorSideTask(cfg config.Config, isErr bool, errBytes int, repeats int) errorSideTask {
	if cfg.OnError != "side_task" || !isErr {
		return errorSideTask{}
	}
	big := errBytes > cfg.ErrorInlineBytes
	rep := repeats >= cfg.ErrorRepeat
	if !big && !rep {
		return errorSideTask{}
	}
	var parts []string
	if big {
		parts = append(parts, "big")
	}
	if rep {
		parts = append(parts, "repeat")
	}
	return errorSideTask{Spawn: true, Reason: strings.Join(parts, "+")}
}

// repeatCount is the counter half of the decision: the number of ops
// whose call has already failed — Status OpFailed or OpTimeout and
// ApprovalHash of their tool and args equal to sig. Ops with any other
// status, or a different call (a different hash), do not count.
func repeatCount(ops []agentjob.LoopOp, sig string) int {
	n := 0
	for _, o := range ops {
		if (o.Status == agentjob.OpFailed || o.Status == agentjob.OpTimeout) &&
			agentjob.ApprovalHash(o.Tool, o.Args) == sig {
			n++
		}
	}
	return n
}
