// worker is the RabbitMQ consumer that processes queued jobs.
//
// It connects to RabbitMQ, consumes from voice/coding/background queues,
// routes each job to the appropriate model via pickModel, and records
// job history (start, finish, model, duration). It also runs one
// location worker per jobs.gpu/jobs.cpu/jobs.igpu queue (A6) so jobs on
// different locations run in parallel; the game watchdog pauses only the
// GPU queue while a stream is active.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/catalog"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/metrics"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/notifier"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/notify"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planner"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/router"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("worker: %v", err)
	}
}

func run() error {
	flag.Parse()

	// Connect to RabbitMQ.
	conn, err := queue.NewConn()
	if err != nil {
		return fmt.Errorf("rabbitmq connect: %w", err)
	}
	defer conn.Close()
	log.Printf("worker: connected to RabbitMQ")

	// Lifecycle events (plan §3.4): job.* for the jobs this worker
	// processes itself. Fire-and-forget — a failed event is logged, never
	// fatal to the job, and a missing publisher (broker down at boot)
	// just disables events.
	events, err := queue.NewEventPublisher(conn, "worker")
	if err != nil {
		log.Printf("worker: events publisher unavailable: %v (events disabled)", err)
		events = nil
	} else {
		defer events.Close()
	}
	emitEvent := func(e queue.Event) {
		if events == nil {
			return
		}
		if err := events.Publish(context.Background(), e); err != nil {
			log.Printf("worker: event %s: %v", e.RoutingKey(), err)
		}
	}

	// Engine client for local model routing (Ollama or llama.cpp).
	ollama := models.NewClient()

	// Idle unloader for the local model. A llama.cpp engine has no unload
	// API and keeps its model resident — which is what we want for the
	// dedicated brain container — so the unloader only runs for Ollama.
	var idleUnload *models.IdleUnload
	if ollama.IsOllama() {
		idleUnload = models.NewIdleUnload(ollama, "jarvis-brain")
		idleUnload.Start()
		defer idleUnload.Stop()
	} else {
		log.Printf("worker: engine is not Ollama — idle-unload disabled (llama.cpp keeps its model resident)")
	}

	// The location queues (jobs.gpu/jobs.cpu/jobs.igpu, A6) are consumed
	// host-side by the task-runner (C1): the worker mounts the repo
	// read-only and has no git or toolchain, so the execution loop — and
	// the only consumer of these queues — lives on the host.

	// The brain stop for a running Steam game is resourced's (it runs on
	// the host and owns jarvis-swap); this container has no docker
	// socket and no view of the host's /proc, so it cannot do it. While
	// the brain is out, ollama.Healthcheck() below naturally reports the
	// local model unavailable and jobs route to the API.

	// Job history recorder.
	history, err := queue.NewHistory()
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	defer history.Close()
	log.Printf("worker: job history → %s", history.Path())

	// Prometheus metrics collector.
	jobMetrics := metrics.New()

	// Home Assistant notification client.
	haClient := notify.NewClient()
	ntf := notifier.New(haClient)
	if haClient.Configured() {
		log.Printf("worker: Home Assistant notifications enabled")
	} else {
		log.Printf("worker: Home Assistant notifications disabled (no HA_TOKEN)")
	}

	// Priority scheduler.
	sched := queue.NewScheduler()

	// Periodic queue-depth monitor: queries RabbitMQ for pending message
	// counts and feeds them to the scheduler so it can adjust which queues
	// are paused. Runs every 2 seconds.
	stopDepth := make(chan struct{})
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopDepth:
				return
			case <-ticker.C:
				depths := getQueueDepths(conn)
				sched.SetDepths(depths)
			}
		}
	}()

	// Periodic model info poller: queries the engine's model info every
	// 30 seconds (Ollama /api/ps or llama.cpp /v1/models) and updates the
	// model info gauges for the Grafana dashboard.
	stopModelInfo := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopModelInfo:
				return
			case <-ticker.C:
				models, err := ollama.ModelPS()
				if err != nil {
					log.Printf("worker: model info poll: %v", err)
					jobMetrics.ObserveModelInfo("", 0, 0, "", "", 0, 0, false)
					continue
				}
				if len(models) == 0 {
					jobMetrics.ObserveModelInfo("", 0, 0, "", "", 0, 0, false)
					continue
				}
				mi := models[0] // Use the first loaded model
				paramsBillions := parseParamCount(mi.Details.ParameterSize)
				jobMetrics.ObserveModelInfo(
					mi.Name, mi.SizeVRAM, mi.Size,
					mi.Details.Family, mi.Details.Quantization,
					paramsBillions, mi.ContextLength, true)
			}
		}
	}()

	// Consumer handler: processes one job.
	// Evaluate queue depths once before starting, so the scheduler is in the
	// right state from the first message.
	initialDepths := getQueueDepths(conn)
	sched.SetDepths(initialDepths)

	jobStore, err := agentjob.Open(history.Dir())
	if err != nil {
		return fmt.Errorf("job store: %w", err)
	}

	// Runs ledger (pgq-11): outside files mode the job lifecycle is also
	// mirrored into job_runs (attempt rows at start, outcome/costs at
	// finish). Files mode leaves the sink nil — jsonl only.
	if sink := agentjob.RunSinkFor(jobStore); sink != nil {
		history.SetRunSink(sink)
		log.Printf("worker: job_runs sink enabled (store mode=%s)", jobStore.Mode())
	}

	errReporter := errq.NewReporter(jobStore)

	// Plan worker (B2): plan_epic jobs are dispatched here to the planner
	// model named in them — a local planner is swapped in and restored, a
	// cloud planner runs on its API (internal/planworker). Without a
	// registry the worker stays up and plan jobs fall back to the
	// agent-run loop, as before B2.
	planHandler, err := newPlanHandler()
	if err != nil {
		log.Printf("worker: plan handler unavailable (%v) — plan_epic jobs fall back to the agent-run loop", err)
		planHandler = nil
	}

	// Plan delivery (B4, M9.2i; inverted by pf-5): a finished plan is
	// ingested as one internal job per task (the store is the source of
	// truth) and each one published as a task.submitted loop event — the
	// plane-sync consumer mirrors them to the board; the worker performs
	// no direct Plane writes. Without the job store or the broker the
	// worker still plans (plan.md is written to the store) but plan jobs
	// fail on delivery.
	var planDeliverer *planworker.Deliverer
	if planHandler != nil {
		if conn == nil {
			log.Printf("worker: plan delivery unavailable (no broker) — plan_epic jobs fail on delivery")
		} else {
			policy := planworker.DefaultExecutorPolicy()
			planDeliverer = &planworker.Deliverer{
				Jobs:     jobStore,
				Loop:     conn,
				Registry: planHandler.Models,
				Policy:   &policy,
			}
		}
	}

	// planMu serializes plan runs: a swap moves the one big model that
	// fits in VRAM, so two concurrent plan jobs must not race the engine.
	var planMu sync.Mutex

	handlePlan := func(msg queue.Message, job *planworker.Job) error {
		// A model that is only served in a planning window: the planner
		// container runs the job from the store (specs/planner.md).
		if planner.IsNight(planHandler.Models, job.ModelID) {
			if err := planner.HoldForWindow(jobStore, agentjob.Spec{
				ID: msg.ID, Title: msg.Title, Instructions: msg.Instructions, Driver: msg.Driver,
				Class: msg.Class, Priority: msg.Priority, CreatedAt: msg.CreatedAt, Source: msg.Source,
				ReasoningEffort: msg.ReasoningEffort,
			}); err != nil {
				return fmt.Errorf("hold plan job %s for the planning window: %w", msg.ID, err)
			}
			log.Printf("worker: plan job %s waits for the planning window (%s)", msg.ID, job.ModelID)
			return nil
		}
		planMu.Lock()
		defer planMu.Unlock()

		local := true
		for i := range planHandler.Models.Models {
			if planHandler.Models.Models[i].ID == job.ModelID {
				local = planHandler.Models.Models[i].Location != "cloud"
				break
			}
		}
		rec := history.Start(msg, job.ModelID, local, msg.Type)
		log.Printf("worker: plan job %s → model %s (local=%v, effort=%s)",
			msg.ID, job.ModelID, local, job.Effort)
		emitEvent(queue.JobEvent(msg, "started", map[string]any{"model": job.ModelID}))

		// pf-5: the deliverer names the task jobs from the plan job's
		// store id, so it has to know it before the run.
		job.StoreID = msg.ID

		jobStart := time.Now()
		// Transient rule (error queue, eq-3): a 401/403 from a local engine,
		// a 5xx or a connection error waits for the engine's /health and
		// retries the plan once; only the second failure is reported.
		var res *planworker.Result
		probe := errq.HealthProbe(planEngineBase(planHandler, job.ModelID) + "/health")
		err := errq.RetryTransient(context.Background(), local, probe, 0, 0,
			func() (rerr error) {
				res, rerr = planHandler.Run(context.Background(), job)
				return rerr
			})
		if err != nil {
			// Engine-down park: the failure is transient and the engine
			// still does not answer /health after the wait — the brain is
			// out (voice window, redeploy, maintenance), the job is not
			// broken. Put it back on the queue so it runs when the engine
			// returns; bounded by maxEngineDownParks (cmd/worker/park.go).
			parks := engineDownParks(msg)
			if shouldParkEngineDown(err, local, probe(), parks) {
				perr := reparkPlanJob(conn, msg, parks+1)
				if perr == nil {
					log.Printf("worker: plan job %s parked — engine down (park %d/%d): %v",
						msg.ID, parks+1, maxEngineDownParks, err)
					history.Parked(rec, err, parks+1)
					emitEvent(queue.JobEvent(msg, "parked", map[string]any{
						"reason": "engine-down", "park": parks + 1, "error": err.Error(),
					}))
					return nil // acked: the republished copy retries it
				}
				log.Printf("worker: plan job %s: park republish failed (%v) — reporting the failure", msg.ID, perr)
			}
			log.Printf("worker: plan job %s failed: %v", msg.ID, err)
			history.Fail(rec, err)
			emitEvent(queue.JobEvent(msg, "failed", map[string]any{"error": err.Error()}))
			ntf.OnFail(rec, err)
			jobMetrics.ObserveFailed(msg.Type, job.ModelID)
			resolvePlanJobStore(jobStore, msg, job.ModelID, "", err.Error())
			reportWorkerFailure(errReporter, msg, "plan", err, false)
			return nil // recorded as failed; ack so it is not redelivered
		}

		if err := jobStore.WriteFile(msg.ID, "plan.md", []byte(res.Plan)); err != nil {
			log.Printf("worker: plan job %s: store plan: %v", msg.ID, err)
		}

		// Deliver the plan (B4). The pipeline already wrote plan.md, so a
		// delivery failure records the job as failed — the plan exists in
		// the store, the events did not go out.
		if planDeliverer == nil {
			derr := fmt.Errorf("plan delivery unavailable (no event publisher)")
			log.Printf("worker: plan job %s: %v", msg.ID, derr)
			history.Fail(rec, derr)
			emitEvent(queue.JobEvent(msg, "failed", map[string]any{"error": derr.Error()}))
			ntf.OnFail(rec, derr)
			jobMetrics.ObserveFailed(msg.Type, job.ModelID)
			resolvePlanJobStore(jobStore, msg, job.ModelID, "", derr.Error())
			return nil // recorded as failed; ack so it is not redelivered
		}
		derr := planDeliverer.Deliver(context.Background(), job, res)
		if derr != nil {
			log.Printf("worker: plan job %s: delivery failed: %v", msg.ID, derr)
			history.Fail(rec, derr)
			emitEvent(queue.JobEvent(msg, "failed", map[string]any{"error": derr.Error()}))
			ntf.OnFail(rec, derr)
			jobMetrics.ObserveFailed(msg.Type, job.ModelID)
			resolvePlanJobStore(jobStore, msg, job.ModelID, "", derr.Error())
			return nil // recorded as failed; ack so it is not redelivered
		}
		log.Printf("worker: plan job %s: plan delivered (%d task job(s) ingested and published)",
			msg.ID, len(res.Tasks.Tasks))

		rec.Summary = agentjob.Summary(res.Plan)
		history.Complete(rec)
		emitEvent(queue.JobEvent(msg, "done", nil))
		jobMetrics.ObserveCompleted(msg.Type, job.ModelID, time.Since(jobStart).Seconds())
		ntf.OnComplete(rec)
		resolvePlanJobStore(jobStore, msg, job.ModelID, res.Plan, "")
		return nil
	}

	handle := func(msg queue.Message) error {
		// Agent jobs are build work run by the agent-run loop. Claim means
		// write the job to the store (ready, idempotent), then ack right
		// away: never hold a message unacked for a whole round, the broker's
		// ack timeout would close the channel and redeliver it.
		if msg.Kind == queue.KindAgent {
			// A plan_epic job is run here, not by the agent-run loop (B2):
			// it dispatches to the planner model named in the job.
			if job, perr := planworker.Parse(msg.Instructions); perr == nil {
				if planHandler == nil {
					log.Printf("worker: plan job %s: no plan handler — leaving it to the agent-run loop", msg.ID)
				} else {
					return handlePlan(msg, job)
				}
			}
			spec := agentjob.Spec{
				ID: msg.ID, Title: msg.Title, Instructions: msg.Instructions,
				Branch: msg.Branch, DependsOn: msg.DependsOn, Driver: msg.Driver,
				Class: msg.Class, Priority: msg.Priority, CreatedAt: msg.CreatedAt, Source: msg.Source,
				ReasoningEffort: msg.ReasoningEffort,
			}
			if msg.Type == queue.ImageQueue {
				if perr := photoSpecDefaults(&spec, jobStore.Dir(), msg.Payload["prompt"]); perr != nil {
					return fmt.Errorf("image job %s: prompt sidecar: %w", msg.ID, perr)
				}
			}
			added, err := jobStore.Ingest(spec)
			if err != nil {
				return fmt.Errorf("ingest agent job %s: %w", msg.ID, err)
			}
			log.Printf("worker: agent job %s ingested (new=%v)", msg.ID, added)
			return nil
		}

		// Image jobs (photo generation) never run as text jobs — the photo
		// pipeline (docs/art-model.md, docs/brain-swap.md) runs them as agent
		// rounds. A plain {type: image, payload: {prompt}} message becomes an
		// agent job too, so publishing to the image queue always lands in the
		// photo pipeline instead of a prompt for the local model.
		if msg.Type == queue.ImageQueue {
			spec := agentjob.Spec{
				ID: msg.ID, Title: msg.Title, Instructions: msg.Instructions,
				Branch: msg.Branch, DependsOn: msg.DependsOn, Driver: msg.Driver,
				Class: msg.Class, Priority: msg.Priority, CreatedAt: msg.CreatedAt, Source: msg.Source,
				ReasoningEffort: msg.ReasoningEffort,
			}
			if perr := photoSpecDefaults(&spec, jobStore.Dir(), msg.Payload["prompt"]); perr != nil {
				return fmt.Errorf("ingest image job %s: prompt sidecar: %w", msg.ID, perr)
			}
			added, err := jobStore.Ingest(spec)
			if err != nil {
				return fmt.Errorf("ingest image job %s: %w", msg.ID, err)
			}
			log.Printf("worker: image job %s ingested as agent job (new=%v, class=%s, priority=%d, driver=%s)",
				msg.ID, added, spec.Class, spec.Priority, spec.Driver)
			return nil
		}

		// Priority: a lower-priority queue waits (bounded, well under the
		// ack timeout) while a higher one has work, then goes ahead anyway.
		// A job is never skipped or acked without running.
		for waited := 0; sched.IsPaused(msg.Type) && waited < 120; waited++ {
			time.Sleep(500 * time.Millisecond)
		}

		jobStart := time.Now()

		// Check if local model is available (false while a game has the
		// brain out — the engine's /health does not answer then).
		localAvailable := ollama.Healthcheck()
		log.Printf("worker: job %s routing: type=%s, forceAPI=%v, modelOverride=%q, localAvailable=%v",
			msg.ID, msg.Type, msg.ForceAPI, msg.ModelOverride, localAvailable)
		modelName, useLocal := router.PickModelWithPayload(msg.Type, msg.ForceAPI, msg.ModelOverride, localAvailable)
		log.Printf("worker: job %s routed to model=%q, useLocal=%v", msg.ID, modelName, useLocal)

		// Estimate cost for API-dispatched jobs before routing.
		prompt := msg.Payload["prompt"]
		if prompt == "" {
			prompt = "(no prompt)"
		}
		var costEst router.CostEstimate
		if !useLocal {
			costEst = router.EstimateCost(modelName, prompt, msg.Type)
			log.Printf("worker: job %s → %s estimated cost=$%.4f (in=%d tokens, out=%d tokens)",
				msg.ID, modelName, costEst.TotalCost, costEst.InputTokens, costEst.OutputTokens)

			// Approval gate: block if estimated cost exceeds threshold.
			if !router.Approved(useLocal, msg.Payload, costEst) {
				log.Printf("worker: job %s BLOCKED (estimated cost=$%.4f exceeds threshold)",
					msg.ID, costEst.TotalCost)
				// Record start briefly so we can record the denial.
				rec := history.Start(msg, modelName, useLocal, msg.Type)
				rec.EstimatedCost = costEst.TotalCost
				rec.InputTokens = costEst.InputTokens
				rec.OutputTokens = costEst.OutputTokens
				history.Denied(rec, costEst.TotalCost)
				emitEvent(queue.JobEvent(msg, "failed",
					map[string]any{"reason": "approval denied", "estimated_cost": costEst.TotalCost}))
				ntf.OnDenied(rec, costEst.TotalCost)
				jobMetrics.ObserveDenied(msg.Type, modelName, costEst.TotalCost)
				return queue.ErrApprovalDenied
			}
		}

		// Record job start.
		rec := history.Start(msg, modelName, useLocal, msg.Type)
		if costEst.TotalCost > 0 {
			rec.EstimatedCost = costEst.TotalCost
			rec.InputTokens = costEst.InputTokens
			rec.OutputTokens = costEst.OutputTokens
		}
		emitEvent(queue.JobEvent(msg, "started", map[string]any{"model": modelName}))
		sched.JobStarted(msg.Type)
		defer sched.JobFinished(msg.Type)

		if !useLocal || !localAvailable {
			// Nothing dispatches to a paid API yet: say so instead of
			// recording a fake success.
			err := fmt.Errorf("API dispatch not implemented (model %s)", modelName)
			log.Printf("worker: job %s failed: %v", msg.ID, err)
			history.Fail(rec, err)
			emitEvent(queue.JobEvent(msg, "failed", map[string]any{"error": err.Error()}))
			ntf.OnFail(rec, err)
			jobMetrics.ObserveFailed(msg.Type, modelName)
			return nil // recorded as failed; ack so it is not redelivered
		}

		if idleUnload != nil {
			idleUnload.MarkUsed()
		}
		log.Printf("worker: job %s → %s (prompt: %s)", msg.ID, modelName, prompt)
		// Transient rule (error queue, eq-3): wait for the engine's /health
		// and retry the call once before treating the failure as real.
		var resp *models.GenerateResponse
		err := errq.RetryTransient(context.Background(), true, ollama.Healthcheck, 0, 0,
			func() (gerr error) {
				resp, gerr = ollama.Generate(modelName, prompt)
				return gerr
			})
		if err != nil {
			history.Fail(rec, err)
			emitEvent(queue.JobEvent(msg, "failed", map[string]any{"error": err.Error()}))
			jobMetrics.ObserveFailed(msg.Type, modelName)
			if reportWorkerFailure(errReporter, msg, "text", err, true) {
				return nil // filed with the error queue; acked, the entry waits for the fix
			}
			return fmt.Errorf("generate: %w", err)
		}
		// Record model run metrics: request count, token counts, and eval times.
		jobMetrics.ObserveRequest()
		jobMetrics.ObserveTokens(resp.PromptEvalCount, resp.EvalCount,
			time.Duration(resp.PromptEvalDuration), time.Duration(resp.EvalDuration))
		out := resp.Response
		if err := jobStore.WriteFile(msg.ID, "output.txt", []byte(out)); err != nil {
			log.Printf("worker: job %s: store output: %v", msg.ID, err)
		}
		rec.Summary = agentjob.Summary(out)
		history.Complete(rec)
		emitEvent(queue.JobEvent(msg, "done", nil))
		jobMetrics.ObserveCompleted(msg.Type, modelName, time.Since(jobStart).Seconds())
		ntf.OnComplete(rec)
		return nil
	}

	// Start Prometheus metrics HTTP server.
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	metricsServer := &http.Server{Addr: ":9101", Handler: metricsMux}
	go func() {
		log.Printf("worker: metrics listening on :9101")
		if err := metricsServer.ListenAndServe(); err != http.ErrServerClosed {
			log.Printf("worker: metrics server error: %v", err)
		}
	}()

	// Start consumer.
	consumer := queue.NewConsumer(conn, handle)
	if err := consumer.Start(); err != nil {
		return fmt.Errorf("consumer start: %w", err)
	}

	log.Printf("worker: started — listening for jobs")

	// Graceful shutdown on SIGINT / SIGTERM.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Printf("worker: shutting down")
	close(stopDepth)
	close(stopModelInfo)
	consumer.Stop()
	return nil
}

