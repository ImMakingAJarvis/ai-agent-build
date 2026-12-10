// The runtime hold marker, loop side (card ELR-116, M4.5a).
package loop

import (
	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// syncHold keeps the runtime hold marker in step with the loop's
// unfinished work: the marker is on while any DriverLoop job is ready,
// claimed, running or waiting (not paused, not terminal), off otherwise.
// Step runs it after every pass (one-line call in tick.go). The marker
// is best-effort bookkeeping — RuntimeHold is gated on the runtime lock
// as well, so a stale or missing marker is never a wrong hold.
func (l *Loop) syncHold() error {
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	on := false
	for _, j := range jobs {
		if j.RanWith != agentjob.DriverLoop {
			continue
		}
		switch j.Status {
		case agentjob.Ready, agentjob.Claimed, agentjob.Running, agentjob.Waiting:
			on = true
		}
		if on {
			break
		}
	}
	return agentjob.SetRuntimeHold(l.deps.Store.Dir(), on)
}
