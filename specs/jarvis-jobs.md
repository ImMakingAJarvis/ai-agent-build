---
id: jarvis-jobs
name: Agent job store + jarvis-jobs CLI
summary: The file-based job queue agent-run pulls from — add, next, run, yield, wake, finish, requeue, modes.
group: agent
kind: cli
status: active
binaries: [cmd/jarvis-jobs, cmd/jarvis-migrate, scripts/jarvis-notes, scripts/test-pg]
ports: ["— (files under ~/.local/share/jarvis)"]
docs: [docs/agent-jobs.md, docs/event-driven.md, docs/agent-notes.md, docs/jobs-mcp.md]
depends_on:
  - to: redis
    why: "NoBrakes flags (automode, fullauto, keepgoing, running marker)"
  - to: rabbitmq
    why: "capability catalog and mailbox peek for the round prompt"
  - to: memory
    why: "jarvis-notes pushes notes into the vector graph"
  - to: resourced
    why: "build-slot leases (device brain-slot) gate local rounds — card lw-4"
  - to: postgres
    why: "`jarvis-jobs db migrate|status|mode|backfill|verify|export` and the job store's SQL seam + dual write + db-mode read path (internal/jobdb, internal/agentjob backend, pgq-6/pgq-9/pgq-10/pgq-13)"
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

This CLI is the **runner's own interface and the box-local fallback**; it is
not how work gets scheduled. Queueing and changing jobs goes through the
dashboard's jobs MCP (`POST /mcp` — `job_add`, `job_requeue`, `job_skip`,
`job_hold`, `job_release`, `job_stop`, `job_message`, `plan_upload`,
`board_comment`; docs/jobs-mcp.md, specs/dashboard.md), which is what
Nathan's rule of 2026-12-17 names: nobody schedules a job by putting
something in the jobs directory. The store's `job.json` / `state.json` are
the worker's ingest target and the runner's record, never a hand-edited
scheduling surface. The CLI stays the path for the fields the MCP does not
carry yet (`add -effort`, `-tags`, `-prompt`, `-followup`, `-kanban-task`,
`-owner`, `-source`; no tool rewrites `instructions`) and for the commands
only the box runs (`next`, `run`, `finish`, `yield`, `wake`, `photo-ready`,
the NoBrakes switches, `restart`, `mcp-token`).

- `jarvis-jobs add|show|list|next|run|finish|requeue|skip|edit|message|tag`
- `jarvis-jobs skip <id> [reason...]` closes a job the round is not going
  to do: status `skipped`, the reason in the state's `summary` (so
  `show` and the queue site say why), `finished_at` stamped, and any wait
  or dep-block cleared. `skipped` is terminal and files no error-fix job
  (only `failed` does) — the sanctioned way to close a duplicate of work
  that already exists (`skip <id> "duplicate of PR #623"`). Skipping a
  job parks the jobs that depend on it (`DepBlocker`), as a failure does.
- `jarvis-jobs driver <id>` — the routing resolver's CLI
  (`internal/agentjob.ResolveDriver`): prints `<driver>\t<reason>\t
  <spec-driver>` and exits non-zero printing nothing when the job's spec
  driver is unknown or the store cannot be read. `agent-run` and
  `agent-cloud` dispatch on its answer and record it; neither falls back
  to the last round's driver (imp-20261214-adb1d2).
- `run -driver-spec <d> -driver-reason <r>` — records the routing in
  `state.json` (`driver_spec`, `driver_ran`, `driver_reason`). A round
  whose `driver_ran` differs from `driver_spec` must carry a reason from
  the closed set (`internal/agentjob.DivergenceReasons`: no-cloud-flag,
  supervised-answer, owner-override, photo, engine-down,
  last-round-driver); `run` exits non-zero otherwise, so a silent
  downgrade cannot be written.
- `jarvis-jobs mcp-token add|list|revoke` — manage MCP (Model Context Protocol)
  tokens for the MCP server (card jmc-5). `add <caller> <owner|agent|reader>`
  generates `jmcp_` + 32 random bytes hex-encoded (`jobops.TokenPrefix`, 69
  characters total — the prefix is a marker for secret scanners and for a
  human, not a check: `Lookup` hashes whatever the client sends, so a token
  minted before the prefix existed keeps working), stores its SHA256 in
  `~/.config/jarvis/mcp-tokens.json` (0600), and prints the token once with a
  warning that it is not shown again. `list` shows callers, roles and creation
  times (never the hashes). `revoke <caller>` removes all tokens for that
  caller. The token store is read by the MCP server to authenticate requests;
  each request carries a bearer token, which is hashed and looked up in
  constant time. The dashboard's `/mcp-tokens` page (dash-mcp-token-button)
  calls the same `jobops.AddToken`/`RevokeToken` — see `specs/dashboard.md`.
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
  sets it (default `$JARVIS_USER`, else `nathan`); `list [-state STATUS]
  [-owner ID] [status]` filters by owner and prints OWNER as the row's
  third field (status, id, owner, title, PR URL — scripts that read only
  the first two fields are unaffected). The status filter takes either
  form — `-state failed` or the original positional `list failed` — and
  both select the same rows; giving both and having them disagree is an
  error. An unknown status is an error (exit 2) naming the accepted ones
  (`ready, parked, claimed, running, waiting, paused, done, failed,
  skipped, dep-blocked`): before this it printed no rows and exited 0,
  which is indistinguishable from "nothing is failed" while triaging a
  117-job failed pile. The accepted set is `listStates()` in
  `cmd/jarvis-jobs/main.go`, the same list the `# N jobs:` tally walks,
  so the two cannot drift. Jobs written before the field existed read
  as owner `nathan` (lazy fallback in `Store.Get`, no data migration);
  callers that pass no owner (voice, chat, plan upload, plane-bridge)
  read as `nathan` until mu-5 gives chat per-user bots.
