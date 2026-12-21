package taskrunner

// The fix-class gate (Nathan's rule, after the 2026-12-17 BOX-19
// incident): a fix-class job must ALWAYS start before a Plane run_task
// job. task-runner consumes the location queues (jobs.gpu/jobs.cpu/
// jobs.igpu) directly — RabbitMQ delivery carries the card and knows
// nothing of the job store's band order — so without a gate a background
// Plane job starts the moment plane-bridge publishes its schedule event,
// even while ready fix jobs wait for the local driver, and the task-
// runner entry settles running (the bridge never re-triggers a running
// entry, so the card can be held for days).
//
// The handler asks ReadyLocalFixes before it starts a card. When the
// list is not empty the job defers through the existing yield/wait path:
// the store entry settles skipped (never running), the message is acked,
// the card stays Ready, and the bridge's catch-up (default 5m) re-
// triggers the job — the same cycle a dependency wait uses. The Plane
// job proceeds on the first re-trigger after the fix backlog clears, so
// it can never hold the running slot behind one. Chat preemption is
// untouched (chat outranks everything).

import (
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// ReadyLocalFixes returns the ready fix-class jobs the local driver can
// run right now, highest priority first, then oldest. The predicate
// mirrors the local branch of agentjob.Store.LocalOutranksLoop: ready,
// effective class fix, a driver the local dispatcher runs ("" or local),
// dependencies all Done, and not backed off — except a runtime-hold
// back-off, which is the hold's own doing and clears on the next poll.
// Plane run_task entries and plan-worker runs never count: no local lane
// runs them. A store read error returns nil — the gate fails open, so a
// broken store never wedges the location lanes.
func ReadyLocalFixes(store *agentjob.Store, now time.Time) []agentjob.Job {
	jobs, err := store.List()
	if err != nil {
		return nil
	}
	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	var fixes []agentjob.Job
	for _, j := range jobs {
		if localFixRunnable(j, status, now) {
			fixes = append(fixes, j)
		}
	}
	sort.Slice(fixes, func(a, b int) bool {
		if fixes[a].Priority != fixes[b].Priority {
			return fixes[a].Priority > fixes[b].Priority
		}
		return fixes[a].CreatedAt.Before(fixes[b].CreatedAt)
	})
	return fixes
}

// localFixRunnable reports whether j is a ready fix-class job the local
// driver can pick up right now.
func localFixRunnable(j agentjob.Job, status map[string]string, now time.Time) bool {
	if j.Status != agentjob.Ready {
		return false
	}
	if agentjob.TaskRunnerOwned(j.ID) || agentjob.PlanWorkerOwned(j) {
		return false
	}
	if agentjob.EffectiveClass(j.Class, j.Source) != agentjob.ClassFix {
		return false
	}
	if j.Driver != "" && j.Driver != agentjob.DriverLocal {
		return false
	}
	for _, d := range j.DependsOn {
		if status[d] != agentjob.Done {
			return false
		}
	}
	// A backed-off job waits its turn (the local lane skips it while the
	// not_before stands); a runtime-hold back-off does not hide it —
	// that back-off is the hold's own doing and the next poll clears it.
	if t, ok := j.NotBeforeTime(); ok && j.NotBeforeReason != agentjob.BackoffRuntimeHold && now.Before(t) {
		return false
	}
	return true
}