# Agent lanes: running work in parallel

Audit 2026-11-30 (owner: "a lot of jobs running on Sonnet lately ... why
isn't the local brain also working on something else at the same time?").

## Lane/pool table (written here once)

The lane/pool mapping the dispatchers rely on — implemented in
`cmd/jarvis-jobs/lanes.go`, restated in specs/jarvis-jobs.md,
specs/agent-run.md and specs/agent-cloud.md. A **lane** is what a loop
asks for (`jarvis-jobs next -lane …`); a **pool** is what a job needs,
derived from its driver and tags.

| Lane (`-lane`) | Pools it can serve | Affinity | Who runs it |
|---|---|---|---|
| `""` (unset) | brain, igpu, cloud | any | agent-run (whole queue; agent-cloud idles) |
| `local` | brain, igpu | box | agent-run under `AGENT_LANES=split` + its sidecars |
| `cloud` | cloud | any | agent-cloud workers |

**Doorbell flow** (card agent-run-doorbells): loops block on
`jarvis-jobs next -wait` — drain the ready set, then park on
`dispatch.<pool>.<affinity>` (the union of `any`, the lane's default
affinity, and this node's id). The jobsd relay rings the pool's queue
when a job becomes ready; the wake is a hint to re-check, never the work
itself. A 30 s fallback poll runs inside `next`, so a dead broker degrades
to polling. The round records its lane (`run -lane`) and worker index
(`run -worker`) on the job state, so `jarvis-jobs list running` names the
lane each round serves.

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

## Live check — jobs-DB dispatch (pgq-20, 2026-12-15)

Run against the live `jarvis` Postgres with the pgq stack built from the
pgq-18 branch tip (`dbd0381`, cards pgq-9…pgq-18; pgq-19 loopd not in it),
backend mode `db` set only for the check (`~/.local/share/jarvis/settings/
jobs_backend.json`; the deployed main `jarvis-jobs` does not read it, so the
live stack stayed in files mode throughout). Test pool `pgqtest`
(`-driver pgqtest`), standalone `jobsd` on :9113, jobs `pgq-live-1`/`pgq-live-2`,
both skipped afterwards. No round ran, no paid model was called.

| Check | Result |
|---|---|
| 1. Doorbell latency | **FAIL as shipped; PASS once the missing queue is declared by hand.** Waiter (`next -pool pgqtest -wait 120s`) never printed: it 404'd on `dispatch.pgqtest.any` and then never polled (finding 1+2). After manually declaring that queue and binding `pgqtest.#`: ingest 15:13:47.038 → waiter printed `pgq-live-2` 15:13:47.073 — **~34 ms** (< 2 s), ledger `ingested` → `dispatched` (+33 ms, jobsd relay), clean stderr. |
| 2. Lease expiry | **PASS.** `db claim-as box/pgqtest/1 pgq-live-1` (lease 180 s); jobsd's reaper returned it to ready 14 s after expiry (lease_until 15:11:56 → `lease_expired` 15:12:10), ledger shows `lease_expired` then `dispatched` (reason `lease_expired`, plus a `slot_freed` doorbell). |
| 3. Broker down | **FAIL.** stderr was right (`dispatch: broker unavailable (… 403 …), polling every 30s`), but after `requeue` at 07:12:28 the job was never printed: exit 1 at the 60 s deadline. The error path sleeps and re-waits instead of polling the table (finding 2). |
| 4. Real traffic (ready→claimed median) | **NOT VERIFIED.** The live stack is in files mode and pgq-16 (Postgres becomes the truth) has no PR — there is no day of db-mode traffic to measure. Re-run this check after pgq-16. |

Findings (all in unmerged PRs; nothing fixed here):

1. **`dispatch.<pool>.any` is never declared.** jobsd (pgq-17, #627) declares a
   queue only for a routing key that appears in `job_outbox`, and those keys are
   `<pool>.<affinity>` (e.g. `pgqtest.box`). Workers (pgq-18, #632) consume
   `dispatch.<pool>.any` **and** `dispatch.<pool>.<node>`. `WaitDoorbell`
   (`internal/queue/dispatch.go`) aborts the whole wait on the first 404, so one
   missing queue blinds the picker even when the hint it needs is sitting in
   `dispatch.pgqtest.box` (observed: messages queued, never consumed).
2. **The broker-down fallback does not poll.** `cmd/jarvis-jobs/wait.go` warns
   once, sleeps 30 s, and `continue`s back to `Wait` — `pick()` is never called
   on the error path, contradicting the file's own comment and this doc's
   "a dead RabbitMQ costs latency, not work". During any broker outage no ready
   job is ever dispatched (test 3 above).
3. **Migration gap:** `jarvis_app`/`jarvis_worker` had no SELECT on
   `schema_migrations`, so jobsd died at start with
   `permission denied for table schema_migrations` even though it only reads the
   schema version. Fixed on the live DB by the owner
   (`GRANT SELECT ON schema_migrations TO jarvis_app, jarvis_worker`); the
   migration should carry the grant so pgq-16 does not hit it.
4. Minor: jobsd declares queues lazily (first relay for a key), so a waiter
   started before the first job ever 404s once — with finding 2 fixed that is
   just the documented one-line stderr message, but declaring `.any` at jobsd
   startup would remove the race.

Cleanup: both jobs skipped, mode file removed (back to files default), jobsd
stopped, `dispatch.pgqtest.*` queues deleted. The `pgq-live-*` ledger rows stay
in the DB (purge is pgq-21, unmerged).

## Live check — doorbell latency gate (live-dispatch-latency-gate, 2026-12-15)

Gate for the dispatch path, run on the `pgqtest` pool only — no production
pool, no round, no paid inference. Stack: `cmd/jobsd` + `next -wait` don't
exist on main, so the stack was built from the pgq lineage tip `36d457a`
(cards pgq-9…pgq-21; carries #643's fixes: the broker-down path polls the
table and calls `pick()`, and a missing `dispatch.<pool>.<node>` queue is
skipped, not fatal) — a branch-tip build, same precedent as pgq-20 above.
Isolation: scratch `JARVIS_DATA_DIR=/tmp/pgq-gate-t61/data` (the real file
store was never touched), backend `db` via env only, explicit `JARVIS_PG_DSN`
/ `RABBITMQ_URL`, standalone jobsd on :9113 (`/metrics` served
`jobsd_outbox_pending`). Jobs tagged `anywhere` so affinity is `any` and
jobsd's relay declares exactly the queue the waiter consumes
(`dispatch.pgqtest.any`); the waiter's `dispatch.pgqtest.HomeAI` subscription
404s silently, as designed.

Method: 20 iterations. Per iteration a waiter (`jarvis-jobs next -pool
pgqtest -wait 60s`) is started and given 1.2 s to subscribe, then t0 is
taken just before `jarvis-jobs add -driver pgqtest -tags anywhere` (the
store write → `job_outbox` → relay → notify), and t1 is the instant the
waiter's stdout line is read; it must print the id just added. Latency =
t1 − t0. Percentiles by linear interpolation.

| Measure | Result (n=20) |
|---|---|
| min | **32.1 ms** |
| p50 (median) | **38.9 ms** |
| p95 | **42.6 ms** |
| max | **45.4 ms** |
| mean | 38.1 ms |

All 20 wakeups came through the doorbell (no poll fallback), every waiter
exited 0 with clean stderr. The pgq-20 single measurement (~34 ms, needed a
hand-declared queue) is confirmed and generalised: **dispatch-to-waiter is
~30–45 ms end to end** when the broker is up.

Broker-down fallback: with the waiter subscribed, `docker stop
jarvis-rabbitmq`; the waiter warned once —
`dispatch: broker unavailable (queue: dispatch link closed for
dispatch.pgqtest.any: Exception (320) Reason: "CONNECTION_FORCED …
'shutdown'"), polling every 30s` — then added `pgq-fallback-1` was picked up
by the table poll in **28.5 s** (exit 0). The warning carries no credentials
(no password, no `amqp://` URL in stderr — the error text quotes neither, and
`infra.Redact` masks any URL that appears). Broker restored
(`docker start`), verified via the mgmt API (`whoami` → jarvis, admin) and
port 5672, and a post-restore doorbell job was dispatched normally.

Cleanup: all 25 `pgq-*` jobs **purged** (`purge -force`, built from open PR
#686 — purge is t53/pgq-21, not on main yet; it deleted each job's
`jobs`/`job_files`/`job_runs`/`job_outbox` rows and appended a `purged`
tombstone), `dispatch.pgqtest.*` queues deleted, jobsd stopped by PID, build
worktree removed. `jarvis-jobs list running` is byte-identical before and
after (this gate job is the only running job), and the real file store holds
no `pgq-` entries. Nothing on brain, igpu or cloud was touched.

Findings: none new — the two pgq-20 dispatch bugs (#643) are confirmed
fixed on this stack (fallback picked the job up; the missing node queue did
not blind the waiter), and doorbell latency is stable well under a second
with the broker up. The pgq-20 note "ledger rows stay in the DB (purge
unmerged)" is now moot: purge exists in #686 and removed these rows.
