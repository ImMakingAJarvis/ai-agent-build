package main

// plan-deliver tests: a hand-filed plan's task list goes into the store
// as one job per card, with the plan job's own epic record as parent, and
// one task.submitted loop event per card (pf-5, docs/plane-to-queue.md).
// The queue connection is swapped for a recorder, so no redis is needed.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// recordingConn collects the loop events a delivery publishes.
type recordingConn struct {
	events []queue.LoopEvent
}

func (c *recordingConn) PublishLoopEvent(_ context.Context, ev queue.LoopEvent) error {
	c.events = append(c.events, ev)
	return nil
}
func (c *recordingConn) Close() {}

const testRegistry = `
models:
  - id: local-exec
    display_name: Local executor
    location: local
    engine: llama.cpp
    endpoint: http://localhost:11434/v1
    roles: [executor, planner]
    context_tokens: 32768
    vram_gb: 8
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
    capabilities: [chat]
  - id: cloud-exec
    display_name: Cloud executor
    location: cloud
    engine: anthropic
    endpoint: https://api.anthropic.com
    roles: [executor, planner, reviewer]
    context_tokens: 200000
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 3
    enabled: true
    home_location: cloud
    fallback_location: cloud
    capabilities: [chat]
`

// seedPlanJob files a planning job whose instructions name an epic record,
// the shape cmd/worker's plan handler stores.
func seedPlanJob(t *testing.T, s *agentjob.Store, id, epicJob string) {
	t.Helper()
	instr, err := json.Marshal(map[string]any{
		"trigger":  planworker.TriggerPlan,
		"model_id": "local-exec",
		"board":    map[string]string{"url": "http://plane.example", "workspace": "ws", "project": "QDB"},
		"item":     map[string]any{"id": "QDB-1", "name": "the epic"},
		"epic_job": epicJob,
	})
	if err != nil {
		t.Fatal(err)
	}
	sp := agentjob.Spec{
		ID:           id,
		Title:        "Plan: the epic",
		Source:       "upload",
		Class:        agentjob.ClassBuild,
		WantModel:    "local-exec",
		Instructions: string(instr),
	}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatal(err)
	}
}

