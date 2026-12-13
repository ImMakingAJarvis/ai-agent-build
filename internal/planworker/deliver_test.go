package planworker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// --- fixtures ----------------------------------------------------------------

// deliverRegistry is the fixture registry: one enabled executor, the
// model the toy tasks are planned onto.
func deliverRegistry() *registry.File {
	return &registry.File{Models: []registry.Model{{
		ID: "qwen3.8-27b", Roles: []string{"executor"}, Enabled: true,
	}}}
}

func toyJob() *Job {
	return &Job{
		Trigger: "plan_epic",
		Board:   Board{URL: "http://plane.test", Workspace: "testws", Project: "B4T", ProjectID: "proj-1"},
		Item:    Item{ID: "epic-1", Name: "Toy epic", Description: "Build a toy.", SequenceID: 7},
		ModelID: "qwen3.8-27b",
		Effort:  "high",
		StoreID: "plan-1",
		EpicJob: "epic-1-rec",
	}
}

func toyTasks() TaskList {
	return TaskList{Epic: "epic-1", Tasks: []Task{
		{ID: "t1", Title: "Base", Description: "Build the base", AcceptanceCheck: "go test ./...", Size: "S", ExecutorModel: "qwen3.8-27b"},
		{ID: "t2", Title: "Top", Description: "Build the top", Files: []string{"a.go"}, Dependencies: []string{"t1"}, AcceptanceCheck: "go test ./...", Size: "M", ExecutorModel: "qwen3.8-27b"},
		{ID: "t3", Title: "Glue", Description: "Glue it together", Dependencies: []string{"t1", "t2"}, AcceptanceCheck: "make check", Size: "S", ExecutorModel: "qwen3.8-27b"},
	}}
}

func toyResult() *Result {
	return &Result{Plan: "# Plan\n\nSome plan.", Tasks: toyTasks(), Model: registry.Model{ID: "qwen3.8-27b"}}
}

// --- stubs ----------------------------------------------------------------------

// stubStore records the jobs the deliverer ingests. failOn, when set, makes
// the ingest of the job whose id contains it fail.
type stubStore struct {
	specs  []agentjob.Spec
	failOn string
	failErr error
}

func (s *stubStore) Ingest(sp agentjob.Spec) (bool, error) {
	if s.failOn != "" && strings.Contains(sp.ID, s.failOn) {
		return false, s.failErr
	}
	s.specs = append(s.specs, sp)
	return true, nil
}

// stubLoop records the loop events published. failOn makes the publish of
// the event whose job id contains it fail.
type stubLoop struct {
	events  []queue.LoopEvent
	failOn  string
	failErr error
}

func (s *stubLoop) PublishLoopEvent(_ context.Context, ev queue.LoopEvent) error {
	if s.failOn != "" && strings.Contains(ev.JobID, s.failOn) {
		return s.failErr
	}
	s.events = append(s.events, ev)
	return nil
}

// --- tests -----------------------------------------------------------------------

