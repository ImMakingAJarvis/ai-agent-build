// suspend.go is the loop's model-suspend gate (card m6-2c): while the
// model this loop drives is suspended, Step starts no tick and parks
// every ready job on the model (lifecycle rule 3). The marker lives in
// the store (M6.2b), so a loopd restart keeps the suspension; the loop
// only reads it.
package loop

import (
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lifecycle"
)

// Suspended reports whether this loop's model is suspended (card m6-2c):
// the loop drives a named model (Deps.Model != "") and that model
// carries its marker in the store. A loop with Deps.Model "" is never
// suspended, whatever markers the store holds.
func (l *Loop) Suspended() bool {
	m := l.deps.Model
	return m != "" && l.deps.Store.ModelSuspended(m)
}

// parkReadyForModel parks every ready job on the suspended model (card
// m6-2c): for each id in the ready list it runs lifecycle rule 3 —
// model.suspended takes a ready (or waiting) job to waiting with wait
// reason model — writes the new Status and WaitReason (and WaitingSince,
// as the other wait paths do), and removes the id from the ready list so
// Step assigns it no tick. It returns how many jobs it parked; a job
// whose state already carries the wait (a redelivered suspension) is
// left and not counted.
func (l *Loop) parkReadyForModel() (int, error) {
	l.mu.Lock()
	ids := append([]string(nil), l.ready...)
	l.mu.Unlock()

	parked := 0
	for _, id := range ids {
		j, err := l.deps.Store.Get(id)
		if err != nil {
			return parked, err
		}
		out := lifecycle.Transition(lifecycle.In{
			Status:     j.State.Status,
			WaitReason: j.State.WaitReason,
			Event:      queue.EvModelSuspended,
		})
		if !out.Changed {
			continue
		}
		st := j.State
		st.Status = out.Status
		st.WaitReason = out.WaitReason
		st.WaitingSince = l.deps.Now().UTC().Format(time.RFC3339)
		if err := l.deps.Store.SetStatus(id, st); err != nil {
			return parked, err
		}
		l.mu.Lock()
		l.removeReadyLocked(id)
		l.mu.Unlock()
		parked++
	}
	return parked, nil
}

// removeReadyLocked removes id from the ready list and forgets when it
// became ready (as dropFirstLocked does for the FIFO head): the job is
// parked, and a later Submit starts a fresh ready interval. The caller
// holds l.mu.
func (l *Loop) removeReadyLocked(id string) {
	for i, rid := range l.ready {
		if rid == id {
			delete(l.readyAt, id)
			l.ready = append(l.ready[:i], l.ready[i+1:]...)
			return
		}
	}
}
