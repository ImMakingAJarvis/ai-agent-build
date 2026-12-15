package main

// plan-deliver — files a finished plan's task list into the job store
// (pf-5, docs/plane-to-queue.md "Internal-first epics").
//
// The plan pipeline's normal path delivers a task list from the worker
// (cmd/worker wires planworker.Deliverer). A plan job that ran on a driver
// the worker does not serve — a local-driver plan job, or one whose cards
// were filed by hand from a plan document — has no such path, and the cards
// would otherwise have to be hand-seeded into Plane, which is exactly what
// pf-5 removed: Plane is an event-synced UI, not the source of truth.
//
// This subcommand closes that gap by reusing the same Deliverer:
//
//	jarvis-jobs plan-deliver --job <plan job id> --tasks tasks.json
//	                          [--registry config/models.yaml]
//	                          [--prompts prompts] [--keep-executor]
//	                          [--dry-run]
//
// It reads the plan job's own instructions back out of the store (so the
// epic record, the board and the trigger come from the job that planned,
// not from arguments that could disagree with it), validates the task list
// against prompts/task.schema.json, and hands it to
// planworker.Deliverer: one job per task, <plan job id>-t<n>, with the
// task's dependencies mapped to sibling job ids, its executor, its
// acceptance check and the epic record as parent — then one
// task.submitted loop event per task, which internal/planesync mirrors into
// the board.
//
// --keep-executor leaves each task's executor_model as written. Without it
// the default executor policy (ExecutorPolicy: local by default, cloud for
// the cloud tags) overrides the list, the way the worker does. A hand-filed
// plan names its drivers per card, so filing one wants the flag.
//
// Ingest is idempotent by job id, so re-running the command after a
// partially failed delivery re-ingests the same jobs rather than a second
// copy, and the listener skips a job that already has an item.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// cmdPlanDeliver files the task list named by --tasks as the plan job
// named by --job (default $JARVIS_JOB_ID).
func cmdPlanDeliver(store *agentjob.Store, args []string, stdin io.Reader) error {
	fs := flag.NewFlagSet("plan-deliver", flag.ContinueOnError)
	jobID := fs.String("job", os.Getenv("JARVIS_JOB_ID"), "the plan job whose tasks are filed (default $JARVIS_JOB_ID)")
	tasksPath := fs.String("tasks", "-", "path to the TaskList JSON, or - to read stdin")
	regPath := fs.String("registry", modelsFile(), "model registry a task's executor is checked against")
	prompts := fs.String("prompts", promptsDir(), "prompts dir holding "+planworker.SchemaFile)
	keepExec := fs.Bool("keep-executor", false, "keep each task's executor_model as written instead of applying the default policy")
	dryRun := fs.Bool("dry-run", false, "validate and report what would be filed; write no jobs and publish no events")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *jobID == "" {
		return errors.New("usage: jarvis-jobs plan-deliver --job <plan job id> --tasks tasks.json [--registry F] [--prompts D] [--keep-executor] [--dry-run]")
	}

	pj, err := store.Get(*jobID)
	if err != nil {
		return fmt.Errorf("plan-deliver: load plan job %s: %w", *jobID, err)
	}
	job, err := planworker.Parse(pj.Instructions)
	if err != nil {
		return fmt.Errorf("plan-deliver: job %s: %w", *jobID, err)
	}
	job.StoreID = *jobID

	schemaData, err := os.ReadFile(filepath.Join(*prompts, planworker.SchemaFile))
	if err != nil {
		return fmt.Errorf("plan-deliver: read schema: %w", err)
	}
	schema, err := planworker.NewTaskSchema(schemaData)
	if err != nil {
		return fmt.Errorf("plan-deliver: %w", err)
	}
	listData, err := readTaskList(*tasksPath, stdin)
	if err != nil {
		return fmt.Errorf("plan-deliver: %w", err)
	}
	list, err := schema.Validate(listData)
	if err != nil {
		return fmt.Errorf("plan-deliver: task list:\n%s", planworker.ValidationErrorDetail(err))
	}
	if job.EpicJob == "" {
		return fmt.Errorf("plan-deliver: plan job %s names no epic record job: its tasks would have no parent", *jobID)
	}

	reg, err := registry.Load(*regPath)
	if err != nil {
		return fmt.Errorf("plan-deliver: load model registry %s: %w", *regPath, err)
	}
	var policy *planworker.ExecutorPolicy
	if !*keepExec {
		p := planworker.DefaultExecutorPolicy()
		policy = &p
	}
	if *dryRun {
		return reportDryRun(list, *jobID, job.EpicJob, reg, policy)
	}

	conn, err := openLoopConn()
	if err != nil {
		return fmt.Errorf("plan-deliver: connect to the queue: %w", err)
	}
	defer conn.Close()
	d := &planworker.Deliverer{Jobs: store, Loop: conn, Registry: reg, Policy: policy}
	if err := d.Deliver(context.Background(), job, &planworker.Result{Tasks: list}); err != nil {
		return fmt.Errorf("plan-deliver: %w", err)
	}
	fmt.Printf("filed %s of plan job %s under epic %s\n",
		taskCount(len(list.Tasks)), *jobID, job.EpicJob)
	for i := range list.Tasks {
		fmt.Printf("  %-36s %-20s %s\n",
			planworker.TaskJobID(*jobID, i), list.Tasks[i].ExecutorModel, list.Tasks[i].Title)
	}
	return nil
}

