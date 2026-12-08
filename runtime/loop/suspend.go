// suspend.go is the loop's model-suspend gate (cards m6-2c, m6-2e):
// while the model this loop drives is suspended, Step starts no tick and
// parks every ready job on the model (lifecycle rule 3). The marker
// lives in the store (M6.2b), so a loopd restart keeps the suspension;
// the loop only reads it. Suspend (m6-2e) is the first half of the
// suspend: it sets the marker, waits out a running tick's grace,
// preempts it when it does not fit, and parks everything ready on the
// model.
package loop

import (
	"context"
	"errors"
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

// TickJob reports the id of the job in the running tick (card m6-2d),
// or "" when no tick is running — the suspend gate, the local-running
// gate and the budget exits all start no tick, and Step clears tickJob
// with inTick on every tick exit.
func (l *Loop) TickJob() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.tickJob
}

// WaitTickEnd waits for the running tick to end (card m6-2d): it polls
// every 20 ms and returns true as soon as no tick is running. It
// returns false when max passes first or ctx is done; max <= 0 checks
// once and returns false while a tick is still running.
func (l *Loop) WaitTickEnd(ctx context.Context, max time.Duration) bool {
	deadline := time.Time{}
	if max > 0 {
		deadline = time.Now().Add(max)
	}
	for {
		if l.TickJob() == "" {
			return true
		}
		if max <= 0 {
			return false
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// ErrSuspendBusy is Suspend's error when the running tick did not end
// within the grace and the post-preemption wait (card m6-2e): the model
// is still marked suspended — the next Step parks everything ready, and
// a retry of Suspend continues where this one left off.
var ErrSuspendBusy = errors.New("loop: tick did not stop")

// SuspendResult is what Suspend did (card m6-2e): Parked lists the ids
// of the ready jobs moved to waiting on the model, Preempted is the id
// of the job whose running tick was cut, "" when no tick was cut.
type SuspendResult struct {
	Parked    []string
	Preempted string
}

// Suspend suspends the model this loop drives (card m6-2e), the first
// half of the suspend: the model is marked suspended in the store
// (idempotent — a second call just continues), a running tick gets up
// to grace to finish, and one that does not is preempted (its partial
// reply is discarded, the job goes back to ready, where the park below
// picks it up). When the tick does not end within grace plus the 5 s
// post-preemption wait, Suspend returns what it did so far and
// ErrSuspendBusy — the marker stays set, so the next Step parks
// everything and a retry of Suspend continues. Warm slots are not
// touched here (card m6-2f).
func (l *Loop) Suspend(ctx context.Context, grace time.Duration) (SuspendResult, error) {
	var res SuspendResult
	if l.deps.Model == "" {
		return res, errors.New("loop: no model to suspend")
	}
	if err := l.deps.Store.SetModelSuspended(l.deps.Model, true); err != nil {
		return res, err
	}
	if !l.WaitTickEnd(ctx, grace) {
		if job := l.TickJob(); job != "" && l.Preempt(job) {
			res.Preempted = job
		}
		if !l.WaitTickEnd(ctx, 5*time.Second) {
			return res, ErrSuspendBusy
		}
	}
	parked, err := l.parkReadyForModel()
	if err != nil {
		return res, err
	}
	res.Parked = parked
	return res, nil
}

// parkReadyForModel parks every ready job on the suspended model (card
// m6-2c; it returns the ids it parked from card m6-2e): for each id in
// the ready list it runs lifecycle rule 3 — model.suspended takes a
// ready (or waiting) job to waiting with wait reason model — writes the
// new Status and WaitReason (and WaitingSince, as the other wait paths
// do), and removes the id from the ready list so Step assigns it no
// tick. It returns the ids it parked; a job whose state already carries
// the wait (a redelivered suspension) is left and not listed.
func (l *Loop) parkReadyForModel() ([]string, error) {
	l.mu.Lock()
	ids := append([]string(nil), l.ready...)
	l.mu.Unlock()

	parked := []string{}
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
		parked = append(parked, id)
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
