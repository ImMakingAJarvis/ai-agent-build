// suspend.go is the loop's model-suspend gate (cards m6-2c, m6-2e,
// m6-2f): while the model this loop drives is suspended, Step starts no
// tick and parks every ready job on the model (lifecycle rule 3). The
// marker lives in the store (M6.2b), so a loopd restart keeps the
// suspension; the loop only reads it. Suspend is the whole suspend: it
// sets the marker, waits out a running tick's grace, preempts it when it
// does not fit, parks everything ready on the model, snapshots and
// erases every warm slot (the engine is about to die), and publishes a
// model.suspended event for each parked job.
package loop

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lifecycle"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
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

// SuspendResult is what Suspend did (cards m6-2e, m6-2f): Parked lists
// the ids of the ready jobs moved to waiting on the model, Preempted is
// the id of the job whose running tick was cut, "" when no tick was cut,
// Snapshots the ids of the jobs whose warm cache was saved to a
// snapshot, and Erased the number of warm slots erased.
type SuspendResult struct {
	Parked    []string
	Preempted string
	Snapshots []string
	Erased    int
}

// Suspend suspends the model this loop drives (cards m6-2e, m6-2f): the
// model is marked suspended in the store (idempotent — a second call
// just continues), a running tick gets up to grace to finish, and one
// that does not is preempted (its partial reply is discarded, the job
// goes back to ready, where the park below picks it up). Then every
// ready job is parked on the model, every warm slot is saved (when its
// cache is worth keeping) and erased — the engine is about to die — and
// each parked job gets its model.suspended event. When the tick does
// not end within grace plus the 5 s post-preemption wait, Suspend
// returns what it did so far and ErrSuspendBusy — the marker stays set,
// so the next Step parks everything and a retry of Suspend continues.
// Likewise when a slot still runs a tick (ErrSlotBusy): the slot is
// left warm and Suspend ends with ErrSuspendBusy, its snapshots and
// events already done, for the retry to continue.
func (l *Loop) Suspend(ctx context.Context, grace time.Duration) (SuspendResult, error) {
	var res SuspendResult
	if l.deps.Model == "" {
		return res, errors.New("loop: no model to suspend")
	}
	if err := l.deps.Store.SetModelSuspended(l.deps.Model, true); err != nil {
		return res, err
	}
	// The gauge mirrors the marker — 1 from now until Resume clears it
	// — and the histogram records how long this Suspend took, observed
	// through every return path (card m6-2l).
	start := l.deps.Now()
	l.deps.Metrics.setModelSuspended(true)
	defer func() {
		l.deps.Metrics.observeSuspend(l.deps.Now().Sub(start), res.Preempted != "", len(res.Snapshots))
	}()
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

	// Every warm slot loses its cache when the engine dies: a cache of
	// at least SnapshotMinTokens is saved to "<job>.bin" first, then the
	// slot is erased (EraseWarm does both). A slot still running a tick
	// is left as it is; Suspend reports it busy at the end (card m6-2f).
	busy := false
	if l.deps.Slots != nil {
		for _, r := range l.deps.Slots.Resident() {
			if r.Job == "" {
				continue // cold: nothing to save or erase
			}
			if r.Running {
				busy = true
				continue
			}
			prev := l.snapshotFile(r.Job)
			if err := l.deps.Slots.EraseWarm(ctx, r.Slot); err != nil {
				if errors.Is(err, slot.ErrSlotBusy) {
					busy = true
					continue
				}
				return res, fmt.Errorf("loop: snapshot slot %d: %w", r.Slot, err)
			}
			res.Erased++
			if file := l.snapshotFile(r.Job); file != "" && file != prev {
				res.Snapshots = append(res.Snapshots, r.Job)
			}
		}
	}

	// Each parked job gets its model.suspended event, naming the model
	// it is parked on (card m6-2f).
	if l.deps.Publish != nil {
		for _, id := range res.Parked {
			l.deps.Publish(id, queue.EvModelSuspended, map[string]string{"model": l.deps.Model})
		}
	}
	if busy {
		return res, ErrSuspendBusy
	}
	return res, nil
}

// ResumeResult is what Resume did (card m6-2g): Released lists the ids
// of the jobs that were waiting on the model and are now ready and
// submitted; StillWaiting the ids that stay waiting — on an open
// operation (children: 0 until M8, so nothing yet).
type ResumeResult struct {
	Released     []string
	StillWaiting []string
}

// Resume undoes Suspend (card m6-2g): the model's marker is cleared in
// the store first — a crash after the clear leaves the jobs waiting on
// the model, which the next Resume or the startup sweep releases — and
// every job still waiting on the model is settled: one with an open
// operation stays waiting, now on the operation (lifecycle rule 4), and
// one without goes ready and is submitted. No snapshot is restored
// here: slot.Acquire restores it when the job's first tick takes a
// slot (card m6-2f). Resuming with the marker already off is not an
// error: the sweep still runs, and it is how orphaned waits are
// released.
func (l *Loop) Resume(ctx context.Context) (ResumeResult, error) {
	var res ResumeResult
	if l.deps.Model == "" {
		return res, errors.New("loop: no model to resume")
	}
	if err := l.deps.Store.SetModelSuspended(l.deps.Model, false); err != nil {
		return res, err
	}
	l.deps.Metrics.setModelSuspended(false) // the gauge mirrors the marker (card m6-2l)
	for _, j := range l.deps.Store.WaitingJobs() {
		if j.State.WaitReason != agentjob.WaitModel {
			continue
		}
		open, err := l.openOps(j.ID)
		if err != nil {
			return res, err
		}
		out := lifecycle.Transition(lifecycle.In{
			Status:     j.State.Status,
			WaitReason: j.State.WaitReason,
			Event:      queue.EvModelResumed,
			OpenOps:    open, // OpenChildren stays 0 until M8.
		})
		st := j.State
		st.Status = out.Status
		st.WaitReason = out.WaitReason
		if err := l.deps.Store.SetStatus(j.ID, st); err != nil {
			return res, err
		}
		if out.Status == agentjob.Ready {
			if err := l.Submit(j.ID); err != nil {
				return res, err
			}
			res.Released = append(res.Released, j.ID)
		} else {
			res.StillWaiting = append(res.StillWaiting, j.ID)
		}
		if l.deps.Publish != nil {
			l.deps.Publish(j.ID, queue.EvModelResumed, map[string]string{"model": l.deps.Model})
		}
	}
	return res, nil
}

// openOps counts the job's operations that have not finished (card
// m6-2g): pending, awaiting approval or running ops keep a resumed job
// waiting on the operation.
func (l *Loop) openOps(jobID string) (int, error) {
	ops, err := l.deps.Store.Ops(jobID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, op := range ops {
		if !op.Finished() {
			n++
		}
	}
	return n, nil
}

// snapshotFile is the file of the job's recorded snapshot — "" when the
// job has none or the store does not know it (a slot warm for the chat
// owner carries no store job): Suspend compares it around EraseWarm to
// tell which caches were saved (card m6-2f).
func (l *Loop) snapshotFile(jobID string) string {
	j, err := l.deps.Store.Get(jobID)
	if err != nil || j.Snapshot == nil {
		return ""
	}
	return j.Snapshot.File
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
// became ready: the job left the list (ticked or parked), and a later Submit starts a fresh ready interval. The caller
// holds l.mu.
func (l *Loop) removeReadyLocked(id string) {
	for i, rid := range l.ready {
		if rid == id {
			delete(l.readyAt, id)
			delete(l.starveWarned, id)
			l.ready = append(l.ready[:i], l.ready[i+1:]...)
			return
		}
	}
}