// writeTaskList writes a two-card task list: pgq-a has no dependencies and
// runs local, pgq-b is blocked by it and names the cloud executor.
func writeTaskList(t *testing.T, dir string) string {
	t.Helper()
	list := planworker.TaskList{
		Epic: "QDB-1",
		Tasks: []planworker.Task{
			{
				ID:              "pgq-a",
				Title:           "pgq-a — first card",
				Description:     "Build the store.",
				Files:           []string{"cmd/jarvis-jobs/main.go"},
				AcceptanceCheck: "go test ./internal/agentjob/...",
				Size:            "S",
				ExecutorModel:   "local-exec",
			},
			{
				ID:              "pgq-b",
				Title:           "pgq-b — second card",
				Description:     "Migrate the live store.",
				Dependencies:    []string{"pgq-a"},
				AcceptanceCheck: "jarvis-jobs db status",
				Size:            "M",
				ExecutorModel:   "cloud-exec",
			},
		},
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// planDeliverEnv points the command at a temp registry and the repo's
// prompts dir, and swaps the queue for rec.
func planDeliverEnv(t *testing.T, s *agentjob.Store, rec *recordingConn, jobsID, tasksPath string, extra ...string) {
	t.Helper()
	regDir := t.TempDir()
	regPath := filepath.Join(regDir, "models.yaml")
	if err := os.WriteFile(regPath, []byte(testRegistry), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := openLoopConn
	openLoopConn = func() (loopConn, error) { return rec, nil }
	t.Cleanup(func() { openLoopConn = orig })

	args := append([]string{
		"--job", jobsID,
		"--tasks", tasksPath,
		"--registry", regPath,
		"--prompts", "../../prompts",
		"--keep-executor",
	}, extra...)
	if err := cmdPlanDeliver(s, args, strings.NewReader("")); err != nil {
		t.Fatalf("plan-deliver %v: %v", args, err)
	}
}

// TestPlanDeliverFilesCardsAsJobs is the job's acceptance check: the cards
// land in the store with their ids, deps, executors and acceptance checks
// kept, parented to the epic record, and each one publishes a
// task.submitted event carrying its card.
func TestPlanDeliverFilesCardsAsJobs(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedPlanJob(t, s, "plan-1", "epic-1")
	tasks := writeTaskList(t, t.TempDir())
	rec := &recordingConn{}
	planDeliverEnv(t, s, rec, "plan-1", tasks)

	if len(rec.events) != 2 {
		t.Fatalf("published %d events, want 2", len(rec.events))
	}
	for i, ev := range rec.events {
		if ev.Type != queue.EvTaskSubmitted {
			t.Errorf("event %d: type = %q, want %q", i, ev.Type, queue.EvTaskSubmitted)
		}
		if want := planworker.TaskJobID("plan-1", i); ev.JobID != want {
			t.Errorf("event %d: job = %q, want %q", i, ev.JobID, want)
		}
		var p queue.TaskPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.ParentJob != "epic-1" {
			t.Errorf("event %d: payload parent = %q, want epic-1", i, p.ParentJob)
		}
		if p.Epic != "QDB-1" {
			t.Errorf("event %d: payload epic = %q, want QDB-1", i, p.Epic)
		}
	}

	a, err := s.Get("plan-1-t1")
	if err != nil {
		t.Fatal(err)
	}
	if a.WantModel != "local-exec" {
		t.Errorf("t1 executor = %q, want local-exec", a.WantModel)
	}
	if len(a.ParentID) == 0 || a.ParentID != "epic-1" {
		t.Errorf("t1 parent = %q, want epic-1", a.ParentID)
	}
	if a.RootID != "epic-1" {
		t.Errorf("t1 root = %q, want epic-1", a.RootID)
	}
	if !strings.Contains(a.Instructions, "plan-task: pgq-a") {
		t.Errorf("t1 instructions lack the card marker: %q", a.Instructions)
	}
	if !strings.Contains(a.Instructions, "go test ./internal/agentjob/...") {
		t.Errorf("t1 instructions lack the acceptance check: %q", a.Instructions)
	}
	if len(a.DependsOn) != 0 {
		t.Errorf("t1 deps = %v, want none", a.DependsOn)
	}

	b, err := s.Get("plan-1-t2")
	if err != nil {
		t.Fatal(err)
	}
	if b.WantModel != "cloud-exec" {
		t.Errorf("t2 executor = %q, want cloud-exec (kept as written)", b.WantModel)
	}
	if len(b.DependsOn) != 1 || b.DependsOn[0] != "plan-1-t1" {
		t.Errorf("t2 deps = %v, want [plan-1-t1]", b.DependsOn)
	}
}

// TestPlanDeliverPolicyOverridesExecutor is the other half of
// --keep-executor: without it the default policy assigns every task the
// default executor, whatever the card named.
func TestPlanDeliverPolicyOverridesExecutor(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedPlanJob(t, s, "plan-2", "epic-2")
	tasks := writeTaskList(t, t.TempDir())
	rec := &recordingConn{}

	t.Setenv("PLAN_DEFAULT_EXECUTOR", "local-exec")
	t.Setenv("PLAN_CLOUD_EXECUTOR", "cloud-exec")
	regDir := t.TempDir()
	regPath := filepath.Join(regDir, "models.yaml")
	if err := os.WriteFile(regPath, []byte(testRegistry), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := openLoopConn
	openLoopConn = func() (loopConn, error) { return rec, nil }
	t.Cleanup(func() { openLoopConn = orig })

	err = cmdPlanDeliver(s, []string{
		"--job", "plan-2", "--tasks", tasks,
		"--registry", regPath, "--prompts", "../../prompts",
	}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Get("plan-2-t2")
	if err != nil {
		t.Fatal(err)
	}
	if b.WantModel != "local-exec" {
		t.Errorf("t2 executor = %q, want the policy default local-exec", b.WantModel)
	}
}

// TestPlanDeliverDryRunWritesNothing: a dry run validates and reports, and
// files nothing.
func TestPlanDeliverDryRunWritesNothing(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedPlanJob(t, s, "plan-3", "epic-3")
	tasks := writeTaskList(t, t.TempDir())
	rec := &recordingConn{}
	planDeliverEnv(t, s, rec, "plan-3", tasks, "--dry-run")

	if len(rec.events) != 0 {
		t.Errorf("dry run published %d events, want 0", len(rec.events))
	}
	if _, err := s.Get("plan-3-t1"); err == nil {
		t.Error("dry run filed a job")
	}
}

// TestPlanDeliverRejectsUnknownExecutor: a card whose executor is not an
// enabled executor delivers nothing at all — not the cards before it.
func TestPlanDeliverRejectsUnknownExecutor(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedPlanJob(t, s, "plan-4", "epic-4")
	dir := t.TempDir()
	path := writeTaskList(t, dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list planworker.TaskList
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	list.Tasks[0].ExecutorModel = "not-a-model"
	data, err = json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	regDir := t.TempDir()
	regPath := filepath.Join(regDir, "models.yaml")
	if err := os.WriteFile(regPath, []byte(testRegistry), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &recordingConn{}
	orig := openLoopConn
	openLoopConn = func() (loopConn, error) { return rec, nil }
	t.Cleanup(func() { openLoopConn = orig })

	err = cmdPlanDeliver(s, []string{
		"--job", "plan-4", "--tasks", path,
		"--registry", regPath, "--prompts", "../../prompts", "--keep-executor",
	}, strings.NewReader(""))
	if err == nil {
		t.Fatal("want a rejection for an unknown executor")
	}
	if !strings.Contains(err.Error(), "not an enabled executor") {
		t.Errorf("error = %v, want the registry rejection", err)
	}
	if _, err := s.Get("plan-4-t1"); err == nil {
		t.Error("a rejected plan filed a job")
	}
	if _, err := s.Get("plan-4-t2"); err == nil {
		t.Error("a rejected plan filed a job")
	}
	if len(rec.events) != 0 {
		t.Errorf("a rejected plan published %d events, want 0", len(rec.events))
	}
}

// TestPlanDeliverNeedsAPlanJob: the command refuses a job that is not a
// planning job, and one with no epic record (its cards would have no
// parent to mirror under).
func TestPlanDeliverNeedsAPlanJob(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	// A job whose instructions are a planning-shaped JSON but not a plan:
	// the guard Parse applies to every non-plan trigger.
	if _, err := s.Ingest(agentjob.Spec{
		ID: "plain-1", Title: "Not a plan", Source: "upload",
		Class:        agentjob.ClassBuild,
		Instructions: `{"trigger":"job","model_id":"local-exec"}`,
	}); err != nil {
		t.Fatal(err)
	}
	tasks := writeTaskList(t, t.TempDir())
	rec := &recordingConn{}
	regDir := t.TempDir()
	regPath := filepath.Join(regDir, "models.yaml")
	if err := os.WriteFile(regPath, []byte(testRegistry), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := openLoopConn
	openLoopConn = func() (loopConn, error) { return rec, nil }
	t.Cleanup(func() { openLoopConn = orig })

	err = cmdPlanDeliver(s, []string{
		"--job", "plain-1", "--tasks", tasks,
		"--registry", regPath, "--prompts", "../../prompts",
	}, strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), "not a planning job") {
		t.Errorf("error = %v, want \"not a planning job\"", err)
	}

	// A planning job with no epic record.
	seedPlanJob(t, s, "plan-5", "")
	err = cmdPlanDeliver(s, []string{
		"--job", "plan-5", "--tasks", tasks,
		"--registry", regPath, "--prompts", "../../prompts",
	}, strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), "no epic record job") {
		t.Errorf("error = %v, want the missing epic record", err)
	}
}
