// LoopStarved is the starvation failover for the loop runtime's
// coexistence gates (card ELR-118's LocalRunning and #729's
// LocalOutranksLoop, both consulted in loop.Step before it claims or
// ticks).
//
// Both gates can stay true indefinitely on a busy box: a continuous
// local backlog keeps LocalRunning true (agent-run runs a round
// back-to-back), and any ready local fix-class job outranks the loop's
// build-class queue. The specs named the failure mode — "the daemon
// idles forever, never fails over" — but assumed one *stuck* job; the
// real one is a busy machine: 111 consecutive card rounds sat ready
// for their whole 45m harness timeout between 2026-12-17 and
// 2026-12-20 while the local queue never emptied, every one cancelled
// and the card blocked, which queued yet another fix job and fed the
// backlog that kept the gate true.
//
// LoopStarved reports whether a driver-loop job has been sitting ready
// (dependencies done) for longer than `after`: the caller then claims
// or ticks it anyway. The task-runner harness bounds a card round at
// DefaultLoopdTimeout (45m), so the failover must fire well inside
// that — loop_claim_starve_after defaults to 15m. `after` <= 0
// disables the failover (the pre-failover behaviour).
package agentjob

import "time"

// LoopStarved reports whether any ready driver-loop job with its
// dependencies done was created more than `after` ago and is still
// unclaimed. A store read failure answers false: the failover must not
// fire on a query that could not run (the same rule LocalRunning's db
// path uses).
func (s *Store) LoopStarved(after time.Duration) bool {
	if after <= 0 {
		return false
	}
	jobs, err := s.List()
	if err != nil {
		return false
	}
	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	cutoff := time.Now().UTC().Add(-after)
	for _, j := range jobs {
		if j.Driver != DriverLoop || j.Status != Ready {
			continue
		}
		if !depsDone(j, status) {
			continue
		}
		if j.CreatedAt.Before(cutoff) {
			return true
		}
	}
	return false
}
