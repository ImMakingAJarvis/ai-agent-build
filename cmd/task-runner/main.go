// task-runner is the C1 execution loop host service (Phase C of
// docs/work-board/PLAN.md): it consumes the location queues
// (jobs.gpu/jobs.cpu/jobs.igpu) that plane-bridge publishes run_task jobs
// onto and drives each card to Done or Blocked — branch, worktree, the
// loopd round (LLM lane), acceptance check, commit, merge, NOTES.md line,
// board comments.
//
// It runs on the host, not in the worker container: the worker mounts the
// repo read-only and carries no git, no Go toolchain, while the loop needs
// a writable worktree and the Go toolchain for the build/lint gate. The
// model round itself runs in loopd (m9-3): the repo is mounted into the
// loopd container at its host path, so the worktree is visible there. The
// worker's placeholder location consumers (which would have been competing
// consumers for these queues) were removed with C1.
//
// Environment (from ~/.config/jarvis/agent.env):
//
//	RABBITMQ_URL          AMQP URL (optional — the queue package's default
//	                      is the host port 127.0.0.1:5672, like the bridge)
//	PLANE_URL / PLANE_API_KEY / PLANE_WORKSPACE / PLANE_BOT_EMAIL /
//	PLANE_BOT_PASSWORD    board access (cards, states, comments — the bot)
//	TASK_RUNNER_REPO      main checkout — used by the gh CLI for the
//	                      epic's draft PR and as the models-file default
//	                      (default /home/agent/ai-agent-build). The card
//	                      worktrees no longer live under it (J4).
//	TASK_RUNNER_SLUG      store slug of the repo the cards drive
//	                      (default ai-agent-build)
//	TASK_RUNNER_REPOS_ROOT  shared store's mirrors root
//	                      (default /var/lib/jarvis/repos)
//	TASK_RUNNER_TREES_ROOT  shared store's worktree trees root
//	                      (default /var/lib/jarvis/trees)
//	TASK_RUNNER_MODELS_FILE  model registry (default <repo>/config/models.yaml)
//	TASK_RUNNER_LOOPD     loopd base URL for the LLM lane's runtime tasks
//	                      (default http://127.0.0.1:9110)
//	TASK_RUNNER_LOOPD_TOKEN
//	                      loopd bearer token file
//	                      (default ~/.local/share/jarvis/secrets/loopd-token)
//	TASK_RUNNER_PRS       "off" stops the runner opening the epic's draft PR
//	                      (default on: gh + ghapp-token, docs/github-access.md)
//	JARVIS_DATA_DIR       agent job store dir (default ~/.local/share/jarvis —
//	                      the same store plane-bridge writes into)
//	SUNSHINE_ENDPOINT / STEAM_ENDPOINT  optional extras for the game
//	                      watchdog (it always runs: Sunshine/Steam are
//	                      detected via /proc, NVENC utilization as a
//	                      fallback) — while a stream is active the GPU
//	                      location queue is paused, so GPU jobs wait in
//	                      the lane
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/streamwatcher"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/taskrunner"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/worktreestore"
)

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "task-runner")
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	repo := envOr("TASK_RUNNER_REPO", "/home/agent/ai-agent-build")
	modelsFile := envOr("TASK_RUNNER_MODELS_FILE", filepath.Join(repo, "config", "models.yaml"))
	// The shared mainline store (J1/J4): epic and task trees are its
	// worktrees under TreesRoot/<slug>, cut from the bare mirror in
	// ReposRoot. The checkout above stays for gh and the models file.
	wtStore := &worktreestore.Store{
		ReposRoot: envOr("TASK_RUNNER_REPOS_ROOT", worktreestore.DefaultReposRoot),
		TreesRoot: envOr("TASK_RUNNER_TREES_ROOT", worktreestore.DefaultTreesRoot),
	}
	slug := envOr("TASK_RUNNER_SLUG", "ai-agent-build")

	client, err := plane.FromEnv()
	if err != nil {
		return fmt.Errorf("plane client: %w", err)
	}
	reg, err := registry.Load(modelsFile)
	if err != nil {
		return fmt.Errorf("model registry: %w", err)
	}
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return fmt.Errorf("opening job store: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The broker may be down at boot (docker restarts after a crash);
	// retry rather than flap through systemd.
	var conn *queue.Conn
	for {
		conn, err = queue.NewConn()
		if err == nil {
			break
		}
		log.Warn("rabbitmq unavailable, retrying", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Second):
		}
	}
	defer conn.Close()
	log.Info("connected to rabbitmq")

	// Lifecycle events (plan §3.4): job.run_task.* for the cards this
	// service drives. Fire-and-forget — a failed event is logged, never
	// fatal to the run.
	events, err := queue.NewEventPublisher(conn, "task-runner")
	if err != nil {
		log.Warn("events publisher unavailable (events disabled)", "err", err)
		events = nil
	} else {
		defer events.Close()
	}
	emitEvent := func(e queue.Event) {
		if events == nil {
			return
		}
		if err := events.Publish(ctx, e); err != nil {
			log.Warn("publish event", "key", e.RoutingKey(), "err", err)
		}
	}

	// Placement at run time: live memory readings plus the box locations
	// detected at boot (the runner re-decides, so a bridge placement made
	// under different VRAM pressure is not binding).
	present := placement.Detect(ctx)
	log.Info("box locations detected", "locations", placement.Names(present))
	live := func(ctx context.Context) (placement.State, error) {
		r, err := fit.Live{}.Readings(ctx)
		if err != nil {
			return placement.State{}, err
		}
		return placement.State{FreeVRAMGB: r.FreeVRAMGB, FreeRAMGB: r.FreeRAMGB, Present: present}, nil
	}

	runner := &taskrunner.Runner{
		Board:    client,
		Registry: reg,
		Repo:     repo,
		Store:    wtStore,
		Slug:     slug,
		Harness: taskrunner.LoopdHarness{
			BaseURL:   envOr("TASK_RUNNER_LOOPD", "http://127.0.0.1:9110"),
			TokenFile: envOr("TASK_RUNNER_LOOPD_TOKEN", "/home/agent/.local/share/jarvis/secrets/loopd-token"),
			Poll:      5 * time.Second,
			Log:       log,
		},
		Checks:      taskrunner.ShellChecker{},
		Live:        live,
		MaxAttempts: 3,
		// Capability cards (plan §3.7) are submitted to cap.<cap> on this
		// same connection and awaited on their per-card flow queue — no LLM
		// round. Normal cards never touch it.
		Caps: taskrunner.NewQueueCapabilityClient(conn),
		Log:  log,
	}
	// Epic PRs (C3): a draft PR per epic branch, opened after the first
	// pushed task and marked ready when every task is Done.
	// TASK_RUNNER_PRS=off turns it off.
	if !strings.EqualFold(envOr("TASK_RUNNER_PRS", "on"), "off") {
		runner.PRs = taskrunner.GHPRClient{Repo: repo}
	}

	// Cloud lane (C3): cloud models run as one-shot Claude Code
	// sessions — the agent-cloud lane's proven path (docs/work-board/
	// NOTES.md). Enabled when the claude binary is on PATH and the
	// Anthropic key is set; TASK_RUNNER_CLOUD=off forces it off, and a
	// missing binary/key only disables the lane, never the runner.
	if !strings.EqualFold(envOr("TASK_RUNNER_CLOUD", "on"), "off") {
		cloudBin := envOr("TASK_RUNNER_CLAUDE_BIN", "claude")
		if _, err := exec.LookPath(cloudBin); err != nil || os.Getenv("ANTHROPIC_API_KEY") == "" {
			log.Warn("cloud lane disabled (no claude binary or ANTHROPIC_API_KEY)", "bin", cloudBin)
		} else {
			runner.CloudHarness = func(model string) taskrunner.Harness {
				return taskrunner.ClaudeCLI{Model: model, Bin: cloudBin, Log: log}
			}
			log.Info("cloud lane enabled (one-shot Claude Code sessions)", "bin", cloudBin)
		}
	}

	// Settle the job's store entry from the run result. A missing entry
	// (the bridge ingest has not landed) is created first, so the store
	// stays whole — the same pattern as the worker's plan-job resolution.
	settle := func(msg queue.Message, st agentjob.State) {
		if _, err := store.Get(msg.ID); err != nil {
			if _, ierr := store.Ingest(agentjob.Spec{
				ID: msg.ID, Title: msg.Title, Instructions: msg.Instructions,
				Class: msg.Class, Priority: msg.Priority, CreatedAt: msg.CreatedAt, Source: msg.Source,
			}); ierr != nil {
				log.Error("store ingest for resolution", "job", msg.ID, "err", ierr)
			}
		}
		if err := store.SetStatus(msg.ID, st); err != nil {
			log.Error("store resolution", "job", msg.ID, "err", err)
		}
	}

	errReporter := errq.NewReporter(store)

	handler := func(msg queue.Message) error {
		job, err := taskrunner.Parse([]byte(msg.Instructions))
		if err != nil {
			// Garbage on the location queue: settle the entry (if any)
			// failed and ack — a nack without requeue would just drop it,
			// and requeueing would loop forever.
			log.Error("run_task message rejected", "job", msg.ID, "err", err)
			settle(msg, agentjob.State{Status: agentjob.Failed, Error: err.Error(), FinishedAt: now()})
			emitEvent(queue.JobEventWith(msg, "run_task", "failed", map[string]any{"error": err.Error()}))
			return nil
		}
		// The fix-class gate (internal/taskrunner/fixgate.go): a Plane
		// run_task is background class — ready fix jobs the local driver
		// can run always start first. The entry settles skipped through
		// the yield/wait path (the card stays Ready, the bridge's catch-up
		// re-triggers), never running, so a Plane job cannot hold the
		// running slot behind a fix backlog. Chat preemption is untouched.
		if fixes := taskrunner.ReadyLocalFixes(store, time.Now()); len(fixes) > 0 {
			summary := fmt.Sprintf("deferred behind %d ready fix job(s): fix outranks Plane run_task", len(fixes))
			log.Info("run_task deferred behind fix backlog", "job", msg.ID,
				"fixes", len(fixes), "first", fixes[0].ID)
			settle(msg, agentjob.State{Status: agentjob.Skipped, Summary: summary, FinishedAt: now()})
			emitEvent(queue.JobEventWith(msg, "run_task", "progress",
				map[string]any{"waiting": "fix backlog", "fixes": len(fixes)}))
			return nil
		}
		log.Info("run_task picked up", "job", msg.ID, "item", job.Item.ID,
			"name", job.Item.Name, "model", job.ModelID())
		settle(msg, agentjob.State{Status: agentjob.Running, PID: os.Getpid(), StartedAt: now()})
		emitEvent(queue.JobEventWith(msg, "run_task", "started",
			map[string]any{"item": job.Item.ID, "model": job.ModelID(), "lane": msg.Type}))

		res, err := runner.Run(ctx, job)
		switch {
		case err != nil:
			// Infrastructure failure (board unreachable, git error): the
			// card state is unknown, so the entry fails and the bridge's
			// catch-up re-triggers it (terminal entry + card state).
			log.Error("run_task failed", "job", msg.ID, "err", err)
			settle(msg, agentjob.State{Status: agentjob.Failed, Error: err.Error(), FinishedAt: now()})
			emitEvent(queue.JobEventWith(msg, "run_task", "failed", map[string]any{"error": err.Error()}))
		case res.Waiting:
			// Deps not done (or cloud, not wired yet): the card stays
			// Ready; skipped is the terminal "settled without a verdict"
			// state, so the bridge's next catch-up re-triggers the job.
			log.Info("run_task waiting", "job", msg.ID, "why", res.Summary)
			settle(msg, agentjob.State{Status: agentjob.Skipped, Summary: res.Summary, FinishedAt: now()})
			emitEvent(queue.JobEventWith(msg, "run_task", "progress", map[string]any{"waiting": res.Summary}))
		case res.Blocked:
			log.Info("run_task blocked", "job", msg.ID, "why", res.Summary)
			// A card Blocked after its attempts (res.Error carries the last
			// check output) goes to the error queue; the entry then waits for
			// the fix instead of settling. Policy blocks (no model, deps) have
			// no Error and are not failures.
			if reportBlocked(errReporter, msg.ID, res) {
				emitEvent(queue.JobEventWith(msg, "run_task", "failed",
					map[string]any{"blocked": true, "reason": res.Summary, "error_queue": true}))
				return nil
			}
			settle(msg, agentjob.State{
				Status: agentjob.Done, Summary: "blocked: " + res.Summary,
				Error: res.Error, FinishedAt: now(),
			})
			emitEvent(queue.JobEventWith(msg, "run_task", "failed",
				map[string]any{"blocked": true, "reason": res.Summary}))
		case res.Passed:
			log.Info("run_task done", "job", msg.ID, "summary", res.Summary)
			settle(msg, agentjob.State{Status: agentjob.Done, Summary: res.Summary, FinishedAt: now()})
			emitEvent(queue.JobEventWith(msg, "run_task", "done", map[string]any{"summary": res.Summary}))
		default:
			log.Error("run_task ended without a result", "job", msg.ID)
			settle(msg, agentjob.State{Status: agentjob.Failed,
				Error: "run ended without a result", FinishedAt: now()})
			emitEvent(queue.JobEventWith(msg, "run_task", "failed",
				map[string]any{"error": "run ended without a result"}))
		}
		return nil
	}

	lw := queue.NewLocationWorkers(conn, handler)
	if err := lw.Start(); err != nil {
		return fmt.Errorf("location workers: %w", err)
	}
	defer lw.Stop()

	// Game watchdog for the queue lane: a GAME stream (a Steam game
	// running on this host, locally or via Remote Play) pauses the GPU
	// location queue — GPU jobs wait in the lane while the game holds
	// the 4090. The brain stop itself is resourced's, not the
	// task-runner's. A Sunshine stream on this box is plain desktop
	// streaming (NVENC only, a few hundred MB) and coexists with the
	// GPU work, so it pauses nothing. Pause/Resume are no-ops when the
	// queue is not in the expected state, so the transitions can never
	// wedge the lane. The watcher always runs — Steam games are
	// detected via a /proc-cmdline scan, Sunshine over /proc or its API,
	// NVENC utilization the fallback; the endpoints are optional extras.
	// The GPU lane is paused while a game holds the 4090 OR a needs-brain
	// cloud job holds (or has reserved) the brain (agentjob brain-hold,
	// docs/agent-lanes.md); it resumes only when neither is true, so one
	// condition ending never reopens the lane under the other. A card
	// already running is not interrupted.
	gate := &gpuGate{lw: lw, log: log}
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				gate.setBrain(store.BrainHolder(time.Now()))
			}
		}
	}()
	streamCh := make(chan streamwatcher.StateChange, 1)
	streamWatcher := streamwatcher.New(streamwatcher.Config{
		SunshineEndpoint: os.Getenv("SUNSHINE_ENDPOINT"),
		SteamEndpoint:    os.Getenv("STEAM_ENDPOINT"),
	})
	streamWatcher.Start(streamCh)
	go func() {
		for change := range streamCh {
			switch {
			case change.Stream.IsGame():
				log.Info("game stream started — pausing the GPU location queue", "stream", change.Stream)
				gate.setGame(true)
			case change.Stream != streamwatcher.NoStream:
				log.Info("desktop stream started — the GPU location queue stays open (NVENC only)", "stream", change.Stream)
			default:
				log.Info("stream ended — the GPU location queue may resume")
				gate.setGame(false)
			}
		}
	}()

	log.Info("task-runner listening", "queues", queue.LocationQueues, "repo", repo,
		"store", wtStore.ReposRoot, "trees", wtStore.TreesRoot, "slug", slug)
	<-ctx.Done()
	log.Info("task-runner stopping")
	return nil
}

// reportBlocked files a card that ended Blocked after its attempts with
// the error queue (source "task-runner"; an anchor: when the fix is done
// the entry settles, the card is not re-run by agent-run). It reports
// true when the entry now waits for a fix; a Blocked result with no
// check output is a policy block and is not reported.
func reportBlocked(rp *errq.Reporter, jobID string, res taskrunner.Result) bool {
	if res.Error == "" {
		return false
	}
	return rp.Report(errq.Report{
		SourceJob: jobID, Source: "task-runner", Anchor: true,
		Error:   "card blocked: " + res.Summary,
		LogTail: res.Error,
	}) != ""
}