// reportDryRun checks a task list the way Deliver would — the schema and
// the cross-field rules are already applied by Validate, so what is left is
// the executor check and the dependency mapping — and prints the jobs it
// would ingest without touching the store or the queue.
func reportDryRun(list planworker.TaskList, jobID, epicJob string, reg *registry.File, policy *planworker.ExecutorPolicy) error {
	byTaskID := make(map[string]string, len(list.Tasks))
	for i := range list.Tasks {
		byTaskID[list.Tasks[i].ID] = planworker.TaskJobID(jobID, i)
	}
	fmt.Printf("dry run: %s of plan job %s, epic record %s\n",
		taskCount(len(list.Tasks)), jobID, epicJob)
	rejected := 0
	for i := range list.Tasks {
		t := &list.Tasks[i]
		if policy != nil && t.Capability == "" {
			if want := policy.Resolve(*t); want != t.ExecutorModel {
				fmt.Printf("  %-36s executor %s -> %s (policy)\n", byTaskID[t.ID], t.ExecutorModel, want)
				t.ExecutorModel = want
			}
		}
		if !enabledExecutorIn(reg, t.ExecutorModel) {
			fmt.Printf("  %-36s REJECTED: executor %q is not an enabled executor\n", byTaskID[t.ID], t.ExecutorModel)
			rejected++
			continue
		}
		deps := make([]string, 0, len(t.Dependencies))
		for _, dep := range t.Dependencies {
			if id, ok := byTaskID[dep]; ok {
				deps = append(deps, id)
			} else {
				fmt.Printf("  %-36s blocked by unknown task %q (would be dropped)\n", byTaskID[t.ID], dep)
			}
		}
		fmt.Printf("  %-36s %-20s size %s deps %s\n", byTaskID[t.ID], t.ExecutorModel, t.Size,
			strings.Join(deps, ", "))
	}
	if rejected > 0 {
		return fmt.Errorf("plan-deliver: %d task%s would be rejected by the registry",
			rejected, plural(rejected, "", "s"))
	}
	return nil
}

// enabledExecutorIn mirrors Deliverer.enabledExecutor: an enabled model
// with the executor role.
func enabledExecutorIn(reg *registry.File, id string) bool {
	for i := range reg.Models {
		m := &reg.Models[i]
		if m.ID != id || !m.Enabled {
			continue
		}
		for _, r := range m.Roles {
			if r == "executor" {
				return true
			}
		}
	}
	return false
}

// loopConn is the slice of the queue connection plan-deliver needs: it
// publishes the task.submitted loop events and closes at the end.
type loopConn interface {
	PublishLoopEvent(ctx context.Context, ev queue.LoopEvent) error
	Close()
}

// openLoopConn opens the real queue connection. A variable, not a direct
// call, so a test can record the events instead of needing redis.
var openLoopConn = func() (loopConn, error) { return queue.NewConn() }

// modelsFile is the registry path the worker uses: WORKER_MODELS_FILE, else
// config/models.yaml.
func modelsFile() string {
	if v := os.Getenv("WORKER_MODELS_FILE"); v != "" {
		return v
	}
	return "config/models.yaml"
}

// promptsDir is the prompts directory: WORKER_PROMPTS_DIR, else prompts.
func promptsDir() string {
	if v := os.Getenv("WORKER_PROMPTS_DIR"); v != "" {
		return v
	}
	return "prompts"
}

// readTaskList reads the task list from path, or from r when path is "-".
func readTaskList(path string, r io.Reader) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(r)
	}
	return os.ReadFile(path)
}

// taskCount renders "25 tasks" / "1 task".
func taskCount(n int) string {
	return fmt.Sprintf("%d %s", n, plural(n, "task", "tasks"))
}

// plural picks between the singular and the plural form of a noun.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
