// The runtime hold marker, loop side (card ELR-116, M4.5a).
package loop

import (
	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// syncHold keeps the runtime hold marker in step with the loop's
// unfinished work: the marker is on while any DriverLoop job is ready,
// claimed or running, off otherwise. A waiting job does not hold: it is
// parked on a child, an operation or an approval, its slot state is
// snapshotted, and it does not touch slot 0 until it wakes back to
// ready — the next pass turns the marker on again then, and the
// LocalRunning gate in Step covers the other direction. Holding on
// waiting starved agent-run for hours behind loop jobs parked on an
// approval nobody gave (2026-12-12). Step runs it after every pass
// (one-line call in tick.go). The marker
// is best-effort bookkeeping — RuntimeHold is gated on the runtime lock
// as well, so a stale or missing marker is never a wrong hold.
func (l *Loop) syncHold() error {
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	on := false
	if l.deps.Store.LocalOutranksLoop() {
		return agentjob.SetRuntimeHold(l.deps.Store.Dir(), false)
	}
	for _, j := range jobs {
		if j.RanWith != agentjob.DriverLoop {
			continue
		}
		switch j.Status {
		case agentjob.Ready, agentjob.Claimed, agentjob.Running:
			on = true
		}
		if on {
			break
		}
	}
	return agentjob.SetRuntimeHold(l.deps.Store.Dir(), on)
}
