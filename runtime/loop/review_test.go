// review_test.go covers card l1-4-queue-review (L1.4): when a
// driver:loop task becomes done, the loop idempotently queues its review
// child — the right fields, in the ready list; nothing when the loop is
// disabled or the task is a review/fix child itself; the round cap stops
// the loop with a review.escalated event; and Recover re-queues a review
// the restart would have lost.
package loop

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// reviewTaskID is the done driver:loop task the review tests queue a
// child for.
const reviewTaskID = "task-1"

// reviewSetup builds a loop over a fresh store with one done driver:loop
// task carrying a branch, a workspace and acceptance commands, the
// review loop enabled on a named review model.
func reviewSetup(t *testing.T) (*Loop, *agentjob.Store) {
	t.Helper()
	l, store, _ := newTickEnv(t, fake.New(1))
	l.deps.Config.ReviewEnabled = true
	l.deps.Config.ReviewModel = "review-model"
	if _, err := store.Ingest(agentjob.Spec{
		ID: reviewTaskID, Title: "build the widget", Instructions: "do it",
		Driver: "loop", Branch: "loop/task-1", Workspace: "/ws/task-1",
		Acceptance: []string{"go test ./...", "bash -n run.sh"},
	}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(reviewTaskID)
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Done
	if err := store.SetStatus(reviewTaskID, j.State); err != nil {
		t.Fatal(err)
	}
	return l, store
}

// reviewChildren returns every review-tagged job in the store.
func reviewChildren(t *testing.T, store *agentjob.Store) []agentjob.Job {
	t.Helper()
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []agentjob.Job
	for _, j := range jobs {
		if j.IsReview() {
			out = append(out, j)
		}
	}
	return out
}

// readyIDs copies the loop's ready list (the FIFO the tick takes from).
func readyIDs(l *Loop) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ready...)
}

// TestEnsureReviewQueuesChild: a done task gets one review child with
// the fields the card names — tag, driver, class, source, parent, root,
// workspace, branch, acceptance, want model, and a brief naming the
// reviewed task — and the child is in the ready list.
func TestEnsureReviewQueuesChild(t *testing.T) {
	l, store := reviewSetup(t)
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("EnsureReview: %v", err)
	}
	kids := reviewChildren(t, store)
	if len(kids) != 1 {
		t.Fatalf("review children = %d, want 1", len(kids))
	}
	c := kids[0]
	if !strings.HasPrefix(c.ID, "review-") || len(c.ID) != len("review-")+8 {
		t.Errorf("child id = %q, want \"review-\" + 8 hex chars", c.ID)
	}
	if c.Title != "review: build the widget" {
		t.Errorf("child title = %q, want %q", c.Title, "review: build the widget")
	}
	if c.Driver != agentjob.DriverLoop {
		t.Errorf("child driver = %q, want loop", c.Driver)
	}
	if c.Class != agentjob.ClassBuild {
		t.Errorf("child class = %q, want build", c.Class)
	}
	if c.Source != "review" {
		t.Errorf("child source = %q, want review", c.Source)
	}
	if c.ParentID != reviewTaskID {
		t.Errorf("child parent = %q, want %q", c.ParentID, reviewTaskID)
	}
	if c.RootID != reviewTaskID {
		t.Errorf("child root = %q, want %q (the parent's own id)", c.RootID, reviewTaskID)
	}
	if c.Workspace != "/ws/task-1" {
		t.Errorf("child workspace = %q, want the parent's /ws/task-1", c.Workspace)
	}
	if c.Branch != "loop/task-1" {
		t.Errorf("child branch = %q, want the parent's loop/task-1", c.Branch)
	}
	if want := []string{"go test ./...", "bash -n run.sh"}; !reflect.DeepEqual(c.Acceptance, want) {
		t.Errorf("child acceptance = %v, want %v", c.Acceptance, want)
	}
	if c.WantModel != "review-model" {
		t.Errorf("child want model = %q, want review-model", c.WantModel)
	}
	for _, want := range []string{reviewTaskID, "build the widget", "loop/task-1",
		"go test ./...", "bash -n run.sh", "VERDICT"} {
		if !strings.Contains(c.Instructions, want) {
			t.Errorf("child instructions missing %q:\n%s", want, c.Instructions)
		}
	}
	found := false
	for _, id := range readyIDs(l) {
		if id == c.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("child %s not in the ready list %v", c.ID, readyIDs(l))
	}
}

// TestEnsureReviewIdempotent: two calls queue one child, not two.
func TestEnsureReviewIdempotent(t *testing.T) {
	l, store := reviewSetup(t)
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("first EnsureReview: %v", err)
	}
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("second EnsureReview: %v", err)
	}
	if kids := reviewChildren(t, store); len(kids) != 1 {
		t.Fatalf("review children = %d, want 1", len(kids))
	}
	ready := 0
	for _, id := range readyIDs(l) {
		if strings.HasPrefix(id, "review-") {
			ready++
		}
	}
	if ready != 1 {
		t.Errorf("review ids in the ready list = %d, want 1", ready)
	}
}

