// children.go — the task-tree reads of the job store (ELR M8.1a), moved
// out of store.go and routed by backend mode (card agentjob-db-mirror):
// in the database modes the parent_id filter runs in SQL (dbChildren),
// in files and dual it stays the List-then-filter walk. Both answers are
// the same jobs in the same order — sorted by ID, full documents.
package agentjob

import "sort"

// Children returns every job whose Spec.ParentID is parentID, sorted by
// ID; nil and nil when there are none. (ELR M8.1a: the store answers the
// task tree — which jobs are a given job's children.)
func (s *Store) Children(parentID string) ([]Job, error) {
	if s.dbAuthoritative() {
		// spec->>'parent_id' = $1, ordered by id — the same order the
		// files walk's resort leaves (card agentjob-db-mirror).
		return s.dbChildren(parentID)
	}
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range jobs {
		if j.ParentID == parentID {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

// OpenChildren counts the parentID children that are still open — status
// ready, claimed, running or waiting. Terminal (done, failed, skipped)
// and parked children are closed.
func (s *Store) OpenChildren(parentID string) (int, error) {
	children, err := s.Children(parentID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range children {
		switch c.Status {
		case Ready, Claimed, Running, Waiting:
			n++
		}
	}
	return n, nil
}