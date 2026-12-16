// children.go answers the task tree: which jobs are a given job's children
// (ELR M8.1a) and how many of them are still open. Moved here with the db
// read path (card pgq-13): the db modes answer both from Postgres — the
// children of a parent by spec->>'parent_id' — instead of walking every
// job and filtering in Go.
package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
)

// Children returns every job whose Spec.ParentID is parentID, sorted by
// ID; nil and nil when there are none. (ELR M8.1a: the store answers the
// task tree — which jobs are a given job's children.)
func (s *Store) Children(parentID string) ([]Job, error) {
	if s.readsDB() {
		return s.childrenDB(parentID)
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
	sortJobsByID(out)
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

// childrenDB selects the parentID children in Postgres, ordered by ID.
// The parent link is spec->>'parent_id' (Spec.ParentID's json tag); there
// is no index on it yet — the tree is small per parent, and a migration
// that indexes it belongs with the query-plan cards, not this one.
func (s *Store) childrenDB(parentID string) ([]Job, error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	rows, err := pool.Query(ctx,
		`SELECT spec, state FROM jobs WHERE spec->>'parent_id' = $1 ORDER BY id`, parentID)
	if err != nil {
		return nil, fmt.Errorf("agentjob: children of %s: %w", parentID, err)
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return nil, fmt.Errorf("agentjob: children of %s: %w", parentID, err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return nil, fmt.Errorf("agentjob: children of %s: %w", parentID, err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("agentjob: children of %s: %w", parentID, err)
	}
	return out, nil
}

// scanJob builds a Job from its two document bytes, applying the mu-3
// owner fallback every reader gets (Get has always done it; the db read
// path does it once, here, for all of its queries).
func scanJob(specB, stateB []byte) (Job, error) {
	var j Job
	if err := json.Unmarshal(specB, &j.Spec); err != nil {
		return j, err
	}
	if j.Owner == "" {
		j.Owner = DefaultOwner
	}
	if err := json.Unmarshal(stateB, &j.State); err != nil {
		return j, err
	}
	return j, nil
}

// sortJobsByID orders children by ID, the order Children has always
// returned them in.
func sortJobsByID(jobs []Job) {
	for i := 1; i < len(jobs); i++ {
		for j := i; j > 0 && jobs[j-1].ID > jobs[j].ID; j-- {
			jobs[j-1], jobs[j] = jobs[j], jobs[j-1]
		}
	}
}

