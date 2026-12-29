---
id: plan-verify
name: Plan verify (plan-verify)
summary: Live check of the plan_epic path — runs a planning job against the real registry and the real engines with stub delivery sinks, proving the local planner works without swapping the brain.
group: plumbing
kind: cli
status: active
binaries: [cmd/plan-verify]
ports: ["— (CLI)"]
docs: [docs/work-board/PLAN.md]
assumes: [planner.default, executor.local, brain.model]
depends_on:
  - to: engine
    why: "the planner model runs on the live brain engine (registry endpoint, port 11434); the run is real model output"
  - to: postgres
    why: "job store (dual/db mode)"
---

## Purpose

`plan-verify` answers one question live: **does a `plan_epic` job run on
the planner the registry names, the way `cmd/worker` runs it, without
disturbing the machine?** It covers always-resident local planners; a
`window: planning` entry is refused before any engine call because this
command cannot open the window that would stop the brain. Unit tests prove
the pipeline; this proves the path — registry entry, resident-planner
dispatch, real completions on the engine, schema-valid task list, delivery.
The guard was added after the planning-window planner (PRs #909/#910) so
the no-swap check cannot be bypassed by a window-only model.

Delivery goes to stub sinks — a throwaway agentjob store under `-out`
and a recording event publisher — so a verification run never ingests
real jobs, publishes to the broker or touches Plane. The `board` field
of the job JSON is descriptive: since pf-5 the worker performs no direct
Plane writes (plane-sync mirrors loop events), and plan-verify records
events instead of publishing them.

## Interfaces

- Input: `-job <file.json>` — a `plan_epic`/`replan_epic` instructions
  JSON (the `internal/planworker.Job` contract; sample:
  `cmd/plan-verify/testdata/sample-job.json`).
- Reads: the model registry (`-registry`), prompt templates (`-prompts`),
  the capability catalog (`-catalog`, optional), the repo the plan step
  summarises (`-repo`), and the engine's OpenAI-compatible `/v1` chat at
  the registry endpoint (Bearer key via `models.AuthKey()`).
- Output: `plan.md`, `tasks.json`, `delivered.json` and a stub store
  under `-out`; one `PASS`/`FAIL` line per check; exit 0 only when all
  checks pass. A `window: planning` planner fails check 1 with a
  planning-window refusal and does not contact the engine.
- Writes nothing else: no queue, no real store, no board.

## Configuration

- Flags: `-job` (required), `-registry` (default
  `$WORKER_MODELS_FILE` or `config/models.yaml`), `-prompts` (default
  `$WORKER_PROMPTS_DIR` or `prompts`), `-catalog` (default
  `$WORKER_CAPABILITIES_FILE` or `config/capabilities.yaml`), `-repo`
  (default the working directory — run it from the repo root), `-out`
  (default a fresh temp dir), `-timeout` (default 75m; the pipeline
  bounds each model call at 30m), `-skip-deliver` (pipeline only).
- Env (same precedence as `cmd/worker`): `ENGINE_URL`/`OLLAMA_URL`
  override the registry endpoints for a run beside the engines,
  `IGPU_URL` for the iGPU endpoint, `JARVIS_FRONTEND_MODEL` (default
  `jarvis-igpu.gguf`) names the model a swap must never unload,
  `ENGINE_AUTH_FILE`/`ENGINE_AUTH_TOKEN` for the engine key (default
  `/var/lib/jarvis/engine/strata-api-key`). A trailing `/v1` on a
  registry endpoint is trimmed for the run: the models client appends
  its own paths, and the container worker never hits this because
  `ENGINE_URL` replaces the endpoint wholesale.

## Data

- Nothing persistent. Artifacts live under `-out` (default
  `/tmp/plan-verify-<ts>/`): the plan document, the validated task list,
  the delivery record (task → stub job id → executor, events) and the
  throwaway store.

## Deploy

No daemon, no image: build and run from the repo root on the host.

    go build -o /tmp/plan-verify ./cmd/plan-verify

Confirm: `go build ./...` green on main and the binary's `-h` lists the
flags above.

## Verify live

From the repo root (the registry's `localhost:11434` endpoint is
reachable from the host; the run takes minutes — two long-form
completions on the brain, no swap):

    /tmp/plan-verify -job cmd/plan-verify/testdata/sample-job.json

Expected: `PASS registry`, `PASS pipeline`, `PASS resident` (the
engine's loaded-model set identical before and after), `PASS delivery`,
`PASS local planner verified; artifacts in /tmp/plan-verify-…`. Open
`plan.md` and skim `tasks.json`: the tasks must be real work items with
acceptance checks and executors from the registry. For a job whose model
has `window: planning`, expect `FAIL registry: ... requires a planning
window ...` instead; those jobs belong to the planner container's window,
not to this resident-run check.

## Failure modes

- **Registry says no**: the job's `model_id` is disabled or not tagged
  `planner` → check 1 fails and the run stops (the 2026-12-13 HERMES-1
  shape: a plan job pointing at a model the registry retired).
- **Planning window required**: a `window: planning` model is refused at
  check 1 (and by `Handler.Run` as defense in depth), before any engine or
  cloud call. Use the planner container's window; never open one from this
  verification command.
- **D1 naming gap**: the engine does not serve the registry id →
  `handler.Run` fails with "engine … does not serve …" and never swaps;
  check 2 then reports the loaded set unchanged. Resident planners match
  at a `-` boundary either way, or by the registry entry's `served_name`
  (`mistral-5-nano` ↔ `nemochonk-compact`).
- **A swap happened anyway**: check 2 fails when the loaded-model set
  changes across the run. On the `openai-compatible` engine (Strata) the
  handler treats an unrestricted planner as resident and must never unload
  it; window-only planners are refused instead. A FAIL here is a serious
  regression (it would stop the engine every live round depends on).
- **Decompose churn**: an invalid task list retries up to
  `maxDecomposeRetries`, then fails check 3 — read the pipeline error,
  the prompt or the schema, not the engine.
- **Slow rounds**: a plan step is long-form; at ~48 tok/s a run takes
  minutes. `-timeout` bounds the whole run; a timeout fails check 3 with
  a context error.
- A missing capability catalog only costs capability cards (logged, run
  continues) — the worker behaves the same.