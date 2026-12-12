// queue.go — the ready list with positions and reasons (card m5-6e):
// the loop answers "what is in the queue and why in this order" from
// the same inputs it orders by: the store's ready loop jobs, the loop's
// own ready list, and Deps.Sched.
package loop

import (
	"fmt"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// readyTasks builds one sched.Task per id in the loop's ready list, in the
// list's order (card m5-6f): Step decides the next tick from this order, so
// the loop runs the queue the way the Queue page shows it. It is the ready
// half of QueueTasks — the two build each Task with the same queueTask, so
// the order the loop follows and the order the page shows are the same
// decision — and stops at the list: a store job that has not been submitted
// yet is not here (ClaimNext claims it first). The store and the ready list
// are read under the lock briefly; the computation runs without it.
func (l *Loop) readyTasks() ([]sched.Task, error) {
	l.mu.Lock()
	ready := append([]string(nil), l.ready...)
	readyAt := make(map[string]time.Time, len(l.readyAt))
	for id, ts := range l.readyAt {
		readyAt[id] = ts
	}
	l.mu.Unlock()

	jobs, err := l.deps.Store.List()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]agentjob.Job, len(jobs))
	for _, j := range jobs {
		byID[j.ID] = j
	}
	tasks := make([]sched.Task, 0, len(ready))
	for _, id := range ready {
		j, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("loop: ready job %s has no entry in the store", id)
		}
		tasks = append(tasks, queueTask(j, readyAt))
	}
	return tasks, nil
}

// QueueTasks builds one sched.Task per ready job: the ready list's tasks
// (readyTasks) plus every store job with Status Ready and driver loop that
// is not in the list yet — the jobs ClaimNext would claim next. Each task
// carries the job's class (empty means "build"), its pin, and when it
// became ready: readyAt when the loop knows it, else the job's CreatedAt.
// Waiting is false — these are ready jobs. The store and the ready list
// are read under the lock briefly; the computation runs without it.
func (l *Loop) QueueTasks() ([]sched.Task, error) {
	tasks, err := l.readyTasks()
	if err != nil {
		return nil, err
	}
	inReady := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		inReady[t.ID] = true
	}
	jobs, err := l.deps.Store.List()
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if j.Status != agentjob.Ready || j.Driver != agentjob.DriverLoop || inReady[j.ID] {
			continue
		}
		tasks = append(tasks, queueTask(j, nil))
	}
	return tasks, nil
}

// queueTask turns one ready job into its sched.Task (card m5-6e): the
// class is the spec's ("build" when the spec has none), the pin is the
// spec's, and ReadySince is when the loop first saw the job ready, else
// when the job was created.
func queueTask(j agentjob.Job, readyAt map[string]time.Time) sched.Task {
	class := j.Class
	if class == "" {
		class = agentjob.ClassBuild
	}
	ts, ok := readyAt[j.ID]
	if !ok {
		ts = j.CreatedAt
	}
	return sched.Task{ID: j.ID, Class: class, ReadySince: ts, Pin: j.Pin, Waiting: false}
}

// Queue reports where every ready job stands in the order and why:
// sched.Explain over the loop's own Deps.Sched and clock, so the view
// the owner reads is the same decision the loop works by.
func (l *Loop) Queue(freeSlots int) ([]sched.Entry, error) {
	tasks, err := l.QueueTasks()
	if err != nil {
		return nil, err
	}
	return sched.Explain(l.deps.Sched, l.deps.Now(), tasks, freeSlots), nil
}
