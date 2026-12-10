// queue_test.go covers the queue view of card m5-6e: the ready list with
// positions and reasons — the loop answers "what is in the queue and why
// in this order" from the same inputs it orders by. The tests build on the
// loop test helpers (fake engine, temp store) with a mutable clock, the
// pattern of newSweepEnv (approval_sweep_test.go).
package loop

import (
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// queueNow is the base of the queue tests' mutable clock; the tests
// advance their own copy to age the queue.
var queueNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// newQueueEnv is newTickEnv (fake engine, temp store, job j1 ingested
// ready with driver loop) with Deps.Sched set and the clock made
// mutable.
func newQueueEnv(t *testing.T, params sched.Params) (*Loop, *agentjob.Store, *time.Time) {
	t.Helper()
	l, store, _ := newTickEnv(t, fake.New(1))
	l.deps.Sched = params
	now := queueNow
	l.deps.Now = func() time.Time { return now }
	return l, store, &now
}

// ingestLoopJob stores a ready loop job with the given class.
func ingestLoopJob(t *testing.T, store *agentjob.Store, id, class string) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{
		ID: id, Title: id, Instructions: id,
		Driver: agentjob.DriverLoop, Class: class, Workspace: "/ws/" + id,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestQueueEmpty: a loop with no ready jobs reports an empty queue.
func TestQueueEmpty(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := queueNow
	l := New(Deps{Store: store, Config: config.Default(), Now: func() time.Time { return now }})
	tasks, err := l.QueueTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Errorf("QueueTasks = %d tasks, want 0", len(tasks))
	}
	entries, err := l.Queue(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("Queue = %d entries, want 0", len(entries))
	}
}

// TestQueueIncludesStoreReady: a ready loop job the loop has not
// submitted yet shows in the queue — ClaimNext would claim it next — with
// its CreatedAt as ReadySince.
func TestQueueIncludesStoreReady(t *testing.T) {
	l, store, _ := newQueueEnv(t, sched.Params{})
	tasks, err := l.QueueTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != tickJobID {
		t.Fatalf("QueueTasks = %+v, want the store's ready job %s", tasks, tickJobID)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if !tasks[0].ReadySince.Equal(j.CreatedAt) {
		t.Errorf("ReadySince = %v, want the job's CreatedAt %v", tasks[0].ReadySince, j.CreatedAt)
	}
	if tasks[0].Class != agentjob.ClassBuild {
		t.Errorf("Class = %q, want %q (an empty spec class means build)", tasks[0].Class, agentjob.ClassBuild)
	}
	if tasks[0].Waiting {
		t.Error("Waiting = true, want false for a ready job")
	}
}

// TestQueueOrderByClassThenAge: a fix job submitted after the build jobs
// stands first — its reason names the fix priority — and inside a class
// the older job stands ahead ("waiting longer").
func TestQueueOrderByClassThenAge(t *testing.T) {
	params := sched.Params{Priorities: map[string]int{
		agentjob.ClassFix: 100, agentjob.ClassBuild: 10,
	}}
	l, store, now := newQueueEnv(t, params)
	ingestLoopJob(t, store, "j2", agentjob.ClassBuild)
	ingestLoopJob(t, store, "j3", agentjob.ClassFix)
	if err := l.Submit(tickJobID); err != nil { // the build job, first
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	if err := l.Submit("j2"); err != nil { // the second build job, later
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	if err := l.Submit("j3"); err != nil { // the fix job, last
		t.Fatal(err)
	}

	entries, err := l.Queue(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("Queue = %d entries, want 3", len(entries))
	}
	if entries[0].ID != "j3" || entries[0].Position != 1 {
		t.Errorf("position 1 = %s (%d), want the fix job j3 at position 1", entries[0].ID, entries[0].Position)
	}
	if !strings.Contains(entries[0].Reason, "fix priority") {
		t.Errorf("position 1 reason = %q, want it to name the fix priority", entries[0].Reason)
	}
	if entries[1].ID != tickJobID || entries[2].ID != "j2" {
		t.Errorf("positions 2-3 = %s, %s, want the build jobs oldest first", entries[1].ID, entries[2].ID)
	}
	if !strings.Contains(entries[2].Reason, "waiting longer") {
		t.Errorf("j2 reason = %q, want the older build job named as the cause", entries[2].Reason)
	}
}

// TestQueueAgesWithClock: the queue ages by the loop's clock — advancing
// it 10 minutes grows the task's effective priority by the aging.
func TestQueueAgesWithClock(t *testing.T) {
	params := sched.Params{
		Priorities:       map[string]int{agentjob.ClassBuild: 10},
		AgingPerMinute:   1,
		ReservationFloor: 100,
	}
	l, _, now := newQueueEnv(t, params)
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	entries, err := l.Queue(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("Queue = %d entries, want 1", len(entries))
	}
	if entries[0].Effective != 10 {
		t.Fatalf("Effective = %v just after the submit, want the base 10", entries[0].Effective)
	}

	*now = now.Add(10 * time.Minute)
	entries, err = l.Queue(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("Queue = %d entries, want 1", len(entries))
	}
	if entries[0].Effective != 20 {
		t.Errorf("Effective = %v after 10 minutes, want base 10 + 10 x 1/min = 20", entries[0].Effective)
	}
	if !strings.Contains(entries[0].Reason, "aging") {
		t.Errorf("reason = %q, want the aging part named", entries[0].Reason)
	}
}

// TestQueueHonoursPin: a pin set by the owner (Store.SetPins) puts the
// job first regardless of class — the reason starts "pinned at position
// 1".
func TestQueueHonoursPin(t *testing.T) {
	l, store, _ := newQueueEnv(t, sched.Params{})
	ingestLoopJob(t, store, "j2", agentjob.ClassBackground)
	if err := store.SetPins([]string{"j2"}); err != nil {
		t.Fatal(err)
	}
	entries, err := l.Queue(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("Queue = %d entries, want 2", len(entries))
	}
	if entries[0].ID != "j2" || entries[0].Position != 1 {
		t.Errorf("position 1 = %s (%d), want the pinned background job j2", entries[0].ID, entries[0].Position)
	}
	if !strings.HasPrefix(entries[0].Reason, "pinned at position 1") {
		t.Errorf("reason = %q, want it to start %q", entries[0].Reason, "pinned at position 1")
	}
	if entries[1].ID != tickJobID {
		t.Errorf("position 2 = %s, want the build job %s", entries[1].ID, tickJobID)
	}
}

// TestQueueSkipsHeld: a job the owner held (Store.Hold) is out of the
// queue view.
func TestQueueSkipsHeld(t *testing.T) {
	l, store, _ := newQueueEnv(t, sched.Params{})
	ingestLoopJob(t, store, "j2", agentjob.ClassBuild)
	if err := store.Hold(tickJobID, "owner hold"); err != nil {
		t.Fatal(err)
	}
	tasks, err := l.QueueTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != "j2" {
		t.Fatalf("QueueTasks = %+v, want only the unheld job j2", tasks)
	}
}

// TestQueueStartsFlag: with one free slot, only position 1 starts.
func TestQueueStartsFlag(t *testing.T) {
	l, store, _ := newQueueEnv(t, sched.Params{})
	ingestLoopJob(t, store, "j2", agentjob.ClassBuild)
	ingestLoopJob(t, store, "j3", agentjob.ClassBuild)
	entries, err := l.Queue(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("Queue = %d entries, want 3", len(entries))
	}
	for i, e := range entries {
		if want := i == 0; e.Starts != want {
			t.Errorf("position %d Starts = %v, want %v", e.Position, e.Starts, want)
		}
	}
}
