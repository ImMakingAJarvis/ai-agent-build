package agentjob

import "time"

// LocalOutranksLoop reports whether a ready local-driver job comes before
// every ready loop job in the one queue order (band, then priority). The
// runtime hold keeps local rounds off slot 0 while the loop has work, so
// without this a loop job of any class — a build review at priority 0 —
// held a fix at priority 1000 for as long as the loop had anything
// queued. loopd asks it before it claims or ticks, and drops the hold
// when it answers true, so agent-run can take the job. A job backed off
// for the runtime hold itself still counts: that back-off is this
// hold's doing, and the next poll clears it.
func (s *Store) LocalOutranksLoop() bool {
	jobs, err := s.List()
	if err != nil {
		return false
	}
	rank, err := s.bandRank()
	if err != nil {
		return false
	}
	type key struct{ band, prio int }
	before := func(a, b key) bool { return a.band < b.band || (a.band == b.band && a.prio > b.prio) }
	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	var loop, local *key
	for _, j := range jobs {
		if TaskRunnerOwned(j.ID) {
			continue
		}
		k := key{rank[EffectiveClass(j.Class, j.Source)], j.Priority}
		switch {
		case j.Driver == DriverLoop && (j.Status == Ready || j.Status == Claimed):
			if loop == nil || before(k, *loop) {
				loop = &k
			}
		case j.Status == Ready && (j.Driver == "" || j.Driver == DriverLocal):
			if !depsDone(j, status) {
				continue
			}
			if t, ok := j.NotBeforeTime(); ok && j.NotBeforeReason != BackoffRuntimeHold && time.Now().Before(t) {
				continue
			}
			if local == nil || before(k, *local) {
				local = &k
			}
		}
	}
	return loop != nil && local != nil && before(*local, *loop)
}

func depsDone(j Job, status map[string]string) bool {
	for _, d := range j.DependsOn {
		if status[d] != Done {
			return false
		}
	}
	return true
}
