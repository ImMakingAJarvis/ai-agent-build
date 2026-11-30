// waiting.go is the read side of the waiting and ready loop jobs for the
// overview and waiting pages (card ELR-125, M4.8b): ListReadyLoop names
// the ready DriverLoop jobs in exactly the order the loop's picker
// (NextLoop) would hand them out, and WaitingJobs lists the jobs parked
// waiting, with the wait fields the pages show (WaitReason,
// WaitingSince, Snapshot) on State.
package agentjob

// ListReadyLoop returns the ready DriverLoop jobs in NextLoop order —
// the band rank, then priority, then creation order of List — at most
// limit of them (card ELR-125, M4.8b). It runs the same Recover +
// SweepDeps walk as NextLoop, so the overview's "next" panel names the
// jobs loopd will actually run, in the order it will run them. Store
// errors answer the empty list: the panel is a read-only view and has no
// error channel of its own.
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
	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	out := []Job{}
	for _, j := range jobs {
		if j.Status != Ready || j.Driver != DriverLoop {
			continue
		}
		ok := true
		for _, d := range j.DependsOn {
			if status[d] != Done {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		out = append(out, j)
		if len(out) == limit {
			break
		}
	}
	return out
}

// WaitingJobs returns every job with status waiting, in List() order
// (card ELR-125, M4.8b). The wait fields the pages group and display —
// WaitReason, WaitingSince and the snapshot ref — are on State. Store
// errors answer the empty list, for the same reason as ListReadyLoop.
func (s *Store) WaitingJobs() []Job {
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
