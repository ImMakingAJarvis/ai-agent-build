// waiting.go is the read side of the waiting and ready loop jobs for the
// overview and waiting pages (card ELR-125, M4.8b): ListReadyLoop names
// the ready DriverLoop jobs in exactly the order the loop's picker
// (NextLoop) would hand them out, and WaitingJobs lists the jobs parked
// waiting, with the wait fields the pages show (WaitReason,
// WaitingSince, Snapshot) on State.
package agentjob

import "time"

// ListReadyLoop returns the ready DriverLoop jobs in NextLoop order —
// the grouped picker's order (plan pq-2): band, then priority, then
// least-recently-served group, at most limit of them (card ELR-125,
// M4.8b). It runs the same Recover + SweepDeps walk as NextLoop, so the
// overview's "next" panel names the jobs loopd will actually run, in the
// order it will run them. Store errors answer the empty list: the panel
// is a read-only view and has no error channel of its own.
func (s *Store) ListReadyLoop(limit int) []Job {
	if limit <= 0 {
		return nil
	}
	// Loop claims only, as NextLoop: this runs inside loopd, where host
	// PIDs are invisible (RecoverLoopClaims).
	if err := s.RecoverLoopClaims(); err != nil {
		return nil
	}
	if _, err := s.SweepDeps(); err != nil {
		return nil
	}
	jobs, err := s.List()
	if err != nil {
		return nil
	}
	cands := s.readyCandidates(jobs, nil, func(j Job) bool { return j.Driver == DriverLoop }, time.Now().UTC())
	ordered, err := s.orderReady(cands, jobs)
	if err != nil {
		return nil
	}
	if len(ordered) > limit {
		ordered = ordered[:limit]
	}
	return ordered
}

// WaitingJobs returns every job with status waiting, in List() order
// (card ELR-125, M4.8b). The wait fields the pages group and display —
// WaitReason, WaitingSince and the snapshot ref — are on State. Store
// errors answer the empty list, for the same reason as ListReadyLoop.
// In the database modes the generated status column answers directly
// (dbWaiting, card agentjob-db-mirror); ListReadyLoop needs no dispatch
// of its own — it reads through List, which is already routed.
func (s *Store) WaitingJobs() []Job {
	if s.dbAuthoritative() {
		jobs, err := s.dbWaiting()
		if err != nil {
			return []Job{}
		}
		return jobs
	}
	jobs, err := s.List()
	if err != nil {
		return nil
	}
	out := []Job{}
	for _, j := range jobs {
		if j.Status == Waiting {
			out = append(out, j)
		}
	}
	return out
}
