// Command plan-verify runs the plan_epic pipeline live against the real
// model registry and the real local engines, with stub delivery sinks
// (specs/plan-verify.md). The plan and the task list are real model
// output from the planner named in the job; the task jobs land in a
// throwaway store and the loop events are only recorded, so a
// verification run never touches the real job queue, the agentjob store
// or Plane.
//
// Run from the repo root on the host, where the registry's endpoints
// (localhost:11434) are reachable:
//
//	plan-verify -job cmd/plan-verify/testdata/sample-job.json
//
// It reports one PASS/FAIL line per check and exits non-zero when any
// fails:
//
//  1. registry — the job's planner exists, is enabled and tagged
//     planner (the roles PR #466 pinned: the brain is executor + planner);
//     a `window: planning` planner is refused because this harness cannot
//     open a window without stopping the brain;
//  2. resident — a local planner runs where it is: the engine's
//     loaded-model set is identical before and after the run, so the
//     brain is never swapped out from under live rounds;
//  3. pipeline — the planner produced a plan document and a
//     schema-valid task list;
//  4. delivery — every task was ingested as a job (stub store) with an
//     executor the registry enables, and one task.submitted event was
//     recorded per task.
//
// plan.md, tasks.json and delivered.json are written under -out and the
// path is printed.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/catalog"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

