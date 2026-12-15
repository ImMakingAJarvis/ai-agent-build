# Agent lanes: running work in parallel

Audit 2026-11-30 (owner: "a lot of jobs running on Sonnet lately ... why
isn't the local brain also working on something else at the same time?").

## What the audit found

Numbers are from `jobs.jsonl` and `agent.log` on the box, 2026-11-25 to 11-30,
with duplicate history records removed.

| | rounds | hours |
|---|---|---|
| agent-run, local | 157 | 79.4 |
| agent-run, sonnet | 208 | 9.3 |
| sonnet rounds that overlapped any local round | 0 | 0 |

1. **Nothing ever ran in parallel, by design.** `agent-run` is a single bash loop:
   `jarvis-jobs next` → one round → repeat, on whatever driver the job names.
   One global NoBrakes marker (`nobrakes:running`) allows one auto round at a time.
   One set of signal files (`current-job`, `restart-`/`stop-`/`pause-signal`) assumes
   one round. So while a sonnet round ran, the brain was idle.
   ELR does not change this. Its M4.5 card keeps loopd and Claude Code rounds *off*
   each other on slot 0, and loopd only runs `driver: loop` jobs.
2. **Most of the sonnet time was wasted on a re-run loop, not on new work.**
   `jarvis-loopd` (up since 11-29 17:13Z) ran a full `Store.Recover` from
   inside its container. Host PIDs are invisible there, so every running agent-run
   round was reset to `ready` mid-round. `finish` then read that as a `!restart`,
   and agent-run ran the finished job again:
   - ELR-135 (m4-10a): about 65 rounds over 6 h after its work was pushed in round 1
   - ELR-136: 6 rounds; ELR-137: several
   - Local rounds were hit too (agents "fixed" it by writing `state.json` by hand).

   Fixed in PR #309 (`RecoverLoopClaims`).
3. **118 sonnet rounds failed in about 3 s each on "Credit balance is too low".**
   Every queued sonnet job failed in turn until a round turned on `no-cloud` (PR #308).
4. **The current sonnet chain is mostly real exclusivity, not a data dependency.**
   - bm-2 → bm-2b → p-1, and gate-b, all drive or measure the brain, so they must
     not overlap local rounds or each other.
   - The pure code and doc cards (m4-split, m4-7a, m4-8a, m4-10a/b) needed no GPU.
     Those could have run beside local work.
5. **Plane is in the hot path and rate-limited.** The API answers 429 in 0.09 s.
   `jarvis-board` waits it out until its timeout, so rounds spent minutes on board
   calls that never landed. Owner's call (2026-11-30): Plane becomes a view and
   assignment UI, not the source of truth (see step 4 below).

## Step 1 (built, PR: feat-agent-lanes): a cloud lane

Opt-in with `AGENT_LANES=split` in `agent.env`:

- **`agent-run`** takes the local lane: `jarvis-jobs next -lane local` (local, igpu,
  superagent, photo).
- **`agent-cloud`** (new unit) takes sonnet/opus jobs: `jarvis-jobs next -lane cloud`,
  `run -lane cloud -auto`, full auto only.
  - It has its own NoBrakes marker (`nobrakes:running:cloud`), its own signal dir
    (`~/.config/jarvis/lanes/cloud/`), and its own checkout (`~/ai-agent-build-cloud`,
    detached at `origin/main`; leftovers are stashed, never deleted).
  - Since the parallel-queue plan (pq-1, 2026-12-12) it runs up to
    `cloud_workers` workers (default 1, range 1..6, `jarvis-jobs workers
    --lane cloud [N]`): one loop per index, each with its own worktree
    (`~/ai-agent-build-cloud-<n>`), NoBrakes marker
    (`nobrakes:running:cloud:<n>`) and signal dir (`lanes/cloud-<n>/`).
    Job state records `lane` + `worker`; claims are atomic (store lock).
    Credit-low stays lane-wide: one worker touching `no-cloud` parks all.
  - On "credit balance too low" it turns paid drivers off once and re-queues the
    job, instead of failing the whole queue.
- **Tag `needs-brain`** marks a cloud job that needs the 4090 to itself (bench, gate,
  pilot). It takes `~/.local/state/jarvis/brain-hold`.
  - "Brain work" here means agent-run local rounds, loopd jobs and task-runner cards
    (those record no driver; anything not sonnet/opus/igpu/photo counts).
  - While any brain work runs, the marker is a 2-minute **reservation**, refreshed
    on every retry. The local lane and the task-runner's GPU queue start nothing new,
    the running work drains, and then the job runs. A steady stream of short local
    jobs cannot starve it.
- The dashboard Stop button finds the job's lane from the new `lane` state
  field (and the worker's signal dir from `worker`).

Turning it on (owner, on the box):

    sudo -iu agent
    cd ~/ai-agent-build && git pull && go build -o /tmp/jarvis-jobs ./cmd/jarvis-jobs \
      && sudo install -m 755 /tmp/jarvis-jobs /usr/local/bin/jarvis-jobs
    scripts/install_agent_run.sh
    for j in elr-p-1-pilot elr-bm-2b-crush-baseline elr-m4-7b-gate-b; do jarvis-jobs tag $j needs-brain; done
    echo AGENT_LANES=split >> ~/.config/jarvis/agent.env
    sudo systemctl enable --now agent-cloud && agent-run-restart

Tag the brain-bound jobs **before** turning lanes on. An untagged bench would run
beside local rounds and its numbers would be wrong.

## Step 2: an igpu lane (small)

The iGPU engine (`jarvis-engine-igpu`, :11435) is a separate device. igpu jobs never
need to wait for a brain round. Add `-lane igpu` (driver igpu) and run a third loop
instance. Same mechanics as step 1.

## Step 3: local work in parallel, by resources (owner, 2026-11-30)

> "It should be based on what work is ready to be worked on (work whose pre-work is
> already satisfied), and if there's enough resources. Like if a local model only
> uses less than half the resources, a second one could be run on top."

Replace "one loop per lane" with one dispatcher that starts any ready job (deps done)
whose resource need fits:

1. **Each job declares its need**, derived from the driver and tags, so nobody has
   to type it:
   - sonnet/opus: none
   - igpu: the iGPU slot
   - local: one brain slot
   - `needs-brain`: the whole 4090
   - a model that is not the brain: N GB of VRAM (from `cap-measurements.json`)
2. **The dispatcher asks `resourced` for a lease** (`POST /lease`; it already keeps
   the VRAM ledger and grants, queues or denies). It starts the round when the lease
   is granted and releases it when the round ends. Workers are counted per resource,
   not per process.
3. **Brain slots are the local unit.** Today the engine runs `--parallel 2` over one
   unified 131k KV cache, with slot 1 reserved for chat. Two Claude Code rounds
   with ~50k-token prompts each will evict each other's cache. Whether a second
   local round is a win depends on ELR's measurements:
   - M0.1 (slots share context)
   - M0.2 (cache behaviour)
   - Gate A (two jobs share one slot around a slow command)

   Concretely: once Gate B passes, local jobs move to `driver: loop` and loopd's event
   loop multiplexes them over the brain slots. That is the ELR design, and it is
   where "more than one local job at a time" should come from. A second brain
   *instance* only fits if a smaller model is chosen. The 27B plus KV fills most of
   the 4090, so that needs a VRAM sweep (`resourced` measures it live) before it is
   worth wiring.
4. **Plane off the hot path.**
   - The job store stays the source of truth.
   - Rounds write board updates to a local outbox (`jarvis-board` returns at once),
     and a single syncer drains it to Plane with backoff on 429.
   - Plane edits flow back through the bridge's webhooks as before.

   ELR M9.2 ("Plane as an event-synced UI") is this item — resolved:
   ELR M9.2 shipped: outward syncer (`plane-sync` on `plane.sync`),
   inward events (planetask → `plane.inbound`, applied by loopd), echo
   guard, plan pipeline Plane-free. The outbox leg shipped earlier as
   ELR-69 (2026-11-30): `internal/boardoutbox`, drained by plane-bridge.

## Rules for card writers

- A cloud card that measures or drives the brain gets the `needs-brain` tag. The
  decompose prompt should add it whenever a card says "when the queue is empty",
  "the brain to itself" or "open a maintenance window".
- Do not encode "needs the brain" as `depends_on`. Use the tag, so unrelated cards
  are not serialized behind a benchmark.

## Live check — parallel cloud lane (pq-5, 2026-12-13)

Run on the box after Nathan approved turning the lane on (Discord).
Setup: `AGENT_LANES=split` added to `agent.env`, `agent-run-restart` armed
(deferred until the round that ran this check ended), `agent-cloud` restarted.
Jobs: `pqtesta-1`, `pqtesta-2` (group `pqtesta`), `pqtestb-3`, `pqtestb-4`
(group `pqtestb`) on sonnet, each `sleep 150`; plus `pqtest-local`. All were
skipped/finished afterwards.

| Check | Result |
|---|---|
| 3 cloud rounds at once, separate worktrees | PASS. Workers 1–3 each ran in `~/ai-agent-build-cloud-<n>`; three rounds were running at 15:51–15:52. |
| No job claimed twice | PASS for claims. Workers 2 and 3 both picked `pqtesta-2` at 15:51:04; the loser got exit 2 ("taken by another worker; re-picking") and took `pqtestb-3`. Each job finished once. |
| Groups alternate | PARTIAL. `pqtesta-1` ran first, then `pqtesta-2` and `pqtestb-3` together, then `pqtestb-4`. Group a was allowed two at once by `per_epic_parallel=2`, so this does not show strict alternation; the picks were made at the same instant, before either claim landed. |
| Local round beside the cloud rounds | NOT VERIFIED LIVE. The only local-lane consumer, `agent-run`, was busy running this very job, so `pqtest-local` stayed ready until the cloud jobs were done. Re-check once `agent-run` is split and idle: queue one local job and 3 cloud jobs together. |
| Queue page / `GET /api/queue/plan` | PASS after redeploy. The dashboard image predated pq-3 (`/api/queue/plan` was 404). After `docker compose build dashboard && up -d dashboard` it returned `running` (4, with lane/worker/group), `runnable` (in picker order) and `waiting`. `waiting` was 0 although the store holds 86 dep-blocked jobs — look into this. |

Problems found (not fixed in this card):

1. **Nothing was deployed after pq-1..3 merged.** `/usr/local/bin/agent-cloud`
   was still the single-worker script and the dashboard was the old image.
   Both were redeployed from main for this check.
2. **Startup fetch race.** All workers start together and run `git fetch` into
   the one shared repo; workers 2 and 3 failed with "incorrect old value
   provided" and idled 60 s before retrying. Harmless but slow; a lock around
   the fetch (or staggering starts) would remove it.
3. **Restarting `agent-cloud` mid-round orphans the claude child.** The old
   loop was killed but its `claude` kept running `pqtesta-1`, and the new worker
   1 claimed the same job again (it was `running`). Restart only when no
   cloud round runs (`jarvis-jobs workers` shows them).
4. `AGENT_LANES=split` stays on in `agent.env`; `agent-run` picks it up when
   the deferred restart fires.

## Step 4 (card pgq-18): lanes are pools, and the pick waits on a doorbell

Before pgq-18 a lane was a filter on the driver (`-lane local|cloud`) and both
loops polled: `agent-run` ran `jarvis-jobs next`, and when the queue was empty
slept 60 s before asking again — so a job queued at 12:00:01 could sit for a
minute. jobsd (pgq-17) already published a dispatch hint when a job became
ready; nobody consumed it.

### Lanes → pools

A lane is now a set of **pools** (`internal/agentjob.PoolFor`):

| lane | pools served |
|---|---|
| `""` (unset) | `brain`, `igpu`, `cloud` |
| `local` | `brain`, `igpu` |
| `cloud` | `cloud` |

`jarvis-jobs next` never offers a job whose pool is outside the lane's set, so
a job tagged for a pool this box does not serve (a test pool, a driver's
hardware) is left ready rather than handed to a worker that cannot run it.
`-pool p1,p2` overrides the lane entirely — that is how a pgq test node takes
its own jobs.

### `next -wait D`

1. Drain first: a job already ready is picked and printed at once, exactly as
   before (the broker is never touched on this path).
2. Otherwise, on one AMQP channel with prefetch 1, consume
   `dispatch.<pool>.any` and `dispatch.<pool>.<node>` for every pool in the set
   (`<node>` is `$JARVIS_NODE`, `box` by default).
3. The first delivery is acked immediately, all consumers are cancelled and
   the picker runs again — a hint is a nudge, not the work. The truth is the
   jobs table, so a picker that woke for a job another worker already claimed
   simply keeps waiting.
4. Repeat until `D` has passed, then exit 1 (the caller's "no job" branch).

The broker is an optimisation, never a dependency. If it is unreachable the
wait prints one line to stderr —

    dispatch: broker unavailable (<redacted error>), polling every 30s

— and then picks every `min(30s, remaining)`. Credentials in the URL are
redacted (`infra.Redact`); a test asserts the password never reaches stderr.
The URL is `infra.RabbitURL()` when it resolves, else the `internal/queue`
default (`amqp://jarvis:…@localhost:5672`).

Because the hint queues are shared, one wake reaches whichever worker is
consuming at that moment; the others keep polling. That is the intended
behaviour — the doorbell removes the idle latency, not the correctness of the
pick.

### Worker rows and `jarvis-jobs nodes`

Every `next` upserts a row in the workers table (`<store>/workers/`, mirrored
to Postgres in `dual`/`db` mode). The id is `$JARVIS_WORKER_ID` when a launcher
named it, else `<node>/<lane|all>/<n>` with `n` from `-worker` (default 1).
Idle workers show too — the row's age is how you tell "the lane is alive but
has nothing" from "the lane died".

    jarvis-jobs nodes
    WORKER                     NODE       POOL               JOB                          LAST SEEN VERSION
    box/all/1                  box        brain,igpu,cloud   -                            3s         1a2b3c4d5e6f

### `db default-affinity box|any`

`jarvis-jobs db default-affinity` prints the setting; with an argument it sets
it (`box` or `any`, nothing else) and recomputes the `affinity` of every ready
or waiting job that carries neither the `anywhere` tag nor a `node:` pin. In
files mode the affinity is derived from the setting on the next write.

### Live paths

- `agent-run` (full auto only): reads the flag **before** the pick, then
  `jarvis-jobs next "${lane_args[@]}" -wait "${AGENT_RUN_WAIT:-60}s"`; the
  post-poll `sleep 60` is gone — the wait was that. The supervised path still
  does an instant plain `next`.
- `agent-cloud`: `jarvis-jobs next -lane cloud -worker "$n" -wait
  "${AGENT_CLOUD_POLL:-30}s"`, so a cloud worker starts its round the moment a
  job is queued instead of up to 30 s later.