- `next -lane local|cloud`, `run -lane cloud`: split dispatch lanes
  (docs/agent-lanes.md; the lane/pool table is in "Lanes and pools"
  below); a lane has its own NoBrakes marker (`nobrakes:running:<lane>`)
  and signal dir; tag `needs-brain` keeps a cloud bench/gate exclusive
  with local rounds (`brain-hold` marker).
- `next -wait [-lane …]` — doorbell dispatch (card agent-run-doorbells,
  PR #680): drains the ready set, then subscribes to the lane's
  doorbell queues (`dispatch.<pool>.<affinity>`) instead of returning
  "nothing" — it prints `ID<TAB>Title` the moment a wake or the fallback
  poll finds a job, and exits 0 only when it hands one out. The 30 s
  fallback poll runs **inside** `next` beside the subscription; with the
  broker down it logs "doorbells unavailable (…) — polling every 30s"
  once per streak and keeps polling, so the queue is never stranded.
  `next -wait` does not claim — claiming is still `run`'s job.
  agent-run uses it in full auto (and for its sidecar workers);
  agent-cloud uses it on the cloud lane.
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
- `jarvis-jobs version` — the build stamp (card pgq-13): `vcs.revision`
  and `vcs.time` from `debug.ReadBuildInfo` ("unknown" for a binary built
  outside a VCS checkout). Dispatched before the store opens — versioning
  the build must not require the store.
- ~~`show -json <id>` / `list -json [status]` (card pgq-13)~~ — **not
  implemented; do not use.** Verified 2026-12-21 against the installed
  binary: `list -json` fails with "flag provided but not defined: -json"
  and `show -json <id>` fails with "show <id>" (`show` takes exactly one
  positional and no flags). Neither subcommand has a `-json` flag; the
  only `-json` in the CLI is `audit -json`. Script against `list`'s fixed
  row layout (status, id, owner, title, PR URL) or the dashboard's
  `/api/jobs` until this is built.
- `jarvis-jobs yield|waiting|wake|mark-running` (park on a result).
  `mark-running` also stamps a stand-in lease in the db modes (pgq-14):
  `lease_owner = standin:<user>`, `lease_until = now()+6h`, no keeper —
  the row does not look ownerless while the scripted round runs. No-op
  in files/dual.
- `jarvis-jobs drain-node <node>` (pgq-14) — requeue every claimed,
  running or paused job whose `lease_owner` starts `<node>/` (each with a
  `node_drained` event, back to ready) and print the ids. For taking a
  box down without stranding its rounds.
- `jarvis-jobs automode|fullauto|keepgoing|nightly|audit|running|order|photo-ready|restart`
- `jarvis-jobs audit [n]` — show the last `n` entries of the job operations
  audit log (`<dataDir>/jobops-audit.jsonl`, JSONL, 0600). The audit log is
  written by `internal/jobops` (card jmc-1): every attempted write operation
  (queue, add, requeue, skip, hold, release, stop, message) is recorded with
  the caller identity, role, operation, job ID, arguments, success/failure,
  and error message. Refusals (forbidden operations) are audited too — they
  are the ones worth reading back. `ReadAudit(path, n)` returns all entries
  oldest-first when `n <= 0`, and only when `n` is positive **and smaller
  than the file** does it take the last `n` newest-first — a log shorter than
  `n` comes back whole and oldest-first. Callers that promise "newest first"
  sort the slice themselves rather than trusting `n` to do it (the dashboard's
  `GET /api/jobops/audit` does, card jmc-7). Since jmc-7 the same log is also
  read by the dashboard's Settings → Job changes card
  (`GET /api/jobops/audit`, owner only, last 100); see `docs/jobs-mcp.md`.
- `jarvis-jobs stop|pause|restart <id>` — a job the runtime loop claims
  (driver `loop`, status claimed or running) is signalled through
  loopd's `POST /v1/tasks/<id>/cancel` with `{"then": stop|pause|restart}`
  (card ELR-114): a loopd that cannot be reached is an error (exit 1),
  not a silent store write. Any other job takes the old store path (the
  stop-signal file + poll, `Store.Pause`, the agent-run-restart helper).
- Statuses: ready, claimed, running, waiting, parked, done, failed, skipped.
- `jarvis-migrate` — one-time TASKS.md → queue migration.
- **One write path** (card pgq-7): every mutation of a job goes through
  `Store.create` / `Store.update` (`internal/agentjob/seam.go`). `update`
  takes the per-job flock (`jobs/<id>/lock`, `LOCK_EX` — flock is per open
  file description, so a mutator must never take it twice from one
  process), reads the job, runs its change function, and writes
  `job.json` and/or `state.json` only when that half actually changed. A
  change function that returns `ErrNoChange` writes nothing. Mutators that
  took the lock and rewrote `job.json` themselves (AddTag and friends) lost
  concurrent writes — two writers appending tags kept half of them; the
  seam serialises that. Each mutation carries an `Event` (`event.go`:
  kind + detail, e.g. `spec_changed` with field/from/to, `claimed` with
  worker/lane/round); the events are carried but not stored yet — the log
  that records them hangs off the same seam without touching a mutator
  again.
- **Runner, loop and checkpoint writes go through the seam** (card pgq-8):
  `Run` starts with a `started` event (detail: model, lane, worker, round)
  and ends with `finished` / `failed` (detail: pr_url, summary ≤ 500
  chars, error ≤ 2000, exit); `finish`'s "keep a status the watcher
  already changed" rule reads the job under the lock, inside the change
  function. `Checkpoint` / `RecoverLoop` raise `checkpoint` only when the
  status actually changes — no status change means no event, and no write
  at all when the state bytes are the same too. `ClaimLoop` raises
  `claimed` naming the loop runtime as the worker.
- **Coordination files go through the file seam** (card pgq-8): the four
  per-job files — `continuation.md`, `continuation.json`, `results.json`,
  `wake.json` (the `dbFiles` list, store.go) — are read and written only
  through `Store.WriteFile` / `Store.ReadFile`. Writes are atomic (unique
  temp file + rename), so a reader never sees half-written bytes, and
  `WriteFile` refuses ids or names that would leave the job's directory
  (subpaths like the loop's `ops/<opID>.full` are allowed).
- **Store settings go through one seam** (card pgq-8): `cloud_workers`,
  `settings/served.json`, `settings/per_epic_parallel.json` and
  `band_order.json` are read and written via `getSetting` / `putSetting` /
  `updateSetting` (`settings.go`); `updateSetting`'s read-modify-write
  holds a flock on `settings/.lock`, so concurrent claims never lose a
  group's clock. The on-disk layout is unchanged.
- **Outside readers go through the store** (card pgq-8): jarvis-chat's
  worker-busy scan is `Store.List` (`cmd/jarvis-chat/fallback.go`), not a
  glob over `jobs/*/state.json`; the window controller's ready-job wait is
  `Store.ReadySince(id)` (state.json's mtime), not a stat of the layout.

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
- `JARVIS_WORKER_ID` (pgq-14) — the lease owner name for this process;
  it wins over the default `<node>/<binary>/<pid>` (`Store.WorkerID`).
  The Runner sets it for every round it launches (`box/local/1`,
  `box/cloud/<n>` — `<node>/<lane>/<worker>`), so the round's own claims
  and its lease renewals carry the same id.
- Round env it sets: `JARVIS_JOB_ID`, `JARVIS_REPLY_QUEUE`, `JARVIS_MODEL`,
  `JARVIS_USER` (the job's owner, resolved — mu-5; `jarvis-discord` in the
  round routes through that user's own bot), `JARVIS_WORKER_ID` (pgq-14),
  plus the driver's own env (must not be dropped — PR #191). For the `igpu`
  driver specifically: `ENGINE_URL` (the iGPU, :11435),
  `LOCAL_MODEL=jarvis-igpu`, `LOCAL_CONTEXT_TOKENS=65536`,
  `CLAUDE_CODE_MAX_OUTPUT_TOKENS=8192` (run.go `defaultCommand`). iGPU
  rounds load the repo + global CLAUDE.md files like any other round
  (~11K tokens of the 64K window). The 32K window they overflowed (job
  `chat-1795017563-20e9`) is why they were skipped until 2026-12-16.

- **Finish gate** (`internal/agentjob/acceptance.go`, 2026-12-14): a
  round that ends done must pass the runnable part of `Spec.Acceptance`
  (inline `code` spans starting with go test/vet/build, gofmt -l,
  python3 -m py_compile, python3 scripts/test_, bash -n, shellcheck,
  node --check, test -s/-f/-x/-d; never curl or other live steps) in the
  job's worktree, after `go build ./...` when Go files changed. The report
  is `acceptance.txt` in the job dir. A failure requeues the job
  (`gate_fails` +1, the next prompt starts with the failed check); the
  `MaxGateFails` (2nd) failure fails it. No runnable check or no worktree:
  not run. Every round's prompt lists the commands (ACCEPTANCE GATE).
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
  transcript.txt, continuation.md/json, results.json, wake.json,
  `lock` (the flock the write seam holds for one mutation). The four
  coordination files (continuation.md/json, results.json, wake.json)
  are read and written only through `Store.WriteFile` / `Store.ReadFile`
  (card pgq-8) — atomically, and never by path from outside the store.
- job.json also carries `created_by` (card jmc-1/jmc-6): the identity of
  the caller that queued the job — `jobops.Caller.ID`, e.g. `nathan-mac`,
  `local`, `sonnet`. It is set by `jobops.Ops.Add`, so every job added
  through the CLI, the dashboard's queue API or the MCP `job_add` tool
  records who asked; jobs from paths with no caller (migrate, chat,
  plane-bridge, a plan deliverer) have none. `internal/jobops` reads it to
  decide whether an agent may change a job: **an agent may only requeue,
  skip, hold, release or stop the jobs it created**, and only an owner may
  put a job on a paid driver (sonnet, opus, haiku).
- `band_order.json`, photo sidecars under `photos/`, inbox under `inbox/`.
- `settings/<name>.json` — runtime settings (card pq-1): `cloud_workers`
  (1..6, default 1) is the parallel-loop count for the cloud lane;
  `local_workers` (card lw-4, default 1, clamped 1..build slots) is the
  concurrent local-round count; `jobs_backend.json` (pgq-9) is the
  `{"mode":"files"|"dual"}` backend switch; `default_affinity` (pgq-9)
  overrides the `box` affinity jobs get without a `node:` tag;
  `job_lease_seconds` (pgq-14) is the claim lease TTL (default 180,
  accepted 60..1800; `SetJobLeaseSeconds` refuses outside the range).
- `jobdb-errors.log` (pgq-9) — one `<RFC3339>\t<id>\t<op>\t<error>` line
  per failed dual-write mirror; the files stay authoritative either way.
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
- Per-round driver routing on the job state (imp-20261214-adb1d2):
  `driver_spec` (the job's spec driver, empty when it names none),
  `driver_ran` (what the round actually used) and `driver_reason` (why
  they differ — see `run -driver-spec` above). `photo` appears in
  `driver_ran` but is never a spec driver.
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
    jarvis-jobs db mode       # files | dual (pgq-9); db status tails jobdb-errors.log
    jarvis-jobs db backfill -dry-run   # pgq-10: counts a copy pass without writing
    jarvis-jobs db verify      # pgq-10: files vs jobs table; exit 1 on any drift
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
`dep-blocked` is a **virtual** `list` status, not a `Job` status:
`jarvis-jobs list dep-blocked` prints exactly the parked jobs carrying a
`dep_block`, so the count in the totals line has rows behind it (before
this, the filter compared it against `Status` and printed nothing).

## What counts as using the brain

A job holds a local worker place (`local_workers`) and the brain while it
is claimed or running on a brain driver. Loop jobs are the exception:
loopd marks one running only while it ticks, so a claimed loop job is
waiting and counts for nothing (15 idle review claims stopped agent-run
for hours on 2026-12-16).

The dashboard's `/waiting` page resolves stuck jobs through
`Store.Resolve`: requeue, park or cancel, only on a ready, waiting,
parked or claimed-loop job, and only if its status is still the one the
page showed.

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
flock). The hold gives way to priority: while a ready local job outranks
every ready or claimed loop job in the one queue order (band, then
priority — `Store.LocalOutranksLoop`), loopd claims and ticks nothing and
takes the marker down, so a priority-1000 fix is not held behind loop
builds at priority 0. A back-off for `runtime-hold` does not hide such a
job. Only the local driver is held: sonnet, opus, igpu and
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
with the fixer's note. A fixer that ends saying the source job is **blocked
on an unmet precondition** (`errq.IsBlocked`, or a line starting `BLOCKED:`)
stops the ladder too and fails the waiters: no rung can merge a PR or install
the binary the job waits for. `Sweep` fails waiters past the deadline. Loop guards: an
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
(`MarkBackoff`). The engine probe has grace: 5 s timeout, and the
driver counts as down only after 2 consecutive failed probes (750 ms
apart), memoized once per `next` poll — under host load 5-8 a healthy
but busy `/health` must not flip local jobs to engine-down
(imp-20261214-744218). The next `next` poll clears the reasons whose resource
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

## Job store in PostgreSQL (plan-jobs-db, pgq-6)

`internal/jobdb` is the SQL seam: `Open` (a pool, ceiling 8 connections),
`Migrate` (the embedded `migrations/NNNN_*.sql`, each applied in one
transaction together with its `schema_migrations` row, the whole run under
`pg_advisory_lock(7710001)`), `Version` and `Require`. Migration 0001
creates `jobs` (job.json/state.json as jsonb, with GENERATED columns for
status, title, driver, class, owner, epic, priority and the timestamps),
the append-only `job_events` ledger, `job_runs`, `job_outbox` (with a
`pg_notify` trigger), `job_files`, `store_settings`, `workers`, the
`jobs_v`/`runs_v` views and the grants to `jarvis_read` / `jarvis_app` /
`jarvis_worker`. Migration 0002 (`pgq-13`) adds a nullable `transcript_ref`
text column to `jobs` — a pointer to a persisted round transcript; no
default, no backfill. The runner writes it at round end
(`jobdb.SetTranscriptRef`, one column plus `updated_at`; the `version`
column belongs to the document writers): the path of the round's zstd
sidecar `<job>-<round>.jsonl.zst` under `/var/lib/jarvis/transcripts`
(see specs/agent-run.md). Only on the pg backend; a failed write is
logged and leaves the column NULL.

The read-only panel queries live beside the migrations
(`internal/jobdb/queries/*.sql`, embedded): `Query(name)` returns the file
text, `QueryNames()` lists them, `Example(name)` the doc copy under
`queries/examples/` that the test asserts is byte-identical. Panels:
`ledger` (recent events joined to jobs, `$1` limit), `job_timeline` (one
job's events), `history` (one job's `job_runs`), `nodes` (workers with
heartbeat freshness `$1` interval and lease state), `stats_by_state`,
`stats_by_pool` (counts over a `created_at` window `$1`–`$2`) and
`stats_duration` (p50/p95 duration and cost over a `finished_at` window).
`queries_test.go` EXPLAINs every query against a migrated `jobdbtest`
schema, so a typo or a renamed column fails the build (live under
`scripts/test-pg`).

`jarvis-jobs db` is the owner-side half, dispatched before the file store
is opened so a broken store cannot hide it:

- `db migrate` — apply every pending migration (connects as `jarvis_owner`,
  the only role with DDL rights).
- `db status` — server version, schema version, row count per table, the
  `jobs_backend` mode (`JARVIS_JOBS_BACKEND`, else
  `<dataDir>/settings/jobs_backend.json`, else `files`), pending outbox
  rows, and the last 5 lines of `<dataDir>/jobdb-errors.log`.
- `db mode` — print the current mode, or `db mode files|dual|db` to set
  it (written to `<dataDir>/settings/jobs_backend.json`, mirrored to
  `store_settings` in dual). `db` is allowed since pgq-13 (the read path
  and file mirror, next section); `db mode dbonly` refuses until pgq-22.
  After a mode change the CLI prints
  `now run: scripts/jarvis-infra-restart postgres`.
- `db backfill [-dry-run]`, `db verify [-fix] [-limit N]`,
  `db export [-dir D]` — pgq-10, detailed in their own section below.
- `db claim-as <worker> <id>` (pgq-14) — claim a ready job as a named
  worker with no lease keeper (nothing renews the lease, so the reaper
  takes it back once it expires). The test tool for the claim path
  (pgq-20); no-op in files/dual.

Services never migrate: they open a pool, call `jobdb.Require` at start and
send the owner to `db migrate`. `scripts/test-pg` runs the SQL-backed
suites against the throwaway `jarvis_test` database, each test in its own
`t_<8 hex>` schema that is dropped afterwards; without `JARVIS_TEST_PG_DSN`
they skip, so `go test ./...` stays green on a box with no PostgreSQL.

The store runs in `files` mode by default; the backend switch, the dual
write and the doorbells are the next section (pgq-9).

## Dual write and backend mode (pgq-9)

`internal/agentjob/backend.go` holds the mode: `JARVIS_JOBS_BACKEND`
overrides the `<dataDir>/settings/jobs_backend.json` `{"mode":"..."}`
setting, which defaults to `files`. `dual` writes files first and mirrors
every mutation into Postgres; `db` turns Postgres into the truth with a
file mirror behind it (pgq-13, next section); `dbonly` is refused until
pgq-22. The connection is lazy — the first mirrored write opens it from
`infra.PostgresDSN()` (`JARVIS_PG_DSN` wins) and calls
`jobdb.Require(pool, 1)`; a failed connect is not cached, so fixing the
database needs no restart.

In dual mode every create/update (the write seam, cards pgq-7/pgq-8)
mirrors after the file write and still under the job's flock, in ONE
transaction: the row upsert (version = jobs.version + 1), the event
(actor `Actor()`, detail capped at 8 KB — bigger details are replaced by a
size marker), and the doorbells of Design §2 rules 1-4:

1. the status became ready from anything else → a doorbell for the job;
2. a ready job's `not_before` was cleared → a doorbell;
3. the job became done → doorbells for every ready job whose
   `spec->'depends_on'` names it (`dep_unblocked`);
4. the job left claimed/running/paused → doorbells for each distinct
   (pool, affinity) with ready jobs in the same group (`slot_freed`).

Routing keys are `<pool>.<affinity>`. The pool comes from `PoolFor`
(tag `photo` → photo; driver ""/local/superagent → brain; igpu → igpu;
sonnet/opus/fable → cloud; loop → loop; any other driver is its own
pool) and the affinity from `AffinityFor` (tag `node:<n>` pins n, tag
`anywhere` frees, else the `default_affinity` setting — default `box`);
`internal/agentjob/pool.go` owns both.

The coordination files (continuation.md/json, results.json, wake.json)
written through `Store.WriteFile` go to `job_files`, and every setting
written through the settings seam to `store_settings` — the same text the
file holds.

A mirror failure is never the caller's: dual mode keeps the files as the
store the runner trusts, and appends one line
`<RFC3339>\t<id>\t<op>\t<error>` to `<dataDir>/jobdb-errors.log` (the
`db status` tail; the failed transaction rolls back whole, so a row is
never half-mirrored). Rule 3 and 4 drain their query results before
inserting outbox rows — pgx carries one query per connection at a time,
so a write on an open result set fails "conn busy" (found in test,
pgq-9).

## Backfill, verify, export (pgq-10)

`internal/agentjob/backfill.go` moves the pre-existing store into
Postgres, and is the seam the cutover cards (pgq-13+) lean on.

- `db backfill [-dry-run]` — per job directory the store can read (both
  job.json and state.json parse; anything else is counted **bad**, not
  inserted): `Get` (so the row carries the same owner normalization the
  read path applies), then `InsertJobIfMissing` — an existing row is
  never overwritten, a second pass inserts 0. On insert only: the
  synthetic event ledger — `ingested`@created_at, `claimed`/`started` when
  set, the terminal event (`finished|failed|skipped`)@finished_at, and one
  `backfilled`@now, all with actor `backfill` and detail
  `{"synthetic":true}`, inserted raw so `at` can be backdated (the
  append-only trigger still holds: inserts only). Plus the job's
  coordination files into `job_files` and `settings/*.json` +
  `band_order.json` into `store_settings` (`ON CONFLICT DO NOTHING`).
  Then `<dataDir>/jobs.jsonl` into `job_runs` with source `history`: a
  running line opens a run, the next record for the same id with a
  terminal status closes it (same `started_at`, so
  `UNIQUE(job_id, started_at)` takes the update as one row); an
  unpaired running line keeps outcome `unknown`. Idempotent by
  `ON CONFLICT DO NOTHING`; the report prints jobs
  inserted/existing/bad, runs inserted/existing, plus events/files/
  settings.
- `db verify [-fix] [-limit N]` — compares both sides document by
  document, each side unmarshal→marshal through `Spec`/`State` (plus the
  owner fallback on the file side, so indentation, key order and a missing
  `owner` never count as drift), and prints `missing <id>`,
  `differs <id> <fields>` (top-level `spec.*`/`state.*` keys),
  `extra <id>`; exit 1 if anything differs. `-fix` repairs from the files
  in files/dual, from the row in db/dbonly, then re-verifies — the exit
  code reports the final state. Job directories that fail the parse bar
  are not jobs here: verify neither reports nor fixes them.
- `db export [-dir D]` — every row back out to disk (job.json,
  state.json, `job_files`) into D or the live store: the rollback path
  out of dbonly. The exported tree reopens with the store.

Live check done at pgq-10 (2026-12-15): against a JSON-only rsync copy of
the live store (2011 dirs, 2009 readable) into a throwaway schema — dry
run counted 2009/0-bad, the real pass inserted 2009 jobs + 8703 events +
22 files, `db verify` came back clean over 2009 ids, the second backfill
inserted 0, and `db export -dir` wrote all 2009 jobs back out.

## Lanes and pools (card agent-run-doorbells)

A **lane** is what a dispatch loop asks for (`-lane`); a **pool** is what a
job actually needs (derived from its driver and tags). The table is the
single source of the mapping — `docs/agent-lanes.md` repeats it, and
`cmd/jarvis-jobs/lanes.go` implements it:

| Lane (`-lane`) | Pools it can serve | Affinity (`-lane` default) | Who runs it |
|---|---|---|---|
| `""` (unset) | brain, igpu, cloud | any | agent-run (whole queue; agent-cloud idles unless split) |
| `local` | brain, igpu | box | agent-run under `AGENT_LANES=split`; its sidecar workers |
| `cloud` | cloud | any | agent-cloud workers (`-worker <n>`) |

Affinity is who may serve the doorbell: `any` (any node), `box` (this
node only), or the node's own id. `next -wait` subscribes the union —
`dispatch.<pool>.any`, the lane's default affinity, and
`dispatch.<pool>.<node>` (node = `$JARVIS_NODE` or the hostname) — so a
wake reaches a local worker on this box, a cloud worker anywhere, and
broadcast jobs everywhere. A pool outside the table (a test lane) is
never offered to a lane worker.

**Doorbell flow.** A job becomes `ready` → the relay (jobsd, cmd/jobsd)
publishes `dispatch.<pool>.<affinity>` for the job's pool → every `next
-wait` parked on that queue re-scans its ready set and hands out a job.
No ready set change, no ring: a wake is a hint to re-check, never the
work itself. The loop workers (agent-run full auto, agent-cloud) call
`next -wait` instead of polling; the 30 s fallback poll inside `next`
keeps the drain running when the broker is down. The round's lane and
worker index are recorded on the job state (`run -lane`, `run -worker`),
so `jarvis-jobs list running` and the workers view name the lane each
round serves.

## Runtime bench (ELR-78)

`scripts/bench_runtime.sh` runs the fixed runtime benchmark suite
(`docs/runtime/bench/`): it queues the six suite jobs with
`jarvis-jobs add -tags bench` into the real store and reads each job's
document with `jarvis-jobs show -json <id> | jq` — never by walking the
job folder — so the bench works in every job-store backend mode (card
pgq-21 read seam). A job the store does not know yields an empty
document and the runner degrades to "no store data" for it.
`scripts/bench_runtime_test.sh` exercises the same path with the `fake`
driver against a throwaway store.


## Runs ledger (pgq-11)

The job lifecycle is mirrored into `job_runs` beside the jsonl, through a
`queue.RunSink` seam on `queue.History` (`SetRunSink`): `Start`,
`Complete`, `Fail` and `Denied` call the sink after the jsonl write, with
the record projected into a `queue.RunRecord`. The sink never fails a job
— its errors are returned to History, which logs them once per message
(`internal/jobdb/runs.go`: `RunSink`, `NewRunSink(pool)` /
`NewRunSinkFunc(lazy)`).

- `Start` inserts the attempt row: `attempt` = the record's own attempt
  when it carries one, else 1 + the rows already recorded for the job id;
  `worker` from `JARVIS_WORKER_ID`, `node` from `JARVIS_NODE` (default
  `box`); the lane goes in `driver`, `pool` stays empty (the record does
  not carry the dispatch pool), `source` is `round`. `(job_id,
  started_at)` is unique, so a redelivered Start is a no-op.
- `Finish` updates the row by `(job_id, started_at)`: `finished_at`,
  `outcome` (the record's outcome), `duration_ms` (the record's own,
  clamped at 0), `cost_usd` and `error` capped at 2000 runes. Columns the
  record does not carry (token counts, estimated cost, power) stay NULL
  rather than guessed.

Wired wherever a History is made and the store's mode is not `files`:
`agentjob.RunSinkFor(store)` (nil in files mode) is installed by
`cmd/worker/main.go` and by `runnerFor` in `cmd/jarvis-jobs/main.go`. The
lazy sink resolves the store's pool per operation, so a database that is
down at start comes back with the next job — no restart.

## Postgres read path and the file mirror (pgq-13)

`db` mode makes Postgres the truth, with the files behind it as a mirror.
`internal/agentjob/dbbackend.go` owns the reads: `Get`, `List`,
`Children`, `OpenChildren` and `StalledWaiting` answer from the
database, settings read `store_settings`, and `ReadFile` of a `dbFiles`
name (the four coordination files) reads `job_files`; a missing job
answers the same `os.ErrNotExist` the files walk answers. The
ready/dependency walk (`Recover`, `SweepDeps`, the pickers' candidate
scan, group order, `photo-ready`, `StalledWaiting`) uses `listLite` —
`SELECT spec - 'instructions'` plus a plan-worker flag computed in SQL —
then sorts with the same Go sorter `List` uses (Postgres hands rows back
in no particular order and the picker's contract is List order).
`hydrate` re-reads the picked job's full document, so the round runs the
job with its instructions; `List` keeps its Go sort.

Writes are one transaction per mutation (the pgq-7 seam):
`SELECT spec, state, version FROM jobs WHERE id=$1 FOR UPDATE` — the row
lock is the flock's db-mode counterpart — then the change function, the
`UPDATE` (version+1), the event and outbox rules 1-4, all on one
connection. **Settings resolve before `Begin`:** reading a setting is a
pool query on a new connection, and doing it inside the transaction asks
for a second connection while holding one and the row lock — under
contention that self-deadlocks (eight transactions exhaust the 8-connection
pool; the lock holder waits for a ninth until its 5s timeout). Found by
the 20-goroutine `ClaimLoop` test. After the commit the file mirror
(`mirror.go`) runs: under the job's flock it re-selects the row and
writes `job.json`/`state.json` and the coordination blobs back into
`jobs/<id>/`. A mirror failure is logged to `jobdb-errors.log`, never
returned — the row is the truth. `Ingest` still creates `jobs/<id>/` in
every mode. Claims carry a lease in the db modes (pgq-14, next section);
`dbonly` (no mirror at all) is pgq-22.

Tests: in a test binary a db-mode `Open` wires a fresh per-store-dir
schema through `jobdbtest`, so `JARVIS_JOBS_BACKEND=db scripts/test-pg`
runs the whole suite against the throwaway database. Test seeding of
settings goes through the settings seam (`putSetting`) — file-only writes
are invisible to db-mode reads — and hand-written job.json/state.json
fixtures are files-mode-only (skipped in db mode: ingest is the only way
rows come to be).

## Job leases, reaper and fencing (pgq-14)

In `db`/`dbonly` the claim is a lease, not a PID (files/dual keep the
PID + `round.lock` rules). `internal/agentjob/lease.go` owns it all.

**Claim** (`claimDB`, one transaction): `pg_advisory_xact_lock(7710002)`
serialises claims store-wide, then `SELECT … FOR UPDATE` on the job, the
ready/reclaim check, a re-count of the group's in-flight jobs
(`grp = $1 AND status IN ('claimed','running')`) — at `per_epic_parallel`
the claim refuses with `ErrGroupAtCap` and the caller re-picks — then
`UPDATE jobs SET lease_owner = $worker, lease_until = now() + ttl`, the
`claimed` event (detail `{worker, via}`) and the outbox rules. The served
clock advances after the commit. `Store.Claim` runs this in db modes;
`ClaimAs` is the same with a caller-named worker and no keeper.

**Lease**: `job_lease_seconds` setting (default 180, range 60..1800).
Worker id: `$JARVIS_WORKER_ID` wins, else `<node>/<binary>/<pid>`; the
Runner sets it for its rounds (`<node>/<lane>/<worker>`). The first claim
of a Store starts its **keeper** — one goroutine beating every
`ttl/6` (floor 100ms): renew `lease_until` for the ids it still holds
(`WHERE lease_owner = me AND status IN ('claimed','running','paused')
RETURNING id`), upsert the `workers` row (last_seen, job_id, info
`{version, pid}`), and for each id the renewal missed: re-read — a
foreign `lease_owner` or `ready` calls the registered `OnLeaseLost`
(the Runner kills the round the way the stop signal does, and leaves the
status alone), anything else (yielded/waiting, finished, stopped) drops
the id silently. A keeper keeps a lease-lost id held, so the fencing
check stays armed.

**Reaper** (`reapDB`, from `Recover`/`RecoverLoopClaims`):
`status IN ('claimed','running','paused') AND lease_owner IS NOT NULL
AND lease_until < now()` — gated on `now() - pg_postmaster_start_time() >
ttl` so a fresh cluster never reaps. Each id goes through `update` with a
`lease_expired` event (detail `{owner, lease_until}`) and lands ready.
No PID or `loop.lock` checks; a claim with a NULL lease (written by
`SetStatus` behind the claim path's back) is left alone as pre-switch.
`LocalRunning` (loopd's view) reads the same rule in db modes: claimed or
running with `lease_until > now()` — it no longer depends on the host
PID table, which is blind to container PIDs.

**Fencing**: in `updateDB`, when the keeper holds the id and the row's
`lease_owner` is someone else, the write is refused with `ErrLeaseLost`
and a `stale_write` event (own transaction, detail = the attempted status
and summary) records what it tried; the row is untouched.

**Drain**: `DrainNode(<node>)` (CLI `drain-node`) requeues every job
whose `lease_owner LIKE '<node>/%'` is still in flight (`node_drained`
event → ready, lease columns cleared).

Tests (`lease_test.go`, db modes only; the 1s TTL and the dropped
postmaster grace go through the card's package vars `leaseTTLOverride`
and `leaseReapGrace`): 2×50 claim races on one id (exactly one winner),
10 ready jobs / cap 2 / 4 claimers (never over 2 in flight, the rest get
`ErrGroupAtCap`), expired-lease reap (`lease_expired` + outbox row, live
lease survives a `Recover`), stale finish fenced (`stale_write`), keeper
extends `lease_until`, renewal miss calls `OnLeaseLost` for a foreign
lease but not for a `waiting` job. The files-mode PID/`loop.lock`
reclamation tests skip in db modes (`skipUnlessPIDRecovery`) — the lease
is the only truth there.

## Benchmark hold

`next` hands out no driver-local job while
`~/.local/state/jarvis/bench-hold` (`JARVIS_BENCH_HOLD_FILE`) is under 2
minutes old (specs/jarvis-benchrun.md).

## Failure modes


- `jobdb: schema N, need M: run jarvis-jobs db migrate` — a process started
  against a schema behind the version it requires. Run `jarvis-jobs db
  migrate`; nothing migrates itself. A migration that fails halfway leaves
  the schema at the last good version (one transaction each), so the next
  run resumes instead of re-applying.
- `scripts/test-pg` gets SQLSTATE 28000 (`pg_hba.conf rejects connection`)
  for `jarvis_test`: the server is running an older `postgres/pg_hba.conf`,
  which only names the databases it lists. Set `JARVIS_TEST_PG_DSN` to run
  the suites against a server or database this script does not create.

- **`next -wait` on an old binary.** The flag arrives with PR #680; an
  installed `jarvis-jobs` that predates it exits 2 on the unknown flag.
  The loop scripts used to read a non-zero exit as "no job", so a
  doorbell script installed ahead of the binary idled as if the queue
  were empty — and that is exactly what happened on 2026-12-17: #682's
  scripts merged before #680's flag, and the box's agent-run idle-polled
  past eight ready jobs. The scripts now degrade instead: `next_job`
  retries the plain drain when `next -wait` exits 2, so an old binary
  falls back to polling rather than stalling the queue. Install order
  still matters for the doorbell wake itself: binary
  (`scripts/install_agent_run.sh` builds it from the tree) first,
  scripts restart after.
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
- A round that finds its job is a **duplicate** (the work already shipped
  in another job or an open PR) used to `finish <id> 1`, which filed an
  error-fix job whose only possible conclusion was the same "it is a
  duplicate" — a wasted round and a failed job in the stats (2026-12-15,
  plan task t13 vs t5/PR #623). Close duplicates with
  `skip <id> "duplicate of <ref>"`; the round brief (bootstrap.sh,
  `stage3-*.txt`) says so.
- `finish` on a ready job is a no-op; use `skip` or `mark-running` first.
- `finish` **refuses a job whose round is still live** (its `round.lock`
  is held): it exits 2 with `a round is live on this job`. `finish` settles
  a round that ran *outside* `Runner.Run` — the resume path after a reboot,
  where no runner process is left to record the outcome. A round that is
  still running settles itself when it ends. Finishing from inside the
  round settles the job early, fires the error queue on a round that has
  not ended, and releases the job's worktree out from under the live round
  (2026-12-15, `plan-jobs-db-plan-part1-1797287312-t61`: the round's own
  `finish <id> 1` marked it failed, spawned a fix job, and deleted the
  worktree the round was still standing in).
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

- A round whose lease was taken over (the reaper reaped it, or
  `drain-node` moved the job) has its late writes refused with
  `ErrLeaseLost` and a `stale_write` event (pgq-14) — that is the fencing
  working, not a bug: the Runner kills the round the way the stop signal
  does and leaves the status to the new owner. Check `job_events` for
  `lease_expired` / `stale_write` on the job.
- **Error queue (eq-3).** `Runner.OnEnd` (set in `runnerFor`) fires when a round settles a job: a Failed job without tag `error-fix` (and not refused for money — the API spend cap or an empty credit balance, `errq.IsBilling`, files no fix job — and not **blocked on a precondition outside the repo**, `errq.IsBlocked`: the round's error+summary names a prerequisite/precondition and says it is not met/satisfied/merged/deployed, or carries a line starting `BLOCKED:`) is reported to `internal/errq` (source `agent-round`, redacted transcript tail) and parked `waiting` on the fix; a job tagged `error-fix` that ended (done, failed or skipped) calls `errq.Resolve`. A blocked job stays `failed` — visible on the Errors page, retried when its predecessor lands — with only the fix job skipped. `jarvis-jobs finish` has no transcript, so its tail is empty.
- **No silent second store (pgq-1, 2026-12-13).** Six plan jobs
  (`dash-plan-1`, `dsh-plan-1`, `m1-plan-1`, `oss-plan-1`,
  `plugin-arch-plan-1`, `rb-plan-1`) were enqueued under nathan's account
  and written to `/home/nathan/.local/share/jarvis/jobs` — a second, empty
  store that `agent-run` (agent user) never reads. They sat `ready` and
  never ran. `Open` created the directory on demand, so the first command
  run as another user silently made one. Now: `agentjob.OpenExisting`
  refuses a missing store with `ErrNoStore` ("no job store at <dir>/jobs —
  the job store belongs to the agent user: run `sudo -u agent jarvis-jobs …`
  or set `JARVIS_DATA_DIR`") and creates nothing; `jarvis-jobs` (except the
  new `init`) and `jarvis-migrate` use it and exit 2. The store is opened
  lazily, so `fullauto`, `automode`, `keepgoing`, `message`, `running` and
  `audit` still work for any user. Only `jarvis-jobs init` calls `Open`
  (first install and tests). The stray store is left in place — Nathan
  decides whether to import the six jobs.
- **Agent lifecycle events (plg-8).** `runnerFor` wraps the error queue reporter with an event publisher: every job that settles (done or failed) publishes an `agent.<job>.<state>` event on the `events` exchange with broker confirmation (5 s timeout). The subject is the job id with `.` replaced by `_` (routing-key segment); `JobID` and `Data` carry the real id, plus `driver`, `model`, `epic`, `branch` and `worktree`. Publish failures log one line to stderr and never fail the job.

- `jarvis-jobs ask <id> "question" [--done TEXT]`: park the running job on
  a question to its owner (see specs/chat.md, "Jobs' questions").
