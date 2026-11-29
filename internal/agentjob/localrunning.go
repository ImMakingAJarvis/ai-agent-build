// LocalRunning (card ELR-118, M4.5c): until M5 the loop runtime and
// agent-run share one engine slot (slot 0), so loopd must not schedule
// over a running local job.
package agentjob

// LocalRunning reports whether a local job is live right now: a job with
// status claimed or running whose RanWith is "local" (started by
// agent-run on slot 0) and whose recorded PID is still alive — the same
// alive() rule Claim uses to recover dead claims, so a claimed/running
// local job whose PID is dead does not count.
func (s *Store) LocalRunning() bool {
	jobs, err := s.List()
	if err != nil {
		return false
	}
	for _, j := range jobs {
		if j.RanWith != "local" {
			continue
		}
		if j.Status != Claimed && j.Status != Running {
			continue
		}
		if alive(j.PID) {
			return true
		}
	}
	return false
}