// TestDeliverIngestsOneJobPerTask is pf-5's acceptance on the worker side:
// a plan of three tasks ingests exactly three jobs, in plan order, each
// named from the plan job's store id, carrying the task's title, its
// executor, its acceptance check, the epic record as parent, and its
// blocked-by list mapped to the sibling job ids.
func TestDeliverIngestsOneJobPerTask(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	if err := d.Deliver(context.Background(), toyJob(), toyResult()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(st.specs) != 3 {
		t.Fatalf("ingested %d jobs, want 3 (one per task)", len(st.specs))
	}
	tasks := toyTasks().Tasks
	wantIDs := []string{"plan-1-t1", "plan-1-t2", "plan-1-t3"}
	for i, sp := range st.specs {
		if sp.ID != wantIDs[i] {
			t.Errorf("job %d: id = %q, want %q", i, sp.ID, wantIDs[i])
		}
		if sp.Title != tasks[i].Title {
			t.Errorf("job %d: title = %q, want %q", i, sp.Title, tasks[i].Title)
		}
		if sp.WantModel != tasks[i].ExecutorModel {
			t.Errorf("job %d: want_model = %q, want %q", i, sp.WantModel, tasks[i].ExecutorModel)
		}
		if sp.Class != agentjob.ClassBuild || sp.Source != "plan" {
			t.Errorf("job %d: class/source = %q/%q, want build/plan", i, sp.Class, sp.Source)
		}
		if sp.ParentID != "epic-1-rec" || sp.RootID != "epic-1-rec" {
			t.Errorf("job %d: parent/root = %q/%q, want the epic record", i, sp.ParentID, sp.RootID)
		}
		if len(sp.Acceptance) != 1 || sp.Acceptance[0] != tasks[i].AcceptanceCheck {
			t.Errorf("job %d: acceptance = %v, want [%s]", i, sp.Acceptance, tasks[i].AcceptanceCheck)
		}
		if !strings.Contains(sp.Instructions, planTaskMarker+tasks[i].ID) {
			t.Errorf("job %d: instructions lack the %q marker: %q", i, planTaskMarker+tasks[i].ID, sp.Instructions)
		}
		if !strings.Contains(sp.Instructions, tasks[i].Description) {
			t.Errorf("job %d: instructions lack the task description", i)
		}
	}
	// Deps: t2 waits on t1's job; t3 on both.
	if got := st.specs[1].DependsOn; len(got) != 1 || got[0] != "plan-1-t1" {
		t.Errorf("job t2 depends_on = %v, want [plan-1-t1]", got)
	}
	if got := st.specs[2].DependsOn; len(got) != 2 || got[0] != "plan-1-t1" || got[1] != "plan-1-t2" {
		t.Errorf("job t3 depends_on = %v, want [plan-1-t1 plan-1-t2]", got)
	}
}

// TestDeliverPublishesSubmittedEventPerTask is the other half: one
// task.submitted per task, keyed by the job it ingested, carrying the
// parent job and the card text for the item's description.
func TestDeliverPublishesSubmittedEventPerTask(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	if err := d.Deliver(context.Background(), toyJob(), toyResult()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(loop.events) != 3 {
		t.Fatalf("published %d events, want 3", len(loop.events))
	}
	for i, ev := range loop.events {
		if ev.Type != queue.EvTaskSubmitted {
			t.Errorf("event %d: type = %q, want %q", i, ev.Type, queue.EvTaskSubmitted)
		}
		if ev.JobID != st.specs[i].ID {
			t.Errorf("event %d: job id = %q, want the ingested job %q", i, ev.JobID, st.specs[i].ID)
		}
		var p queue.TaskPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			t.Fatalf("event %d: decode payload: %v", i, err)
		}
		if p.ParentJob != "epic-1-rec" {
			t.Errorf("event %d: parent_job = %q, want the epic record", i, p.ParentJob)
		}
		if p.Epic != "epic-1" {
			t.Errorf("event %d: epic = %q, want the epic work item", i, p.Epic)
		}
		if !strings.Contains(p.Summary, "Acceptance check") || !strings.Contains(p.Summary, toyTasks().Tasks[i].Description) {
			t.Errorf("event %d: summary is not the card text: %q", i, p.Summary)
		}
	}
}

// TestDeliverNoEpicRecordParentsToTheEpicItem is the board path: a plan
// job with no internal epic record leaves parent_job empty (the listener
// then parents the sub-item to the epic work item from epic).
func TestDeliverNoEpicRecordParentsToTheEpicItem(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{}
	job := toyJob()
	job.EpicJob = ""
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	if err := d.Deliver(context.Background(), job, toyResult()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	for i, sp := range st.specs {
		if sp.ParentID != "" || sp.RootID != "" {
			t.Errorf("job %d: parent/root = %q/%q, want empty on the board path", i, sp.ParentID, sp.RootID)
		}
	}
	var p queue.TaskPayload
	if err := json.Unmarshal(loop.events[0].Payload, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if p.ParentJob != "" || p.Epic != "epic-1" {
		t.Errorf("payload = %+v, want parent_job empty and epic epic-1", p)
	}
}

// TestDeliverReplanUsesReplanPlanRef checks the re-plan trigger, with no
// store id, falls back to its own deterministic plan ref for job ids.
func TestDeliverReplanUsesReplanPlanRef(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{}
	job := toyJob()
	job.Trigger = TriggerReplan
	job.StoreID = ""
	job.Comments = []string{"Split task two."}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	if err := d.Deliver(context.Background(), job, toyResult()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(st.specs) != 3 {
		t.Fatalf("ingested %d jobs, want 3", len(st.specs))
	}
	if st.specs[0].ID != "plane-replan_epic-epic-1-t1" {
		t.Errorf("job id = %q, want the replan plan ref", st.specs[0].ID)
	}
}

// TestDeliverRejectsUnknownExecutor checks the registry validation: a
// task whose executor is not an enabled executor rejects the whole plan
// and ingests nothing (no half-delivered plan).
func TestDeliverRejectsUnknownExecutor(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	res := toyResult()
	res.Tasks.Tasks[1].ExecutorModel = "no-such-model"
	err := d.Deliver(context.Background(), toyJob(), res)
	if err == nil {
		t.Fatal("Deliver accepted a task with an unknown executor model")
	}
	if !strings.Contains(err.Error(), "no-such-model") {
		t.Errorf("error = %v, want it to name the model", err)
	}
	if len(st.specs) != 0 || len(loop.events) != 0 {
		t.Errorf("ingested %d jobs and published %d events, want 0/0 (validated first)", len(st.specs), len(loop.events))
	}
}

// TestDeliverEmptyPlan checks a plan without tasks is rejected.
func TestDeliverEmptyPlan(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	res := toyResult()
	res.Tasks.Tasks = nil
	if err := d.Deliver(context.Background(), toyJob(), res); err == nil {
		t.Fatal("Deliver accepted a plan with no tasks")
	}
	if len(st.specs) != 0 || len(loop.events) != 0 {
		t.Errorf("ingested %d jobs and published %d events, want 0/0", len(st.specs), len(loop.events))
	}
}

// TestDeliverNoStoreOrPublisher checks a Deliverer missing either half
// fails cleanly instead of panicking.
func TestDeliverNoStoreOrPublisher(t *testing.T) {
	if err := (&Deliverer{Registry: deliverRegistry()}).Deliver(context.Background(), toyJob(), toyResult()); err == nil {
		t.Fatal("Deliver accepted a nil job store")
	}
	loop := &stubLoop{}
	if err := (&Deliverer{Loop: loop, Registry: deliverRegistry()}).Deliver(context.Background(), toyJob(), toyResult()); err == nil {
		t.Fatal("Deliver accepted a nil event publisher")
	}
	if len(loop.events) != 0 {
		t.Errorf("published %d events, want 0", len(loop.events))
	}
}

// TestDeliverIngestError checks an ingest failure surfaces and stops the
// delivery (the tasks after it are not ingested).
func TestDeliverIngestError(t *testing.T) {
	st := &stubStore{failOn: "plan-1-t2", failErr: errors.New("store full")}
	loop := &stubLoop{}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	err := d.Deliver(context.Background(), toyJob(), toyResult())
	if err == nil {
		t.Fatal("Deliver ignored the ingest error")
	}
	if !strings.Contains(err.Error(), "store full") {
		t.Errorf("error = %v, want it to wrap the ingest error", err)
	}
	if len(loop.events) != 1 {
		t.Errorf("published %d events, want 1 (the task before the failure)", len(loop.events))
	}
}

// TestDeliverPublishError checks a failing publish surfaces as an error.
func TestDeliverPublishError(t *testing.T) {
	st := &stubStore{}
	loop := &stubLoop{failOn: "plan-1-t2", failErr: errors.New("bus down")}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: deliverRegistry()}
	err := d.Deliver(context.Background(), toyJob(), toyResult())
	if err == nil {
		t.Fatal("Deliver ignored the publisher error")
	}
	if !strings.Contains(err.Error(), "bus down") {
		t.Errorf("error = %v, want it to wrap the publisher error", err)
	}
	if len(st.specs) != 2 {
		t.Errorf("ingested %d jobs, want 2 (the job before the failure)", len(st.specs))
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
	st := &stubStore{}
	loop := &stubLoop{}
	d := &Deliverer{Jobs: st, Loop: loop, Registry: reg, Policy: &pol}
	res := &Result{Tasks: TaskList{Epic: "e", Tasks: []Task{
		{ID: "a", Title: "A", Description: "do a", AcceptanceCheck: "x", Size: "S", ExecutorModel: "other-x"},
		{ID: "b", Title: "B", Description: "do b", AcceptanceCheck: "x", Size: "S", ExecutorModel: "local-x", Tags: []string{"Benchmark"}},
	}}}
	if err := d.Deliver(context.Background(), toyJob(), res); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if got := []string{st.specs[0].WantModel, st.specs[1].WantModel}; got[0] != "local-x" || got[1] != "cloud-x" {
		t.Errorf("models = %v, want [local-x cloud-x]", got)
	}
}