// newPlanHandler builds the B2 plan dispatcher: the registry from
// WORKER_MODELS_FILE (default config/models.yaml, repo root), one engine
// client per registry endpoint, the cloud caller for the registry's cloud
// engines, and the B3 planning pipeline (the Plan/Decompose/Review prompts
// plus the task JSON schema, prompts/).
//
// When the worker runs beside the engines (docker compose), the
// registry's host-local endpoints (localhost:11434) are not reachable
// from the container, so ENGINE_URL / OLLAMA_URL / IGPU_URL take
// precedence over them — the same convention as models.NewClient. The
// iGPU helper is a different container from the brain, on its own port
// (see mapEngineEndpoint).
func newPlanHandler() (*planworker.Handler, error) {
	regPath := os.Getenv("WORKER_MODELS_FILE")
	if regPath == "" {
		regPath = "config/models.yaml"
	}
	reg, err := registry.Load(regPath)
	if err != nil {
		return nil, fmt.Errorf("load model registry %s: %w", regPath, err)
	}
	engineBase := os.Getenv("ENGINE_URL")
	if engineBase == "" {
		engineBase = os.Getenv("OLLAMA_URL")
	}
	// The iGPU helper is its own container (jarvis-engine-igpu), reached
	// by name on the compose network; IGPU_URL overrides that for hosts
	// where the worker runs outside compose.
	igpuBase := os.Getenv("IGPU_URL")
	if igpuBase == "" {
		igpuBase = defaultIGPUURL
	}
	engines := map[string]planworker.Engine{}
	var mu sync.Mutex
	frontEnd := os.Getenv("JARVIS_FRONTEND_MODEL")
	if frontEnd == "" {
		// The iGPU helper, by the name its llama.cpp engine reports.
		frontEnd = "jarvis-igpu.gguf"
	}
	promptsDir := os.Getenv("WORKER_PROMPTS_DIR")
	if promptsDir == "" {
		promptsDir = "prompts"
	}
	// WORKER_REPO_ROOT is the repo the plan step summarises for the model
	// (the worker runs with the repo root as its CWD by default).
	// The capability catalog is optional: a missing or unreadable file
	// means the planner simply cannot emit capability cards (it still
	// plans normal model-executed tasks), so a load failure is logged and
	// passes a nil catalog rather than failing the whole handler.
	catPath := os.Getenv("WORKER_CAPABILITIES_FILE")
	if catPath == "" {
		catPath = "config/capabilities.yaml"
	}
	var cat *catalog.File
	if c, cerr := catalog.Load(catPath); cerr != nil {
		log.Printf("worker: no capability catalog at %s (%v) — the planner cannot emit capability cards", catPath, cerr)
	} else {
		cat = c
	}
	pipe, err := planworker.NewPipeline(promptsDir, os.Getenv("WORKER_REPO_ROOT"), reg, cat)
	if err != nil {
		return nil, fmt.Errorf("planning pipeline: %w", err)
	}
	return &planworker.Handler{
		Models: reg,
		Engines: func(endpoint string) planworker.Engine {
			base := mapEngineEndpoint(endpoint, engineBase, igpuBase)
			mu.Lock()
			defer mu.Unlock()
			if e, ok := engines[base]; ok {
				return e
			}
			// Planning chat on a local engine goes through
			// planworker.ClientEngine (uncapped, engine auth from
			// ENGINE_AUTH_FILE) — see docs/runtime/engine-callers.md.
			// A resident planner (Strata, `openai-compatible` in the
			// registry) gets the same client; the handler never asks
			// it to load or unload a model.
			e := planworker.NewClientEngine(base)
			engines[base] = e
			return e
		},
		Cloud:    planworker.NewAPI(),
		Planner:  pipe,
		FrontEnd: frontEnd,
	}, nil
}

