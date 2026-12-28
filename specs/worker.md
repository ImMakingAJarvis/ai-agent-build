---
id: worker
name: Queue worker (jarvis-worker)
summary: Consumes the raw RabbitMQ worker queues (voice/fix/image/coding/background) and runs plan_epic planning jobs.
group: plumbing
kind: container
status: active
compose: [worker]
binaries: [cmd/worker, scripts/jarvis-worker.service]
ports: ["9101 metrics (compose network)"]
docs: [docs/agent-jobs.md, docs/work-board/PLAN.md]
assumes: [planner.default, executor.local, brain.model]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: rabbitmq
    why: "consumes the worker queues, emits job.* events"
  - to: engine
    why: "runs text jobs on the brain (ENGINE_URL)"
  - to: engine-igpu
    why: "registry endpoint for the iGPU (IGPU_URL)"
  - to: jarvis-jobs
    why: "ingests image messages as photo jobs into the agentjob store"
  - to: plane
    why: "delivers finished plans (page + sub-items)"
  - to: anthropic-api
    why: "cloud planner/reviewer models from the registry"
  - to: postgres
    why: "persists worker job results to the shared Postgres DB"
---

## Purpose

The raw-queue consumer. Priority order voice > fix > image > coding >
background (the highest non-empty queue is always unpaused). Text jobs
run on the model `pickModel` chooses; `image` messages become photo-tagged
agent jobs; `plan_epic`/`replan_epic` jobs run the Plan → Decompose →
Review pipeline (`prompts/`, `config/models.yaml`) and deliver **into the
job store** (pf-5): `planworker.Deliverer` ingests one job per planned
task — its executor, its acceptance check, its `depends_on` mapped from
the plan's task ids to the sibling job ids, the epic record as parent and
root — and publishes one `task.submitted` loop event per task for the
listener to mirror. It writes no Plane items of its own; a plan job whose
instructions parse (`planworker.Parse`, which needs a model) is the only
thing diverted to the handler, so a store-only job never reaches it.
Planning chat on a local engine goes out uncapped and unpinned via
`planworker.ClientEngine` → `models.Client.ChatPlan` (no `max_tokens` —
a PLAN.md is longer than a chat reply — and no `id_slot`, the brain being
Strata; docs/runtime/engine-callers.md). A planner on an
`openai-compatible` engine (the brain) is **resident** when its registry
entry has no window restriction: the handler checks the engine serves it
and swaps nothing — the load/unload path is for llama.cpp/Ollama engines
only, and unloading the brain would stop every running round
(specs/engine.md). A planning job whose model has `window: planning` in
the registry (DeepSeek on the planner engine) is not run here: the worker
parks it in the job store and the planner container runs it in the next
planning window (specs/planner.md). `Handler.Run` also refuses such a model
before dispatch, so a direct handler or `plan-verify` call cannot fall into
the swap path.
Decompose defaults to no dependencies (pq-4): a `dependencies` edge is
added only when a card needs something another card produces (a file, an
API, a measured number), and a card that benchmarks or measures the brain,
or needs the queue empty, gets tag `needs-brain`. The review step removes
dependency edges (and chains) the cards' contents do not justify, so
independent cards of an epic run in parallel.
A decompose (or review) reply whose task descriptions are under 200
characters or only point at the plan ("Job 2a of the plan") is rejected
and retried (`planworker.CheckDescriptions`): every task card carries its
full brief, with line breaks kept as `<br>`.
Executor policy (`planworker.ExecutorPolicy`): the decompose prompt states
it, and delivery enforces it — a task without a cloud tag gets the default
executor, a tagged one the cloud executor, whatever the model wrote (an
override is logged). Env: `PLAN_DEFAULT_EXECUTOR` (`mistral-5-nano`),
`PLAN_CLOUD_EXECUTOR` (`claude-sonnet-5-5`), `PLAN_CLOUD_TAGS`
(`needs-local-model,benchmark,timing,self-test`).
`testtools/enqueue` (`go run ./testtools/enqueue`) is the test-publish CLI
— a verification tool, not a deployed command (testtools/README.md). Not
the same queue as the agentjob store that agent-run pulls from
(docs/system-frame.md §4.2).

