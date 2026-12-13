package planworker

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// --- fixtures ----------------------------------------------------------------

// deliverRegistry is the fixture registry: one enabled executor, the
// model the toy tasks are planned onto.
func deliverRegistry() *registry.File {
	return &registry.File{Models: []registry.Model{{
		ID: "test-model-1", Roles: []string{"executor"}, Enabled: true,
	}}}
}

func toyJob() *Job {
	return &Job{
		Trigger: "plan_epic",
		Board:   Board{URL: "http://plane.test", Workspace: "testws", Project: "B4T", ProjectID: "proj-1"},
		Item:    Item{ID: "epic-1", Name: "Toy epic", Description: "Build a toy.", SequenceID: 7},
		ModelID: "test-model-1",
		Effort:  "high",
	}
}

func toyTasks() TaskList {
	return TaskList{Epic: "epic-1", Tasks: []Task{
		{ID: "t1", Title: "Base", Description: "Build the base", AcceptanceCheck: "go test ./...", Size: "S", ExecutorModel: "test-model-1"},
		{ID: "t2", Title: "Top", Description: "Build the top", Files: []string{"a.go"}, Dependencies: []string{"t1"}, AcceptanceCheck: "go test ./...", Size: "M", ExecutorModel: "test-model-1"},
		{ID: "t3", Title: "Glue", Description: "Glue it together", Dependencies: []string{"t1", "t2"}, AcceptanceCheck: "make check", Size: "S", ExecutorModel: "test-model-1"},
	}}
}

func toyResult() *Result {
	return &Result{Plan: "# Plan\n\nSome plan.", Tasks: toyTasks(), Model: registry.Model{ID: "test-model-1"}}
}

// --- stub publisher ------------------------------------------------------------

// stubPublisher records the events the Deliverer publishes instead of
// going to the event bus. failOn, when set, makes the PublishPlaneTask
// call for that task id return an error.
type stubPublisher struct {
	events  []planetask.Event
	failOn  string
	failErr error
}

func (s *stubPublisher) PublishPlaneTask(_ context.Context, e planetask.Event) error {
	if s.failOn != "" && e.Title != "" && strings.Contains(e.Description, s.failOn) {
		return s.failErr
	}
	s.events = append(s.events, e)
	return nil
}

// --- tests -----------------------------------------------------------------------