// defaultIGPUURL is where the worker reaches the iGPU helper container
// from inside the compose network.
const defaultIGPUURL = "http://jarvis-engine-igpu:11435"

// mapEngineEndpoint maps a model-registry endpoint to the engine base
// URL the worker actually calls. The worker runs beside the engines
// (docker compose), where the registry's host-local endpoints
// (localhost:11434) are not reachable, so the engine env vars take
// precedence over them. The iGPU helper is a different container from
// the brain — its own container, its own port — so its endpoint is
// routed to IGPU_URL instead of being collapsed into the brain:
//
//	:11434 → the brain   (ENGINE_URL / OLLAMA_URL)
//	:11435 → the iGPU    (IGPU_URL)
//	other ports → the brain, as before
//
// (the MoE ft serve on :11436 keeps the brain's address)
//
// With engineBase empty (the worker runs on the host) the endpoint is
// passed through unchanged — localhost:11435 is then the host-published
// port of the same container.
func mapEngineEndpoint(endpoint, engineBase, igpuURL string) string {
	if engineBase == "" {
		return endpoint
	}
	if u, err := url.Parse(endpoint); err == nil && u.Port() == "11435" {
		return igpuURL
	}
	return engineBase
}

// resolvePlanJobStore settles a plan job's agentjob store entry so the
// agent-run loop never picks it up as a build round: B1 ingests plan jobs
// as ready (store-only anchor) and the loop claims ready jobs. A missing
// entry (the bridge ingest has not landed) is created first, so the store
// stays whole.
func resolvePlanJobStore(store *agentjob.Store, msg queue.Message, model, summary, runErr string) {
	st := agentjob.State{
		Status:     agentjob.Done,
		Model:      model,
		Summary:    summary,
		FinishedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if runErr != "" {
		st.Status = agentjob.Failed
		st.Error = runErr
		st.Summary = ""
	}
	if _, err := store.Get(msg.ID); err != nil {
		if _, ierr := store.Ingest(agentjob.Spec{
			ID: msg.ID, Title: msg.Title, Instructions: msg.Instructions,
			Branch: msg.Branch, DependsOn: msg.DependsOn, Driver: msg.Driver,
			Class: msg.Class, Priority: msg.Priority, CreatedAt: msg.CreatedAt, Source: msg.Source,
			ReasoningEffort: msg.ReasoningEffort,
		}); ierr != nil {
			log.Printf("worker: plan job %s: store ingest for resolution: %v", msg.ID, ierr)
		}
	}
	if err := store.SetStatus(msg.ID, st); err != nil {
		log.Printf("worker: plan job %s: store resolution: %v", msg.ID, err)
	}
}

// photoSpecDefaults fills the photo-pipeline defaults into an image job's
// spec when the message left a field empty: the prompt becomes the
// title/instructions and is stored in the job's prompt sidecar (the
// jarvis-photo code executor reads it from there — the job runs as code,
// never as a model round), the job runs as class fix at the front of the
// band (photo jobs almost always take priority), and on the igpu driver —
// the brain-swap window is what runs photo jobs (docs/brain-swap.md).
// sidecarErr reports a failed sidecar write (the job would be useless
// without its prompt).
func photoSpecDefaults(spec *agentjob.Spec, dataDir, prompt string) (sidecarErr error) {
	if spec.Title == "" {
		spec.Title = prompt
	}
	if spec.Instructions == "" {
		spec.Instructions = prompt
	}
	if spec.Class == "" {
		spec.Class = agentjob.ClassFix
	}
	if spec.Priority == 0 {
		spec.Priority = 100
	}
	if spec.Driver == "" {
		spec.Driver = "igpu"
	}
	// The photo tag is what the queue watcher keys on to bracket the
	// batch with a brain-swap window (scripts/agent-run) — photo work
	// never runs with the brain on the 4090.
	if !spec.HasTag(agentjob.TagPhoto) {
		spec.Tags = append(spec.Tags, agentjob.TagPhoto)
	}
	// The executor reads the prompt from the sidecar, so store it before the
	// job lands ready.
	if prompt != "" {
		return photo.WritePrompt(dataDir, spec.ID, prompt)
	}
	return nil
}

// getQueueDepths queries RabbitMQ for the pending message count on each
// managed queue. Returns a map of queue-name → depth.
func getQueueDepths(conn *queue.Conn) map[string]int {
	depths := make(map[string]int)
	for _, q := range queue.AllQueues {
		n, err := conn.QueueDepth(q)
		if err != nil {
			continue
		}
		depths[q] = n
	}
	return depths
}

// parseParamCount converts a parameter size string like "27.3B" or "7B"
// into a float64 representing billions of parameters.
func parseParamCount(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	suffix := string(s[len(s)-1])
	var multiplier float64
	switch suffix {
	case "B", "b":
		multiplier = 1.0
		s = s[:len(s)-1]
	case "M", "m":
		multiplier = 0.001
		s = s[:len(s)-1]
	default:
		// No recognized suffix — treat as billions directly.
		multiplier = 1.0
	}
	var n float64
	_, err := fmt.Sscanf(s, "%f", &n)
	if err != nil {
		return 0
	}
	return n * multiplier
}

// planEngineBase is the engine base URL a plan job's model is served from
// (the address the planner actually calls), for its /health probe.
func planEngineBase(h *planworker.Handler, modelID string) string {
	engineBase := os.Getenv("ENGINE_URL")
	if engineBase == "" {
		engineBase = os.Getenv("OLLAMA_URL")
	}
	igpuBase := os.Getenv("IGPU_URL")
	if igpuBase == "" {
		igpuBase = defaultIGPUURL
	}
	for _, m := range h.Models.Models {
		if m.ID == modelID {
			return strings.TrimRight(mapEngineEndpoint(m.Endpoint, engineBase, igpuBase), "/")
		}
	}
	return strings.TrimRight(engineBase, "/")
}

// reportWorkerFailure files a failed queue job with the error queue
// (source "worker"); a text job has no agentjob entry of its own, so
// ReportNew makes one. Text jobs are anchors (nothing resumes them); a plan job is
// put back in the ready queue when its fix is done. It reports true when
// the job now waits for a fix.
func reportWorkerFailure(rp *errq.Reporter, msg queue.Message, kind string, err error, anchor bool) bool {
	return rp.ReportNew(errq.Report{
		SourceJob: msg.ID, Source: "worker", Anchor: anchor,
		Error:   kind + " job failed: " + err.Error(),
		LogTail: err.Error(),
	}, msg.Title, msg.Instructions) != ""
}
