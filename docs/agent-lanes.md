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
    `cloud_workers` workers (default 3, range 1..6, `jarvis-jobs workers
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