// TestEnsureReviewDisabled: with the review loop off, a done task queues
// nothing.
func TestEnsureReviewDisabled(t *testing.T) {
	l, store := reviewSetup(t)
	l.deps.Config.ReviewEnabled = false
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("EnsureReview: %v", err)
	}
	if kids := reviewChildren(t, store); len(kids) != 0 {
		t.Fatalf("review children = %d, want 0 with the loop disabled", len(kids))
	}
}

// TestEnsureReviewSkipsReviewAndFixJobs: a done review child or fix
// child queues nothing (their own done paths settle them — L1.5), and
// neither does a done job on another driver.
func TestEnsureReviewSkipsReviewAndFixJobs(t *testing.T) {
	l, store := reviewSetup(t)
	for _, spec := range []agentjob.Spec{
		{ID: "review-old", Title: "review: old", Driver: "loop",
			Tags: []string{agentjob.TagReview}},
		{ID: "fix-old", Title: "fix: old", Driver: "loop",
			Tags: []string{agentjob.TagReviewFix}},
		{ID: "sonnet-old", Title: "sonnet task", Driver: "sonnet"},
	} {
		if _, err := store.Ingest(spec); err != nil {
			t.Fatal(err)
		}
		j, err := store.Get(spec.ID)
		if err != nil {
			t.Fatal(err)
		}
		j.Status = agentjob.Done
		if err := store.SetStatus(spec.ID, j.State); err != nil {
			t.Fatal(err)
		}
		if err := l.EnsureReview(spec.ID); err != nil {
			t.Fatalf("EnsureReview(%s): %v", spec.ID, err)
		}
	}
	if kids := reviewChildren(t, store); len(kids) != 1 {
		// Only the pre-seeded review-old counts; no new child anywhere.
		t.Fatalf("review children = %d, want just the seeded review-old", len(kids))
	}
	for _, j := range reviewChildren(t, store) {
		if j.ID != "review-old" {
			t.Errorf("unexpected review child %s queued", j.ID)
		}
	}
}

// TestEnsureReviewRoundCapEscalates: with the cap at 1 and one review
// already run for the task's root, a second done does not queue — it
// publishes review.escalated with the root and the round-cap reason.
func TestEnsureReviewRoundCapEscalates(t *testing.T) {
	l, store := reviewSetup(t)
	l.deps.Config.ReviewMaxRounds = 1
	// A review child from an earlier round, same root, different parent.
	if _, err := store.Ingest(agentjob.Spec{
		ID: "review-round1", Title: "review: earlier", Driver: "loop",
		Tags: []string{agentjob.TagReview}, ParentID: "task-0", RootID: reviewTaskID,
	}); err != nil {
		t.Fatal(err)
	}
	rec := &pubRec{}
	l.deps.Publish = rec.Publish
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("EnsureReview: %v", err)
	}
	if kids := reviewChildren(t, store); len(kids) != 1 || kids[0].ID != "review-round1" {
		t.Fatalf("review children = %+v, want just review-round1 (no new child)", kids)
	}
	events := rec.all()
	found := false
	for _, e := range events {
		if e.typ == reviewEscalated && e.jobID == reviewTaskID {
			found = true
			if e.data["root"] != reviewTaskID {
				t.Errorf("escalated root = %q, want %q", e.data["root"], reviewTaskID)
			}
			if e.data["reason"] != "review_max_rounds reached" {
				t.Errorf("escalated reason = %q, want %q", e.data["reason"], "review_max_rounds reached")
			}
		}
	}
	if !found {
		t.Errorf("no %s event for %s in %+v", reviewEscalated, reviewTaskID, events)
	}
}

// TestRecoverQueuesMissingReview: a done job whose review child never
// got queued (the process died between done and queue) gets its child
// from Recover.
func TestRecoverQueuesMissingReview(t *testing.T) {
	l, store := reviewSetup(t)
	if err := l.Recover([]string{reviewTaskID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	kids := reviewChildren(t, store)
	if len(kids) != 1 {
		t.Fatalf("review children = %d, want 1 after Recover", len(kids))
	}
	if kids[0].ParentID != reviewTaskID {
		t.Errorf("child parent = %q, want %q", kids[0].ParentID, reviewTaskID)
	}
	found := false
	for _, id := range readyIDs(l) {
		if id == kids[0].ID {
			found = true
		}
	}
	if !found {
		t.Errorf("child %s not in the ready list %v", kids[0].ID, readyIDs(l))
	}
}
