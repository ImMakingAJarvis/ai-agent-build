---
id: jarvis-jobs
name: Agent job store + jarvis-jobs CLI
summary: The file-based job queue agent-run pulls from — add, next, run, yield, wake, finish, requeue, modes.
group: agent
kind: cli
status: active
binaries: [cmd/jarvis-jobs, cmd/jarvis-migrate, scripts/jarvis-notes]
ports: ["— (files under ~/.local/share/jarvis)"]
docs: [docs/agent-jobs.md, docs/event-driven.md, docs/agent-notes.md]
depends_on:
  - to: redis
    why: "NoBrakes flags (automode, fullauto, keepgoing, running marker)"
  - to: rabbitmq
    why: "capability catalog and mailbox peek for the round prompt"
  - to: memory
    why: "jarvis-notes pushes notes into the vector graph"
  - to: resourced
    why: "build-slot leases (device brain-slot) gate local rounds — card lw-4"
---

## Purpose

`internal/agentjob` is the agent's job queue: one directory per job with
`job.json` (spec) and `state.json` (status). `jarvis-jobs` is its CLI and
the round runner: it builds the round prompt and runs the driver. Run
order is owner first, then epic (mu-8 × plan pq-2): within a band
(fix → build → background, re-orderable) the picker serves the owner
whose turn it is (least recently served), then inside that owner's work
the epic group by effective priority (job priority + the owner's
per-user bump) and least-recently-served; it keeps at most
`per_epic_parallel` (default 2) of an epic's jobs in flight, and within a
group runs priority → age. Jobs skipped for a down resource back off
(`not_before`, 5m doubling to 30m). Photo-tagged jobs run as code
(`jarvis-photo`), not as a model round. `next` holds think-tagged jobs while any job is stalled in
`waiting` past its wake deadline (`Store.StalledWaiting`) — the loop
idles and the stall is surfaced instead of burning hours on idle filler
while real work sits parked (chat-1795918219-4739). `jarvis-notes` keeps the done/system/asked notes and pushes them
into memory.

## Interfaces

- `jarvis-jobs add|show|list|next|run|finish|requeue|skip|edit|message|tag`
- `jarvis-jobs version` — the build version (`-X main.version`, else
  `dev`) and the current backend mode (card jobs-show-list-json).
