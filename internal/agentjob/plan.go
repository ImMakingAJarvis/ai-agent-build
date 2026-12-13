package agentjob

import "time"

// PlanReady returns every ready job that is runnable now — dependencies
// done, not_before passed, not task-runner owned — in the order the
// picker takes them: groups least-recently-served first, each group's
// best candidate first (the picker's own order, plan pq-2). It is the
// "Runnable now" list of the dashboard's queue plan view (card pq-3),
// which needs the whole runnable set, not just the picker's next pick.
//
// A view, not the picker: a group at PerEpicParallel still lists its
// jobs (they run when the cap clears), it spans every lane (the local
// and loop drivers alike — the page shows both), and it never runs
// Recover or SweepDeps, so reading the plan cannot move the queue.
func (s *Store) PlanReady() ([]Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	cands := s.readyCandidates(jobs, nil, func(Job) bool { return true }, time.Now().UTC())
	ordered, err := s.orderReady(cands, jobs)
	if err != nil {
		// The round-robin settings are unreadable (a corrupt served.json
		// or cap file): the view still answers with the runnable jobs in
		// List order rather than failing the page.
		return cands, nil
	}
	return ordered, nil
}