## Role among the workers

Three worker families share this stack; do not mix them up:

1. **agent-run** — the host systemd loop; pulls jobs from the **agentjob
   store** (`jarvis-jobs next`), each round a Claude Code session. Not
   this container.
2. **jarvis-worker** (this spec) — consumes the **RabbitMQ raw queues**
   (`voice`/`fix`/`coding`/`image`/`background` plus the placement
   queues `jobs.gpu`/`jobs.cpu`/`jobs.igpu`): routes text jobs to models
   via the registry, runs the `plan_epic` pipeline, and re-ingests
   `image` messages as photo-tagged agent jobs into the store (so the
   swap window runs them as code). docs/system-frame.md §4.2 covers the
   store-vs-raw-queue split.
3. **Capability workers** — `cap-echo`, `llm-small-worker`,
   `image-describe-worker`, `bench-worker`, `image-gen-worker`,
   `audio-transcribe-worker`: event-driven `cap.*` request/response
   workers on the capworker SDK (`internal/capworker`); they execute
   what a round submits with `jarvis-mq submit` and reply on the
   request's flow queue (docs/event-driven.md). They never consume the
   raw queues, and this container never executes a `cap.*` request —
   the worker's only contact with that world is re-ingesting `image`
   messages into the job store.

## Interfaces

- Consumes `voice`, `fix`, `image`, `coding`, `background`.
- Emits `job.<cap>.started|done|failed` on the `events` exchange.
- Requests its resourced lease (`POST /lease`, `internal/capworker/lease.go`)
  with `kind: "worker"` always, and `link` only when a URL is known for the
  job (omitted otherwise; nothing names one today).
- Metrics on :9101.

## Configuration

- Compose env: `ENGINE_URL` (the Strata brain, `http://jarvis-engine:8080`),
  `ENGINE_AUTH_FILE` (its Bearer key), `IGPU_URL`, `RABBITMQ_URL`,
  `WORKER_MODELS_FILE=/config/models.yaml`, `WORKER_PROMPTS_DIR`,
  `WORKER_REPO_ROOT`, `DASHBOARD_ADDR`; `env_file: agent.env`.
- Mounts the **deploy tree's** `config/`, `prompts/` and the repo itself
  read-only (`/home/agent/deploy/ai-agent-build` — the checkout
  `jarvis-repo-refresh` keeps at origin/main; never the working
  checkout, which sits on whatever branch a job left it on), plus the
  brain key file at `/opt/strata-key/strata-api-key` (host
  `/var/lib/jarvis/engine`, ro).
- The registry may also carry the optional M6.1 fields `load_seconds`,
  `capabilities`, `arch`, `kv_type`, `tool_protocol` and `start`/`stop`;
  start/stop are the commands the runtime's suspend/resume (M6.2) will run.
- The v2 capability envelope carries an optional `post_step` field
  (card m6-5f): a shell command the *capability* worker (capworker SDK,
  not this container) runs in the request's `out_dir` after the main
  step succeeds — the semantics live in docs/event-driven.md,
  "Capability envelope (v2)".
- Brave web search access (job chat-1796887801-645f): `BRAVE_API_KEY`
  arrives via `env_file: agent.env` (a mirror of the dashboard secret
  `Brave-API-key`, picked up on the next container recreate), and the
  secret store is mounted at
  `~/.local/share/jarvis/secrets/` (`HOME=/home/agent`), readable with
  `internal/secrets.Store` — the same file `jarvis-secrets get` reads on
  the host. Nothing in the worker uses it yet; this is access, not a
  feature.

## Data

- Job history and metrics; agentjob store entries for ingested jobs;
  plan output (`tasks.json`, `plan.md`) per plan job.