- Machine-readable contract: `show -json <id>` prints one JSON object,
  `list -json [status] [-owner ID]` prints a JSON array of the same
  shape. Keys, fixed: `id, spec, state, status, priority, pool,
  affinity, not_before, created_at, updated_at` (mirrors the jobs
  table's row shape); the list view is lite — its `spec` never carries
  `instructions`. An unknown id under `show -json` prints one line to
  stderr and exits 1; an empty list prints `[]`, never nothing.
- `jarvis-jobs db mode [files|dual|db|dbonly]` — print (with the source:
  `$JARVIS_JOBS_BACKEND`, the settings file, or the default) or switch
  the job store's backend mode. All four modes are accepted now that the
  read path exists (internal/agentjob/dbbackend.go); the switch writes
  `<dataDir>/settings/jobs_backend.json` and warns when the env override
  would mask it.
- `jarvis-jobs db replay` — apply the spool directory's pending writes
  (card jobs-spool-cmd), oldest first, each file deleted only after its
  transaction committed; prints `replayed: N`. A dead database surfaces
  through the unreachable-postgres line below (exit 1); an apply failure
  keeps the files for the next attempt. `next` replays the spool before
  it starts serving, so a round that finished during an outage lands in
  the database before the next claim (best-effort there: in files/dual
  mode a replay failure is a stderr note, never a refusal to serve).
- `jarvis-jobs db status` — the backend mode plus the spool line: how
  many writes are waiting in
  `~/.local/state/jarvis/jobdb-spool/` (`$JARVIS_SPOOL_DIR` overrides)
  and the age of the oldest, plus any quarantined `*.bad` files. It
  never touches the database — during an outage it is the command an
  operator reaches for.
- `jarvis-jobs db default-affinity <lane>` — the affinity key a lane
  maps to (`""`→`any`, `local`→`box`, `cloud`→`any`), printed as
  `<lane>\t<affinity>`. It is the affinity half of the doorbell routing
  key `<pool>.<affinity>` that a worker on the lane binds beside `any`
  and its own node (see the lane table under Failure modes). It reads
  `cmd/jarvis-jobs/lanes.go` and nothing else — no store, no database —
  so it answers the same way in every backend mode; an unknown lane is
  exit 1.
- `jarvis-jobs nodes` — the worker fleet, from the job database's
  `workers` table: `WORKER NODE POOL LAST SEEN JOB`, oldest check-in
  first, `last_seen` in the viewer's local time (RFC3339). `no workers
  registered` when the table is empty. It reads through the store's pool
  like `db replay`, so in files mode (no pool) or against a dead database
  it fails rather than printing an empty fleet.
- Postgres unreachable: any subcommand that opens a jobdb pool prints
  `jobdb: cannot reach postgres at <host:port>` (a
  `jobdb.UnreachableError`) to stderr and exits 1 — it never falls back
  to an empty list. This is a contract, not a nicety: every error path
  in `cmd/jarvis-jobs` routes through `failErr`, so a connection error
  is never reported as an empty result a script reads as "no jobs".
- Every job has an `owner` (mu-3, docs/multi-user.md): `add -owner ID`
  sets it (default `$JARVIS_USER`, else `nathan`); `list [-owner ID]
  [status]` filters by owner and prints OWNER as the row's third field
  (status, id, owner, title, PR URL — scripts that read only the first
  two fields are unaffected). Jobs written before the field existed read
  as owner `nathan` (lazy fallback in `Store.Get`, no data migration);
  callers that pass no owner (voice, chat, plan upload, plane-bridge)
  read as `nathan` until mu-5 gives chat per-user bots.
- `next -lane local|cloud`, `run -lane cloud`: split dispatch lanes
  (docs/agent-lanes.md); a lane has its own NoBrakes marker
  (`nobrakes:running:<lane>`) and signal dir; tag `needs-brain` keeps a
  cloud bench/gate exclusive with local rounds (`brain-hold` marker).
- `next -wait [-lane …]` — block until a job is offerable, then print it
  and exit 0 (card jobs-lanes-and-next-wait). It **drains the store
  first** — every job ready right now is handed out before it subscribes,
  and the whole ready set is re-scanned after every wake, so a doorbell
  published and lost while this worker was busy can never strand a job —
  then subscribes to the lane's doorbells (`dispatch.<pool>.any` and
  `dispatch.<pool>.<node>` for each pool the lane serves, via
  `queue.WaitDoorbell`) and re-scans on each one. Like plain `next` it
  does **not** claim: the claim belongs to `jarvis-jobs run <id>`, and
  `Store.Claim` refuses a job that is not ready, so a CLI that claimed on
  its way out would break the run that follows it. With the broker down it
  is not a failed round: it logs `doorbells unavailable (…) — polling
  every 30s` once per streak — through `errq.Redact`, which takes the
  password out of the DSN a dial error carries — and serves the queue on
  the 30 s timer.
- The lane→pool table (`cmd/jarvis-jobs/lanes.go`) is the whole of a
  lane's reach: `""`→{brain, igpu, cloud}, `local`→{brain, igpu},
  `cloud`→{cloud}. A pool outside it — a test pool such as `pgqtest` —
  is never offered to a lane worker, so it cannot wake agent-run and take
  a job off the real queue.
- `jarvis-jobs workers --lane cloud [N]`: read/set the `cloud_workers`
  setting (default 1, 1..6) — how many parallel loops agent-cloud runs
  (card pq-1). `run -worker <n>` records the worker index in the job
  state (`lane` + `worker`); a round excludes the job twice over — an atomic
  claim under the per-job store lock, plus a flock on `<job>/round.lock`
  held for the whole round (`Store.ClaimHeld`), so two cloud workers never
  run the same job even if the job's status is reset underneath them.
  When a round ends and its job reads `ready`, the job stays queued only
  if this round's own restart signal fired, the round requeued its own job
  (`JARVIS_JOB_ID` = the id; `<job>/self-requeue` marker), or it yielded
  and was woken during the round. Any other mid-round reset is settled
  (done/failed), never re-run. `requeue` refuses a job whose round lock is
  held, except from that job's own round.
- `jarvis-jobs workers --lane local [N]`: read/set the `local_workers`
  setting (default 1, clamped 1..build slots) — how many local rounds
  agent-run runs at once (card lw-4). `next -lane local` hands a job
  out only when fewer than `local_workers` local rounds run and a
  build-slot lease is free (resourced device `brain-slot`); a denial
  ("all build slots are leased") leaves the job ready. `run -lane local
  -worker <n>` is the sidecar's round; `list running` shows each
  round's `[slot N, M round(s) at start]`.
- `jarvis-jobs plan-deliver --job <plan job id> --tasks tasks.json`
  [--registry config/models.yaml] [--prompts prompts] [--keep-executor]
  [--dry-run] — files a finished plan's TaskList JSON into the store with
  the same `planworker.Deliverer` cmd/worker uses, for the plan jobs the
  worker does not serve (a local-driver plan, or cards filed by hand from
  a plan document). It reads the plan job's instructions back out of the
  store (epic record, board, trigger), validates the list against
  `prompts/task.schema.json`, ingests one job per task as
  `<plan job id>-t<n>` (deps mapped to sibling job ids, the task's
  executor, its acceptance check, the epic record as parent and root),
  then publishes one `task.submitted` loop event per task — which
  `internal/planesync` mirrors into the board. It writes to Plane directly
  never (pf-5). `--keep-executor` keeps each card's `executor_model` as
  written; without it the default `ExecutorPolicy` overrides it the way
  the worker does. `--dry-run` validates and prints the jobs it would
  file, touching neither the store nor the queue. Ingest is idempotent by
  job id, so a retry re-files the same jobs.
- `jarvis-jobs yield|waiting|wake|mark-running` (park on a result)
- `jarvis-jobs automode|fullauto|keepgoing|nightly|audit|running|order|photo-ready|restart`
- `jarvis-jobs stop|pause|restart <id>` — a job the runtime loop claims
  (driver `loop`, status claimed or running) is signalled through
  loopd's `POST /v1/tasks/<id>/cancel` with `{"then": stop|pause|restart}`
  (card ELR-114): a loopd that cannot be reached is an error (exit 1),
  not a silent store write. Any other job takes the old store path (the
  stop-signal file + poll, `Store.Pause`, the agent-run-restart helper).
- Statuses: ready, claimed, running, waiting, parked, done, failed, skipped.
- `jarvis-migrate` — one-time TASKS.md → queue migration.

## Configuration

- `JARVIS_DATA_DIR` (default `~/.local/share/jarvis`), `JARVIS_CONF`,
  `JARVIS_REDIS`, `RABBITMQ_URL`.
- `JARVIS_USERS_FILE` and `SETTINGS_FILE` (mu-8) — the users store and
  the settings document the fair-order lookup reads; defaults
  `<data dir>/users.json` and `<data dir>/settings.json`. A load failure
  of either never fails `List`: the order falls back to a uniform bump of
  0 (the pre-mu-8 order).
- `JARVIS_USER` — the identity this CLI runs as (mu-3); the owner a job
  added without `-owner` gets. Empty/unset: owner is `nathan`.
- `LOOPD_URL` (default `http://127.0.0.1:9110`), `LOOPD_TOKEN_FILE` —
  the stop/pause/restart signal for a claimed or running loop job goes
  to loopd's cancel endpoint, with the bearer token read from that file
  when set (card ELR-114).
- Round env it sets: `JARVIS_JOB_ID`, `JARVIS_REPLY_QUEUE`, `JARVIS_MODEL`,
  `JARVIS_USER` (the job's owner, resolved — mu-5; `jarvis-discord` in the
  round routes through that user's own bot), plus the driver's own env
  (must not be dropped — PR #191). For the `igpu`
  driver specifically: `ENGINE_URL` (the iGPU, :11435),
  `LOCAL_MODEL=jarvis-igpu`, `LOCAL_CONTEXT_TOKENS=32768`,
  `CLAUDE_CODE_MAX_OUTPUT_TOKENS=16384`, and
  `CLAUDE_CODE_DISABLE_CLAUDE_MDS=1` — the last skips the repo + global
  CLAUDE.md files (~13K tokens) so the slim round fits the 3B's 32K window
  (run.go `defaultCommand`; fixes the iGPU "Prompt is too long" stall, job
  `chat-1795017563-20e9`).

- Plan worker runs are never picked by the agent lanes
  (`agentjob.PlanWorkerOwned`): jobs tagged `plan-worker` (dashboard plan
  uploads) or whose instructions are a planworker.Job JSON with a
  `plan_epic`/`replan_epic` trigger. jarvis-worker runs them off the plan
  queue; `next` skips them so a plan is never run twice. The task jobs
  the planner files from them are picked normally.

## Data

- `~/.local/share/jarvis/jobs/<id>/` — job.json (includes `owner`,
  mu-3; absent on pre-mu-3 jobs, read as `nathan`, persisted by the
  first mutation), state.json,
  transcript.txt, continuation.md/json, results.json, wake.json.
- `band_order.json`, photo sidecars under `photos/`, inbox under `inbox/`.
- `settings/<name>.json` — runtime settings (card pq-1): `cloud_workers`
  (1..6, default 1) is the parallel-loop count for the cloud lane;
  `local_workers` (card lw-4, default 1, clamped 1..build slots) is the
  concurrent local-round count.
- Per-round slot record on the job state (card lw-4): `brain_lease`
  (the resourced lease id), `slot` (the build slot number),
  `rounds_at_start` (concurrent local rounds when the round started,
  for lw-5's panel).
- `settings/served.json` — last claim time per epic group (the
  round-robin clock, written by `Claim`/`ClaimLoop`; missing = every
  group never served). `settings/per_epic_parallel.json` — the per-group
  parallel cap (default 2; a missing or invalid file answers the
  default). Both are store-owned (plan pq-2), separate from the
  dashboard's `<dataDir>/settings.json`.
- `settings/owners_served.json` — last claim time per owner (the owner
  round-robin clock, written by the same claims as `served.json`;
  mu-8 × pq-2).
- `settings.json` (the dashboard's settings document, mu-8) — a `users`
  map: per-user overrides `users.<id>.priority` (int) and
  `users.<id>.can_preempt_gpu` (bool), edited from the dashboard's
  /settings page (specs/dashboard.md). Override ids need not exist in
  users.json — the two stores are independent.
- `errq/<fix id>.json` — the error queue's record per fix job
  (fingerprint, every source that reported it, sources still waiting).

## Deploy

    go build -o /tmp/jarvis-jobs ./cmd/jarvis-jobs && sudo install -m 755 /tmp/jarvis-jobs /usr/local/bin/jarvis-jobs

Build from an up-to-date `origin/main` checkout only. agent-run calls it
from PATH every round, so the next round uses the new binary.

## Verify live

    jarvis-jobs list | head
    jarvis-jobs next          # what runs next, in grouped order
    jarvis-jobs show <id>
    jarvis-jobs version       # build version + backend mode
    jarvis-jobs list -json | head -c 300   # the machine contract parses
    cat ~/.local/share/jarvis/settings/served.json   # round-robin clock per epic
    jarvis-jobs db default-affinity local  # -> local<TAB>box
    jarvis-jobs nodes                      # fleet, or "no workers registered"

`next -wait` on a live broker: queue nothing, start `jarvis-jobs next
-wait` in one shell, add a job in another — it prints the id within a
second (the doorbell path). With the broker stopped it prints the same
job after at most 30 s (the poll path) and its notice carries
`[REDACTED]`, never the DSN.

Error queue live check (throwaway failing job, fix, resume, deadline,
transient retry): the runbook in `docs/error-queue.md`.

## Dependency sweep

A ready job whose dependency is terminally broken — `failed`, `skipped`,
missing from the store, or itself parked by this sweep (`dep-blocked`) —
is parked with `state.json` `dep_block: "<dep>:<reason>"` and summary
`dep-blocked: <dep> is <reason>`, instead of sitting `ready` forever and
invisible to `next` (the silent plan-to-task deadlock). The sweep runs on
every `next` / `photo-ready` poll and every status change (`SetStatus`),
to a fixpoint, so a whole chain behind a failed head parks at every link.
Re-queueing or finishing the blocker returns its dependents to `ready`
(`dep_block` cleared). Jobs parked for another reason (nightly, manual
stop — no `dep_block`) are never touched; their dependents simply wait
for them as for any unmet dep. `list` appends `[dep-blocked: <dep>:<reason>]`
to such parked jobs and counts them in the trailing totals line.

## Loop jobs (driver loop)

`next` never returns a job whose spec driver is `loop` (card ELR-112,
M4.4b): `NextExcluding` skips them and they stay `ready` for the
event-loop runtime, which picks its own jobs through `Store.NextLoop`
(specs/loopd.md). A loop job claimed by a live loopd is neither returned
nor requeued by a `next` poll.

## Runtime hold (local driver)

While loopd has runnable tasks (a loop job ready, claimed or running —
waiting ones do not count) it leaves the marker
`<storeDir>/runtime.hold` (or `$JARVIS_RUNTIME_HOLD_FILE`) and holds
`<storeDir>/loop.lock` (card ELR-116, M4.5a). `next` skips
driver-local jobs while that hold is active — marker present AND the
lock still held — printing `skipping <id> — the loop runtime has
unfinished tasks (it stays ready)` to stderr; the job stays `ready`.
A marker left by a crashed loopd holds nothing (the kernel dropped its
flock). Only the local driver is held: sonnet, opus, igpu and
superagent jobs are unaffected (card ELR-117, M4.5b).

## Error queue (internal/errq, card eq-1)

A library over this store; no process of its own yet (the callers that
file reports and run `Resolve`/`Sweep` are later cards). `errq.Submit`
ingests `fix-<source>-<n>` (class fix, driver from the `error_fixer`
setting, tag `error-fix`, `max_minutes` 60) and parks the failed job with
`Store.ParkWaiting` (WaitReason `error-fix:<fix id>`, deadline
`error_wait_minutes`). `Resolve` returns waiters to ready
(`Store.Unpark`) when the fix is done. **Fixer ladder** (2026-12-13):
`local → haiku → sonnet → opus`; `error_fixer` picks the starting rung
(default the local brain). A fix job that fails, is killed at its
60-minute time budget (`Spec.MaxMinutes`, enforced by the runner), or
ends with a line starting `ESCALATE:` hands the problem to the next
rung: a new `fix-<source>-<n>` on that driver carrying the failed
attempt's notes, the waiters moved onto it (`Store.RepointWaiting`, a
fresh `error_wait_minutes` wait). Only a failure on the top rung (opus),
or a billing refusal on a paid rung (`errq.IsBilling`), fails the waiters
with the fixer's note. `Sweep` fails waiters past the deadline. Loop guards: an
`error-fix` job never reports; one fix per source job and fingerprint; a
fingerprint seen again within 1 h attaches to the open fix. Report text
is redacted (Authorization, bearer tokens, key/token/password values).
Owner notices (eq-4): `Submit` sends `jarvis-discord notify` "error in
<job>: <first line> — Local is on it (fix-…), <job> waits up to 2 h" (or
"same error already being fixed" when it attaches); `Resolve`/`Sweep` send
one notice per waiter — resumed, fix failed, or timed out. `Record.Outcomes`
keeps how each waiter ended, for the dashboard `/errors` page. The notice
is the `errq.Notify` func (a no-op under `go test`); a caller in a
container without `jarvis-discord` on PATH loses the DM silently, the
report itself is unaffected.
Settings keys: `error_fixer`, `error_wait_minutes` (5-1440),
`error_queue_enabled` (see specs/dashboard.md). Note: the switchboard
timeout pass also wakes a waiting job at its deadline; `Sweep` must run
before it or the failed job is retried instead of failed.

## Group picking and back-off (plan pq-2)

A job's **group**: the spec's `epic` field; else the id prefix before the
first `-<digit>` (`T2I-3` → `T2I`, `livekit-3` → `livekit`, `pf-2` → `pf` —
the Plane project prefix for Plane-referencing ids); else the job id
itself, so a one-off is its own group. The picker (`NextExcluding`,
`NextLoop`, and the `ListReadyLoop` view) groups the runnable set —
ready, deps done, lane/driver filter, `not_before` passed — skips groups
already running `per_epic_parallel` jobs (claimed or running), and
chooses the group served least recently (`settings/served.json`;
never-served goes first). Across groups the better band wins, then
priority ("urgent fix > build" even when round-robin favours the other
group), then last-served time; within the group, List order (band →
priority → age). A claim stamps the group's clock.

**Back-off**: a job `next` skips because its *resource* is down —
`engine-down:<driver>` (engine health probe failed), `game-hold`, or
`runtime-hold` — gets `not_before` = now + 5m, doubling per skip to a
30m cap, with the reason and step on `state.json`
(`MarkBackoff`). The next `next` poll clears the reasons whose resource
is back (engine `/health` 200, game-hold marker gone, runtime hold
inactive — `ClearBackoffs`), so a recovered engine is picked up at once
instead of after the timer. Brain-hold / needs-brain-busy / think-stall
are *not* back-off reasons: they clear the moment the holder ends and
the poll re-probes, so a timer would only add latency. The back-off
fields live on `state.json` and are cleared by the claim (a run replaces
the whole State) and by any status change that replaces it (`requeue`,
`wake`). An unparseable `not_before` is treated as passed — it never
wedges the queue.

## Fair scheduling (mu-8): owner first, then epic

`Store.List` order (docs/multi-user.md §5): ready pinned jobs first (Pin
ascending), then class band, then **owner round-robin** — within a band
the owner whose most recent *started* job is oldest goes first; a
never-started owner (zero time) sorts before every started one. The
round-robin state is derived, not stored: `last_started` per owner is the
max `state.json` `started_at` over ALL of that owner's jobs, any class or
status, so it survives restarts with no migration. Then **effective
priority** desc — the job's priority plus the owner's bump
(`users.Effective − 50`; a member at the default changes nothing, the
owner at 100 gets +50) — then age, then ID. A bump never crosses the
band: the class rank is decided before any of this. The facts are
recomputed per `List()` call (two tiny JSON files); a load failure falls
back to no overrides and a uniform bump of 0, never an error.

**Picker: owner first, then epic** (Nathan, 2026-12-14, PR #445). The
picker is two-level. Candidate slots are (owner, epic group) pairs; across
them the order is band → **owner turn** (the later of the owner's last
claim, `settings/owners_served.json`, and its last start, oldest first;
never served goes first) → effective priority → epic last-served. So
users take turns first, and inside one user's work pq-2's epic
round-robin and "priority wins across groups" still hold. Round-robin over
epics alone would give a user with five live epics five times the share
of a user with one. `per_epic_parallel` counts an epic's in-flight jobs
across all owners; back-off is unchanged. The same order drives
`ListReadyLoop`.

## Failure modes

- `plan-deliver` on a job that is not a planning job, or whose plan job
  names no `epic_job`, refuses before ingesting anything: the cards would
  have no parent to mirror under. A task whose executor is not an enabled
  executor in the registry rejects the whole list (the Deliverer validates
  every executor before the first ingest), so a bad card does not leave
  half a plan filed — re-run after fixing the list; ingest is idempotent.
- Installed from a feature branch that predated `requeue -driver`; the
  photo window then stranded the brain (2026-11-07).
- `finish <id> 1` marks a job failed — the argument is the exit code, not
  a count (2026-11-06).
- `finish` on a ready job is a no-op; use `skip` or `mark-running` first.
- A job left `ready` after a deferred round is re-picked immediately;
  `yield` with a deadline parks it (2026-11-16).
- A ready job whose dep failed/skipped/vanished was silently stuck: `next`
  skipped it and nothing showed why — the queue looked full of work while
  the loop idled. The dependency sweep (2026-11-20) makes it visible:
  parked + named blocker.
- `stop`/`pause`/`restart` on a claimed or running loop job with loopd
  down exits 1 (loopd unreachable) — it does not fall back to a store
  write the loop would overwrite (card ELR-114).
- A build-slot lease outlives a crashed round (owner gone): the
  dispatcher recovers it on the next poll (`Store.StaleLeases` → release
  via resourced, clear the record). resourced down or no brain-slot
  pool: the cap still applies but the round runs without a lease
  (fail-open — the queue never wedges on the broker).
- A doorbell is a signal, never the work: a publish lost while a worker
  was between drains strands nothing, because `next -wait` re-scans the
  whole ready set before it subscribes and after every wake (2026-12-15,
  card jobs-lanes-and-next-wait). The 30 s poll is the backstop for a
  dead broker, not the primary path — a worker that only polls is up to
  30 s behind every job.
- A lane worker that subscribed to a pool outside its lane's table
  (`pgqtest` and friends) would wake on test traffic and take real jobs.
  The table in `lanes.go` is the only source of a lane's pools, and
  `TestLanesTestPoolNeverOffered` holds that no pool outside it is ever
  offered.

### Database down mid-round (card jobs-spool-cmd)

- The round's last write (the finish-path settle of `job.json`/
  `state.json` plus the ledger event into the database) goes through
  `SettleWrite`: a connection failure is retried with exponential
  backoff for 15 minutes (`spoolRetryWindow`; a failed dial counts as a
  connection failure — pgx v5.13's `ConnectError` carries no
  `SafeToRetry` method, so `classify` also matches `*net.OpError` with
  Op `dial`). When the window closes the full payload is spooled to
  `~/.local/state/jarvis/jobdb-spool/` as one 0600 file per write. The
  round is **not** failed by an outage: the record is safe on disk, the
  event goes to `<dataDir>/jobdb-errors.log`, and in files/dual mode a
  hard database error is logged and swallowed (the handleDBError
  philosophy); only db/dbonly modes surface it.
- A hard error (missing/bad DSN, schema behind, bad data) is never
  spooled — retrying or replaying it would fail the same way forever.
  The pool's sticky-error cache does not stick connection failures:
  every retry re-dials, so a database that comes back inside the window
  is actually reached.
- Recovery is automatic on the read side: `next` replays the spool
  before serving; `jarvis-jobs db replay` is the operator command
  (prints `replayed: N`).

### Spool growth (operator remedy)

- If Postgres stays down, the spool grows by one file per settled round
  (a round that finishes during the outage spools its settle). Watch it
  with `jarvis-jobs db status` (pending count + age of the oldest);
  `jarvis-jobs next` also notes skipped/incomplete replays on stderr.
- Remedy: restore Postgres, then `jarvis-jobs db replay` (or just let
  `next` do it). Replay applies oldest first and deletes each file only
  after a confirmed commit, so order per job is kept and a file is never
  lost to a partial apply. A corrupt (unparseable) file is quarantined
  to `<name>.bad` and replay continues — one bad file must not block the
  rest; `.bad` files are inspected by a human, not retried.

### A connection error is never an empty result

- Rule: no subcommand may return an empty list (or any success-shaped
  output) because of a connection error. Every error path in
  `cmd/jarvis-jobs` routes through `failErr`: a `jobdb.UnreachableError`
  prints exactly `jobdb: cannot reach postgres at <host:port>` to stderr
  and exits 1; anything else exits 2 as before. A script that sees exit
  1 knows the database did not answer; a script that sees `[]` knows the
  queue is really empty.

- **Error queue (eq-3).** `Runner.OnEnd` (set in `runnerFor`) fires when a round settles a job: a Failed job without tag `error-fix` (and not refused for money — the API spend cap or an empty credit balance, `errq.IsBilling`, files no fix job) is reported to `internal/errq` (source `agent-round`, redacted transcript tail) and parked `waiting` on the fix; a job tagged `error-fix` that ended (done, failed or skipped) calls `errq.Resolve`. `jarvis-jobs finish` has no transcript, so its tail is empty.