// TestDeliverOneCreateEventPerTask is the card's acceptance: a plan of
// three tasks publishes exactly three create events, in plan order, each
// with the task's title, the executor model, the task description HTML
// and the plan/epic refs.
func TestDeliverOneCreateEventPerTask(t *testing.T) {
	pub := &stubPublisher{}
	d := &Deliverer{Events: pub, Registry: deliverRegistry()}
	if err := d.Deliver(context.Background(), toyJob(), toyResult()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(pub.events) != 3 {
		t.Fatalf("published %d events, want 3 (one per task)", len(pub.events))
	}
	tasks := toyTasks().Tasks
	for i, e := range pub.events {
		want := tasks[i]
		if e.Action != planetask.ActionCreate {
			t.Errorf("event %d: action = %q, want %q", i, e.Action, planetask.ActionCreate)
		}
		if e.PlanID != "plane-plan_epic-epic-1" {
			t.Errorf("event %d: PlanID = %q, want the plan job's ref plane-plan_epic-epic-1", i, e.PlanID)
		}
		if e.EpicID != "epic-1" {
			t.Errorf("event %d: EpicID = %q, want epic-1", i, e.EpicID)
		}
		if e.Title != want.Title {
			t.Errorf("event %d: Title = %q, want %q", i, e.Title, want.Title)
		}
		if e.Model != want.ExecutorModel {
			t.Errorf("event %d: Model = %q, want %q", i, e.Model, want.ExecutorModel)
		}
		if e.ItemID != "" {
			t.Errorf("event %d: ItemID = %q, want empty (a plan task, routed plane.plan.create)", i, e.ItemID)
		}
		desc := e.Description
		if !strings.Contains(desc, planTaskMarker+want.ID) {
			t.Errorf("event %d: description lacks the %q marker line: %q", i, planTaskMarker+want.ID, desc)
		}
		if !strings.Contains(desc, want.Description) {
			t.Errorf("event %d: description lacks the task description %q: %q", i, want.Description, desc)
		}
		if !strings.Contains(desc, want.AcceptanceCheck) {
			t.Errorf("event %d: description lacks the acceptance check: %q", i, desc)
		}
	}
}

// TestDeliverReplanUsesReplanPlanRef checks the re-plan trigger carries
// its own plan job ref (the same stable id the bridge dedupes on).
func TestDeliverReplanUsesReplanPlanRef(t *testing.T) {
	pub := &stubPublisher{}
	d := &Deliverer{Events: pub, Registry: deliverRegistry()}
	job := toyJob()
	job.Trigger = TriggerReplan
	job.Comments = []string{"Split task two."}
	if err := d.Deliver(context.Background(), job, toyResult()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(pub.events) != 3 {
		t.Fatalf("published %d events, want 3", len(pub.events))
	}
	for i, e := range pub.events {
		if e.PlanID != "plane-replan_epic-epic-1" {
			t.Errorf("event %d: PlanID = %q, want plane-replan_epic-epic-1", i, e.PlanID)
		}
	}
}

// TestDeliverRejectsUnknownExecutor checks the registry validation: a
// task whose executor is not an enabled executor rejects the whole plan
// and publishes nothing (no half-delivered plan).
func TestDeliverRejectsUnknownExecutor(t *testing.T) {
	pub := &stubPublisher{}
	d := &Deliverer{Events: pub, Registry: deliverRegistry()}
	res := toyResult()
	res.Tasks.Tasks[1].ExecutorModel = "no-such-model"
	err := d.Deliver(context.Background(), toyJob(), res)
	if err == nil {
		t.Fatal("Deliver accepted a task with an unknown executor model")
	}
	if !strings.Contains(err.Error(), "no-such-model") {
		t.Errorf("error = %v, want it to name the model", err)
	}
	if len(pub.events) != 0 {
		t.Errorf("published %d events, want 0 (validated before publishing)", len(pub.events))
	}
}

// TestDeliverEmptyPlan checks a plan without tasks is rejected.
func TestDeliverEmptyPlan(t *testing.T) {
	pub := &stubPublisher{}
	d := &Deliverer{Events: pub, Registry: deliverRegistry()}
	res := toyResult()
	res.Tasks.Tasks = nil
	if err := d.Deliver(context.Background(), toyJob(), res); err == nil {
		t.Fatal("Deliver accepted a plan with no tasks")
	}
	if len(pub.events) != 0 {
		t.Errorf("published %d events, want 0", len(pub.events))
	}
}

// TestDeliverNoPublisher checks a Deliverer without an event publisher
// fails cleanly instead of panicking.
func TestDeliverNoPublisher(t *testing.T) {
	d := &Deliverer{Registry: deliverRegistry()}
	if err := d.Deliver(context.Background(), toyJob(), toyResult()); err == nil {
		t.Fatal("Deliver accepted a nil event publisher")
	}
}

// TestDeliverPublishError checks a failing publish surfaces as an error.
func TestDeliverPublishError(t *testing.T) {
	pub := &stubPublisher{failOn: "Build the top", failErr: errors.New("bus down")}
	d := &Deliverer{Events: pub, Registry: deliverRegistry()}
	err := d.Deliver(context.Background(), toyJob(), toyResult())
	if err == nil {
		t.Fatal("Deliver ignored the publisher error")
	}
	if !strings.Contains(err.Error(), "bus down") {
		t.Errorf("error = %v, want it to wrap the publisher error", err)
	}
	if len(pub.events) != 1 {
		t.Errorf("recorded %d events, want 1 (the task before the failure)", len(pub.events))
	}
}

// TestDeliverGoHasNoPlaneImport is the card's grep acceptance, as a
// test: deliver.go must not import internal/plane (the marker constants
// stay in internal/plane for the bridge; this package keeps its own copy
// of the task marker string).
func TestDeliverGoHasNoPlaneImport(t *testing.T) {
	src, err := os.ReadFile("deliver.go")
	if err != nil {
		t.Fatalf("read deliver.go: %v", err)
	}
	if strings.Contains(string(src), `"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"`) {
		t.Error("deliver.go still imports internal/plane")
	}
	if strings.Contains(string(src), "plane.Client") {
		t.Error("deliver.go still references plane.Client")
	}
}

// TestDeliverEnforcesExecutorPolicy: an untagged task gets the default
// executor whatever the model wrote; a tagged one gets the cloud executor.
func TestDeliverEnforcesExecutorPolicy(t *testing.T) {
	reg := &registry.File{Models: []registry.Model{
		{ID: "local-x", Roles: []string{"executor"}, Enabled: true},
		{ID: "cloud-x", Roles: []string{"executor"}, Enabled: true},
		{ID: "other-x", Roles: []string{"executor"}, Enabled: true},
	}}
	pol := ExecutorPolicy{DefaultExecutor: "local-x", CloudExecutor: "cloud-x", CloudTags: []string{"benchmark"}}
	pub := &stubPublisher{}
	d := &Deliverer{Events: pub, Registry: reg, Policy: &pol}
	res := &Result{Tasks: TaskList{Epic: "e", Tasks: []Task{
		{ID: "a", Title: "A", Description: "do a", AcceptanceCheck: "x", Size: "S", ExecutorModel: "other-x"},
		{ID: "b", Title: "B", Description: "do b", AcceptanceCheck: "x", Size: "S", ExecutorModel: "local-x", Tags: []string{"Benchmark"}},
	}}}
	if err := d.Deliver(context.Background(), toyJob(), res); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if got := []string{pub.events[0].Model, pub.events[1].Model}; got[0] != "local-x" || got[1] != "cloud-x" {
		t.Errorf("models = %v, want [local-x cloud-x]", got)
	}
}
