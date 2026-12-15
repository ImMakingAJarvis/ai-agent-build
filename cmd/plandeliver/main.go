// Command plandeliver delivers a finished plan: it ingests one job per task
// in a TaskList and publishes one task.submitted loop event per task, through
// the real planworker.Deliverer — the same code path the worker runs after a
// successful plan.
//
// It exists for the agent-lane fallback. A plan_epic job is normally planned
// and delivered by jarvis-worker; when that run fails, the errq fix resumes
// the plan job into the agent lane, and the session that claims it has no way
// to deliver the plan without the worker. This command fills that gap: it
// takes the plan job's stored record and a TaskList JSON (the decompose
// step's output, or one transcribed from an uploaded plan) and runs the
// real delivery — ingest-first, then the events the board listener mirrors.
//
// Usage:
//
//	plandeliver -job <plan job's job.json> -tasks <TaskList JSON> \
//	    [-plan <PLAN.md>] [-registry <path>]
//
// Delivery is idempotent: task job ids are deterministic (<plan job id>-t<n>)
// and the store ingests by id, so re-running after a partial failure does not
// duplicate jobs. The task list is validated against prompts/task.schema.json
// before anything is ingested.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

func main() {
	jobPath := flag.String("job", "", "path to the plan job's job.json (its instructions are the planworker.Job JSON)")
	tasksPath := flag.String("tasks", "", "path to the TaskList JSON to deliver")
	planPath := flag.String("plan", "", "optional path to PLAN.md; written to the job store as plan.md")
	regPath := flag.String("registry", "config/models.yaml", "model registry path (task executors are checked against it)")
	flag.Parse()
	if *jobPath == "" || *tasksPath == "" {
		fmt.Fprintln(os.Stderr, "plandeliver: -job and -tasks are required")
		os.Exit(2)
	}
	if err := run(*jobPath, *tasksPath, *planPath, *regPath); err != nil {
		fmt.Fprintln(os.Stderr, "plandeliver:", err)
		os.Exit(1)
	}
}

func run(jobPath, tasksPath, planPath, regPath string) error {
	raw, err := os.ReadFile(jobPath)
	if err != nil {
		return fmt.Errorf("read job record: %w", err)
	}
	var rec struct {
		ID           string `json:"id"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return fmt.Errorf("parse job record: %w", err)
	}
	job, err := planworker.Parse(rec.Instructions)
	if err != nil {
		return fmt.Errorf("parse plan job instructions: %w", err)
	}
	if job.StoreID == "" {
		job.StoreID = rec.ID
	}

	// Validate the task list against the plan task schema (the same checks
	// the pipeline's decompose step applies) before delivering anything.
	schData, err := os.ReadFile("prompts/" + planworker.SchemaFile)
	if err != nil {
		return fmt.Errorf("load task schema: %w", err)
	}
	sch, err := planworker.NewTaskSchema(schData)
	if err != nil {
		return err
	}
	tasksData, err := os.ReadFile(tasksPath)
	if err != nil {
		return fmt.Errorf("read task list: %w", err)
	}
	tl, err := sch.Validate(tasksData)
	if err != nil {
		return fmt.Errorf("task list invalid: %w", err)
	}
	if err := planworker.CheckDescriptions(tl); err != nil {
		return fmt.Errorf("task descriptions: %w", err)
	}
	tl.Epic = job.Item.ID

	reg, err := registry.Load(regPath)
	if err != nil {
		return fmt.Errorf("load registry: %w", err)
	}
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return fmt.Errorf("open job store: %w", err)
	}
	conn, err := queue.NewConn()
	if err != nil {
		return fmt.Errorf("connect to the queue: %w", err)
	}
	policy := planworker.DefaultExecutorPolicy()
	d := &planworker.Deliverer{Jobs: store, Loop: conn, Registry: reg, Policy: &policy}

	planText := ""
	if planPath != "" {
		b, err := os.ReadFile(planPath)
		if err != nil {
			return fmt.Errorf("read plan: %w", err)
		}
		planText = string(b)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := d.Deliver(ctx, job, &planworker.Result{Plan: planText, Tasks: tl}); err != nil {
		return err
	}
	if planText != "" {
		if err := store.WriteFile(job.StoreID, "plan.md", []byte(planText)); err != nil {
			return fmt.Errorf("write plan.md to the store: %w", err)
		}
	}
	fmt.Printf("delivered %d tasks for plan job %s (epic job %s)\n", len(tl.Tasks), job.StoreID, job.EpicJob)
	for i := range tl.Tasks {
		fmt.Printf("  %s -> %s\n", tl.Tasks[i].ID, planworker.TaskJobID(job.StoreID, i))
	}
	return nil
}