- Outside the store's `files` mode, the job lifecycle is also mirrored
  into Postgres `job_runs` (the runs ledger, pgq-11): one attempt row at
  start (`JARVIS_WORKER_ID`/`JARVIS_NODE` name the worker), outcome,
  duration, tokens and costs at finish. Mirror failures are logged and
  never fail a job.

## Deploy

    docker compose build worker && docker compose up -d worker

`scripts/jarvis-worker.service` is the pre-containerization unit (legacy).

## Verify live

    docker logs --tail 20 jarvis-worker
    go run ./testtools/enqueue --type=fix --id=check-$(date +%s) --prompt="Say ok"   # then watch the log
    # the plan_epic path (planner dispatch, resident check, stub delivery):
    /tmp/plan-verify -job cmd/plan-verify/testdata/sample-job.json   # specs/plan-verify.md
    # consumer survival across a broker restart:
    rabbitmqctl -q list_queues name consumers  # (or management API) shows 1
    # consumer on voice/fix/image/coding/background; after
    # `docker restart jarvis-rabbitmq` the worker logs "re-subscribed
    # after reconnect" per queue and the consumer counts return.

## Failure modes

- Crash-looped for a day while the broker could not boot (2026-11-04).
- Spoke the Ollama API to a llama.cpp engine (fixed 2026-10-29, PR #113).
- A local planner only runs when the engine's served name matches the
  registry id (open since 2026-11-02, "D1 naming gap"). Closed for
  resident planners: the handler matches the registry id against the
  served name at a `-` boundary either way, or against the
  entry's `served_name` (`mistral-5-nano` is served as `nemochonk-compact`). A mismatch still fails
  the job with "engine … does not serve …" and never swaps.
- Went silent after a broker restart: the consume loops exited on the
  closed deliveries channels and never re-subscribed (2026-11-22, one
  background job sat undelivered for a week). Fixed: a closed channel now
  triggers `Consumer.resubscribe` — Reconnect + declare/bind/qos/consume —
  backing off 5 s while the broker is down.
- Failed a plan job into the error queue during a voice swap window
  (2026-12-14): the brain was out 22:51:58–22:58:57Z, the job's 5-minute
  transient health wait expired 89 s before the brain came back, and the
  fix round found nothing broken. Fixed: engine-down parking (below).

- **Error queue (eq-3).** A text or plan job that fails is first retried once if the error is transient (401/403 from the local engine, 5xx, connection error — including a bare `EOF`/`use of closed network connection`, what net/http answers when a swap window stops the brain mid-call): the worker polls the engine `/health` until 200, then repeats the call. The wait is **15 min for the local engine** (`TransientWaitMaxLocal` — a swap window can hold the brain out that long; `jarvis-swap in` waits up to 15 min for it) and **5 min for a cloud engine** (`TransientWaitMax`); a window longer than the bound still fails the job, which is requeueable. Only a second failure reports to `internal/errq` (source `worker`, redacted tail); a text job is acked and parked as an anchor entry until the fix lands. Needs the job store and `settings.json` under `~/.local/share/jarvis` (already mounted); with the queue disabled the old failure path is unchanged.
- **Engine-down parking (plan jobs).** When a local plan job's failure is transient and the engine still does not answer `/health` after the eq-3 wait, the worker does not report it: it republishes the message to its queue with an `engine_down_parks` payload counter and acks the original, so the job runs when the engine returns (voice swap window, redeploy, maintenance). Bounded at 3 parks (`maxEngineDownParks`, `cmd/worker/park.go` — each park costs one ~5-min health wait); past the cap, or when the broker or the queue name is unusable, the job fails into the error queue as before. A parked attempt writes a `parked` history record (`History.Parked`) and a `parked` job event; it is not a failure. This follows the agent-run convention of keeping a job ready while its driver's engine is down (`BackoffEngineDown`).