func main() {
	jobPath := flag.String("job", "", "plan_epic job instructions JSON (required)")
	regPath := flag.String("registry", envOr("WORKER_MODELS_FILE", "config/models.yaml"), "model registry file")
	promptsDir := flag.String("prompts", envOr("WORKER_PROMPTS_DIR", "prompts"), "planning prompt templates dir")
	catPath := flag.String("catalog", envOr("WORKER_CAPABILITIES_FILE", "config/capabilities.yaml"), "capability catalog (optional; a load failure only costs capability cards)")
	repoRoot := flag.String("repo", "", "repo the plan step summarises (default: the working directory)")
	outDir := flag.String("out", "", "output dir (default: a fresh temp dir)")
	timeout := flag.Duration("timeout", 75*time.Minute, "overall bound on the run (the pipeline bounds each call at 30m)")
	skipDeliver := flag.Bool("skip-deliver", false, "run the pipeline only; skip the stub delivery leg")
	flag.Parse()

	if *jobPath == "" {
		fmt.Fprintln(os.Stderr, "plan-verify: -job is required")
		flag.Usage()
		os.Exit(2)
	}
	if *repoRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			log.Fatalf("plan-verify: working directory: %v", err)
		}
		*repoRoot = cwd
	}
	if *outDir == "" {
		*outDir = filepath.Join(os.TempDir(), "plan-verify-"+time.Now().Format("20060102-150405"))
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		log.Fatalf("plan-verify: out dir %s: %v", *outDir, err)
	}

	raw, err := os.ReadFile(*jobPath)
	if err != nil {
		log.Fatalf("plan-verify: read job %s: %v", *jobPath, err)
	}
	job, err := planworker.Parse(string(raw))
	if err != nil {
		log.Fatalf("plan-verify: job %s: %v", *jobPath, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	fails := 0
	fail := func(format string, args ...any) {
		fails++
		fmt.Printf("FAIL %s\n", fmt.Sprintf(format, args...))
	}
	pass := func(format string, args ...any) {
		fmt.Printf("PASS %s\n", fmt.Sprintf(format, args...))
	}

	// --- check 1: the registry entry the job names ----------------------
	reg, err := registry.Load(*regPath)
	if err != nil {
		log.Fatalf("plan-verify: load registry %s: %v", *regPath, err)
	}
	m, err := plannerEntry(reg, job.ModelID)
	if err != nil {
		fail("registry: %v", err)
		summarise(fails, *outDir) // exits non-zero; the run cannot continue
	}
	pass("registry: %s enabled, roles %v, engine %q, location %s, endpoint %s",
		m.ID, m.Roles, m.Engine, m.Location, m.Endpoint)

	// --- wire the handler the way cmd/worker does, for a host run -------
	engines := map[string]planworker.Engine{}
	handler := &planworker.Handler{
		Models: reg,
		Engines: func(endpoint string) planworker.Engine {
			if e, ok := engines[endpoint]; ok {
				return e
			}
			// The harness runs on the host, where the registry's
			// endpoints are reachable as written; an ENGINE_URL /
			// OLLAMA_URL override (a run beside the engines) wins,
			// the same precedence as cmd/worker.
			base := endpoint
			if engineBase := envOr("ENGINE_URL", os.Getenv("OLLAMA_URL")); engineBase != "" {
				base = engineBase
				if u, perr := url.Parse(endpoint); perr == nil && u.Port() == "11435" {
					base = envOr("IGPU_URL", "http://jarvis-engine-igpu:11435")
				}
			}
			// The registry endpoints carry a /v1 suffix; the models client
			// appends its own paths (the container worker never sees this
			// because ENGINE_URL replaces the endpoint wholesale).
			base = strings.TrimSuffix(base, "/v1")
			e := planworker.NewClientEngine(base)
			engines[endpoint] = e
			return e
		},
		Cloud:    planworker.NewAPI(),
		Planner:  newPipeline(*promptsDir, *repoRoot, reg, *catPath),
		FrontEnd: envOr("JARVIS_FRONTEND_MODEL", "jarvis-igpu.gguf"),
	}

	// --- check 2: a local planner is resident — nothing is swapped ------
	local := m.Location != "cloud"
	var loadedBefore []string
	if local {
		loadedBefore, err = handler.Engines(m.Endpoint).Loaded(ctx)
		if err != nil {
			fail("engine: list loaded models on %s: %v", m.Endpoint, err)
		} else {
			fmt.Printf("info engine %s serves %v before the run\n", m.Endpoint, loadedBefore)
		}
	}

	// --- check 3: the pipeline runs on the live planner -----------------
	start := time.Now()
	res, runErr := handler.Run(ctx, job)
	if runErr != nil {
		fail("pipeline: %v", runErr)
	} else {
		pass("pipeline: planner %s ran in %s (local=%v, reviewed=%v), plan %d bytes, %d tasks",
			res.Model.ID, time.Since(start).Round(time.Second), res.Local, res.Reviewed,
			len(res.Plan), len(res.Tasks.Tasks))
	}
	if local && err == nil {
		loadedAfter, lerr := handler.Engines(m.Endpoint).Loaded(ctx)
		if lerr != nil {
			fail("engine: list loaded models after the run: %v", lerr)
		} else if !sameSet(loadedBefore, loadedAfter) {
			fail("resident: the engine's loaded models changed (before %v, after %v) — the brain was swapped",
				loadedBefore, loadedAfter)
		} else {
			pass("resident: no swap — %s serves %v before and after", m.Endpoint, loadedAfter)
		}
	}

	// --- write the plan artifacts ----------------------------------------
	if res != nil {
		writeFile(filepath.Join(*outDir, "plan.md"), []byte(res.Plan))
		b, jerr := json.MarshalIndent(res.Tasks, "", "  ")
		if jerr != nil {
			log.Fatalf("plan-verify: encode tasks: %v", jerr)
		}
		writeFile(filepath.Join(*outDir, "tasks.json"), b)
	}

	// --- check 4: delivery into stub sinks ------------------------------
	if res != nil && runErr == nil && !*skipDeliver {
		deliver(&fails, reg, job, res, *outDir)
	}

	summarise(fails, *outDir)
}

// plannerEntry looks the job's planner up the way the handler does, but
// reports the registry facts as a check of its own (PR #466: the brain
// model is enabled with the executor + planner roles). It also refuses a
// planning-window model: this command is a resident-run check, not a window
// controller, and must never swap or stop the brain.
func plannerEntry(reg *registry.File, id string) (registry.Model, error) {
	for i := range reg.Models {
		m := reg.Models[i]
		if m.ID != id {
			continue
		}
		if !m.Enabled {
			return m, fmt.Errorf("model %s is disabled in the registry", id)
		}
		// This harness proves a resident run; it cannot open a planning
		// window without stopping the brain. Refuse window-only planners
		// instead of trying to run them or swap models.
		if m.Window == registry.WindowPlanning {
			return m, fmt.Errorf("model %s requires a planning window; plan-verify refuses it (use the planner container)", id)
		}
		hasPlanner, hasExecutor := false, false
		for _, r := range m.Roles {
			hasPlanner = hasPlanner || r == "planner"
			hasExecutor = hasExecutor || r == "executor"
		}
		if !hasPlanner {
			return m, fmt.Errorf("model %s is not tagged planner (roles %v)", id, m.Roles)
		}
		if !hasExecutor {
			fmt.Printf("info %s is a planner only (no executor role)\n", id)
		}
		return m, nil
	}
	return registry.Model{}, fmt.Errorf("model %s not in registry", id)
}

// deliver runs the real Deliverer against a throwaway job store and a
// recording event publisher, then reads the ingested task jobs back.
func deliver(fails *int, reg *registry.File, job *planworker.Job, res *planworker.Result, outDir string) {
	storeDir := filepath.Join(outDir, "store")
	store, err := agentjob.Open(storeDir)
	if err != nil {
		*fails++
		fmt.Printf("FAIL delivery: stub store %s: %v\n", storeDir, err)
		return
	}
	pub := &recordingPublisher{}
	policy := planworker.DefaultExecutorPolicy()
	d := &planworker.Deliverer{Jobs: store, Loop: pub, Registry: reg, Policy: &policy}
	if err := d.Deliver(context.Background(), job, res); err != nil {
		*fails++
		fmt.Printf("FAIL delivery: %v", err)
		return
	}

	// The plan job id the deliverer derived (StoreID, or the deterministic
	// fallback for a hand-built job): the task jobs are named from it.
	planJobID := job.StoreID
	if planJobID == "" {
		planJobID = "plane-" + job.Trigger + "-" + job.Item.ID
	}
	delivered := make([]map[string]any, 0, len(res.Tasks.Tasks))
	for i, t := range res.Tasks.Tasks {
		jobID := planworker.TaskJobID(planJobID, i)
		if _, gerr := store.Get(jobID); gerr != nil {
			*fails++
			fmt.Printf("FAIL delivery: task %q was not ingested as job %s: %v\n", t.ID, jobID, gerr)
			continue
		}
		delivered = append(delivered, map[string]any{
			"task": t.ID, "title": t.Title, "job_id": jobID, "executor": t.ExecutorModel,
		})
	}
	if len(pub.events) != len(res.Tasks.Tasks) {
		*fails++
		fmt.Printf("FAIL delivery: %d task.submitted events recorded, want %d\n",
			len(pub.events), len(res.Tasks.Tasks))
	} else {
		fmt.Printf("PASS delivery: %d task jobs ingested into the stub store, %d task.submitted events recorded\n",
			len(delivered), len(pub.events))
	}
	b, jerr := json.MarshalIndent(map[string]any{
		"plan_job_id": planJobID,
		"tasks":       delivered,
		"events":      pub.events,
	}, "", "  ")
	if jerr != nil {
		log.Fatalf("plan-verify: encode delivery record: %v", jerr)
	}
	writeFile(filepath.Join(outDir, "delivered.json"), b)
}

type recordingPublisher struct{ events []queue.LoopEvent }

func (p *recordingPublisher) PublishLoopEvent(_ context.Context, ev queue.LoopEvent) error {
	p.events = append(p.events, ev)
	return nil
}

func newPipeline(promptsDir, repoRoot string, reg *registry.File, catPath string) *planworker.Pipeline {
	var cat *catalog.File
	if c, cerr := catalog.Load(catPath); cerr != nil {
		log.Printf("plan-verify: no capability catalog at %s (%v) — the planner cannot emit capability cards", catPath, cerr)
	} else {
		cat = c
	}
	pipe, err := planworker.NewPipeline(promptsDir, repoRoot, reg, cat)
	if err != nil {
		log.Fatalf("plan-verify: planning pipeline: %v", err)
	}
	// Reviewer stays nil, as in cmd/worker: the review step runs only for
	// a planner the worker also reviews with a second model.
	return pipe
}

func summarise(fails int, outDir string) {
	if fails > 0 {
		fmt.Printf("FAIL %d check(s) failed; artifacts in %s\n", fails, outDir)
		os.Exit(1)
	}
	fmt.Printf("PASS local planner verified; artifacts in %s\n", outDir)
}

func writeFile(path string, b []byte) {
	if err := os.WriteFile(path, b, 0o644); err != nil {
		log.Fatalf("plan-verify: write %s: %v", path, err)
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as, bs := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
