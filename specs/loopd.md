---
id: loopd
name: Loopd (event-loop runtime)
summary: The event-loop agent runtime daemon — serves the runtime API and runs the scheduler loop for jobs with driver loop; drains on SIGTERM.
group: agent
kind: container
status: active
compose: [loopd]
binaries: [cmd/loopd, cmd/loopctl]
ports: ["9110 API (loopd.listen, default :9110; the LOOPD_ADDR env still overrides it; published on 127.0.0.1 only)"]
health: http://loopd:9110/healthz
assumes: [brain.slots, brain.chat_slot]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: memory
    why: "the memory_search tool POSTs /search (MEMORY_URL, default http://jarvis-memory:8101)"
  - to: rabbitmq
    why: "publishes the task lifecycle to the durable loop.events queue and consumes planetask events on plane.inbound (both gated on RABBITMQ_URL)"
  - to: postgres
    why: "persists loop task state to the shared Postgres DB"
---

## Purpose

The event-loop agent runtime daemon. It reads the bearer token (failing
to start when the file is unusable), serves the runtime API behind the
bearer-token guard, and runs the scheduler: one tick at a time for jobs
with driver loop, sleeping the idle the loop measures (200 ms to 5 s)
when Step reports no work, and no new tick once the drain has begun. On SIGTERM it starts
the drain, waits up to `loopd.shutdown_grace_seconds` for the running
tick and its ops, shuts the HTTP server down, and exits 0 (card ELR-98,
M4.1f). Card ELR-6 (M1.1a) created the homes (`runtime/`, `cmd/loopd`,
`cmd/loopctl`); since ELR-100 (M4.1h) it is a normal compose service —
it starts with the stack, published on 127.0.0.1:9110 only.

**Claim gating** (card loopd-doorbell-claim, on the dispatch contract of
`internal/queue/dispatch.go`): the scheduler no longer polls the store
for the next ready loop job on every idle step. `Step` consults
`Deps.ClaimAllowed` before `ClaimNext`, and claims only when one of
three triggers holds:

1. **Doorbell** — a message arrived on one of the pool's dispatch
   doorbell queues, `dispatch.<pool>.any` or `dispatch.<pool>.<node>`
   (`LOOPD_POOL`, default `loop`; `LOOPD_NODE`, default the hostname).
   `runtime/loop`'s `ClaimGate` consumes both queues (one goroutine
   each, autoAck — a doorbell is a signal, not the work), raises an
   atomic `claimWanted` flag, and signals the scheduler's idle sleep via
   `WaitCh` so the wake is acted on promptly.
2. **Poll timeout** — `loop_claim_poll` (default 30s) has expired since
   the last claim, so a lost doorbell costs at most a late claim.
3. **Finished task** — a task loopd is running just ended (the runner's
   op-done feed), freeing a slot for the next claim.

Whichever trigger fires is consumed and restarts the poll clock; every
attempt Step makes past the gate counts on `loopd_claim_attempts_total`
(served on `/metrics`). With no broker connection at start the gate is
listener-less and the rule degrades to the poll timeout alone — the same
liveness contract the capability tool keeps (card m6-4d). Since
2026-12-17 "at start" means after `LOOPD_BROKER_WAIT` (default 180s) of
retrying the dial every 5s (`dialBroker`), and the compose service waits
for rabbitmq's healthcheck before loopd starts at all — a one-shot dial
left loopd broker-less for hours when it booted mid-restart (the
2026-12-17 incident under Failure modes).

Since ELR M9.2 the task lifecycle is also published as durable loop
events: every published event fans out to the SSE stream and — when
`RABBITMQ_URL` is set and the broker connection opened — to the durable
`loop.events` queue (confirm-mode publish; the plane-sync listener
consumes its own bound copy on `plane.sync`). loopd also runs the
planein consumer (`internal/planein`, card m9-2h): a consumer on the
durable `plane.inbound` queue (bound `plane.#`) applies the planetask
events plane-bridge publishes — `create`/`schedule` ingest the plan/run
job and publish it to the plan or location lane, `update` appends
comments to the job's message log and wakes the job, `cancel` parks it —
idempotently, deduped on the stable job id `plane-<trigger>-<item>`.
With no `RABBITMQ_URL` both legs stay off and the loop runs unchanged.

A Plane comment wakes its job (chat-first card C4): after the comments of
an `update` are appended, the consumer calls `Config.Wake` — once for the
whole event — which cmd/loopd wires to `loop.Loop.HandleUserMessage`
(`runtime/loop/usermsg.go`, card C1's loop half) behind the same
`user.message` publish the API's message handler emits. Rule 6 of
`runtime/lifecycle` ends the wait: a job waiting on its user goes ready
and is submitted; a job waiting on an op, a child or the model, or a
finished one, is left alone. A failed wake is logged, not returned — the
delivery is not requeued, because `AppendMessages` would store the
comment twice.

Producers of `task.submitted` beyond loopd itself (pf-5,
docs/plane-to-queue.md): the dashboard's plan upload publishes one for
the **epic record** it ingests (payload `epic_record: true` plus
`project.name`, so the listener scaffolds the epic's own Plane project),
and the plan deliverer inside the worker (`internal/planworker`)
publishes one per planned task, keyed by the job it ingested, with
`parent_job` naming the epic record. Both land on the same durable
queue the listener consumes; loopd is not in that path. The mirror's
writes come back as webhooks and plane-bridge's loop guard skips them
(item in the job→item map, or a `jarvis-job:` marker in the
description).

Ownership of Plane run cards (BOX-14): task-runner executes `run_task`
cards. The planein consumer only turns the schedule event into a location
lane message plus a store entry `plane-run_task-<item>`; that entry is
task-runner's record, and neither picker claims it
(`agentjob.TaskRunnerOwned` is skipped by `NextLoop` and `NextExcluding`).
Placement reads free memory from resourced (`GET /state` on
`RESOURCED_URL`, free VRAM = gpu total minus active gpu leases) — the
container has no nvidia-smi. An unreadable ledger is "unknown", not
"full": the card is placed and the worker re-checks at run time. The
"run job blocked by placement" line is logged at most once per job per
minute.

The loop
carries the instruction-text mechanism (card ELR-130, M4.9a): when
`Deps.Instructions` is set, every tick's prompt opens with its text —
`runtime/instructions` reads the `instruction_files` in order, then the
CLAUDE.md and AGENTS.md of the task's working directory (symlinked
duplicates once, files over 64 KiB cut and marked) and redacts the
result — and the loop keeps the text once computed per task, so a later
edit of a CLAUDE.md does not change a running task's prefix and the
prompt stays byte-identical for the engine's prompt cache. Before every
op the loop consults the permission layer (card ELR-107, M4.3b):
`perm.Decide` allows the op, refuses it (the op fails at once, its tool
result `denied: <the matching rule>`), or sends it to the owner (the op
is parked awaiting_approval with a pending approval, and the job waits
on the approval holding no slot — the tick releases the slot before the
op starts). A recorded decision on a parked approval acts on it (card
ELR-108, M4.3c): approved starts the op through the run path that
skips the gate; denied finishes it as a failed op whose tool result is
`denied: <the note>`, and the job goes back to ready either way it can
wake; a decision for a job cancelled meanwhile changes nothing, and
cancelling a job parked on an approval (store stop) closes its parked
ops as cancelled so nothing waits on a decision that will never come.
The loop sweeps the parked approvals before every step (card ELR-110,
M4.3e): a pending approval past `approval_remind_minutes` gets exactly
one reminder — an `approval.reminder` event on the loop's `Deps.Publish`
(when set) and a note appended to the job's messages — and one past
`approval_expiry_hours` is denied `expired` (DecidedBy `expired`, the op
finishing as `denied: expired`, the job back to ready); the approvals
of jobs parked across a restart survive it — Recover puts the jobs back
on the rails holding no slot, the sweep tends their approvals.
When `discord.approver` is on (card ELR-115, M4.4e) the daemon also
runs the Discord approver (`internal/approver`): one goroutine follows
its own event stream, and on `approval.requested` (the park step) or
`approval.reminder` (the sweep) it asks the owner on Discord with
Approve and Deny buttons — the request text is the stream's (already
redacted) data, and the message links the task by the box's LAN
address, never localhost. A press by the owner is POSTed to
`/v1/tasks/{job}/approvals` with the approval's stored hash and
`decided_by` `discord:<id>`; a press by anyone else is ignored.
Default off: approvals stay on the API until the owner opts in.
The scheduler takes jobs off the store itself (card ELR-113, M4.4c):
when Step reports no job with work, `ClaimNext` picks the next ready
loop job (`Store.NextLoop`), claims it (`Store.ClaimLoop`, under the
store lock) and submits it — nothing ready, it claims nothing. In the db
modes ClaimLoop routes to the same advisory-lock claim + lease as
`Store.Claim` (card pgq-14, `via: loop`, keeper on): the store's lease
keeper renews the loop job's lease while the daemon lives, and the
reaper (`RecoverLoopClaims`, run by Recover before the first claim and by
`ListReadyLoop`) puts an expired lease's job back to ready — no PID or
`loop.lock` checks there. A claim is never
left behind: before a claim, and once a minute while ticking, loopd puts any
`claimed` loop job it does not hold in its ready list back to `ready` (lost
to a restart or a half-failed claim) and, when the job has its worktree,
straight back into the list, failing it after 3 losses. RabbitMQ only rings the doorbell; the
claim itself is this store write. The
first claim of a start runs Recover over the loop jobs before it claims
anything, so a restart never offers a job whose last tick left an op in
flight. When a job finishes (its tick answers with a summary and no
tool call), the runtime writes the finish through the same
`Store.SetStatus` call `jarvis-jobs finish` uses: the summary clipped
to 500 chars, the first GitHub PR link found in the task's messages
(else empty), the loop as its driver, and `finished_at` plus the
duration.
Slot 0 is shared with agent-run until M5 (card ELR-118, M4.5c): while a
live local job runs — `Store.LocalRunning`, in files mode a claimed or
running job whose RanWith is `local` with an alive PID (the same alive
rule `Claim` uses to recover dead claims); in the db modes the lease
(card pgq-14): a local-driver job is live while claimed or running with
`lease_until > now()` — loopd runs in a container, so the host PID table
is blind to its rounds — Step claims nothing and starts no tick,
so the scheduler sleeps the growing idle (at most 5 s) and the runtime hold marker
(above) is the only thing agent-run's side sees. Ops already running
keep going and their results still land through `HandleOpDone`, which
the gate does not touch; once the local job finishes, the next step
claims or ticks as usual. Failure mode: a local job stuck claimed or
running with a live lease starves the runtime — the daemon idles over
it; a dead-PID local job does not count in files mode and an
expired-lease local claim does not count in db mode, so a crashed
agent-run round releases the slot on its own. Starvation failover
(`loop_claim_starve_after`, default 15m): the `LocalRunning` gate cannot stay
true forever on a busy box — a continuous local backlog keeps
`LocalRunning` true and any ready local fix outranks the loop's
build-class queue — so `Store.LoopStarved` (a driver-loop job ready,
dependencies done, longer than the threshold) makes Step claim or tick
that job anyway, gates or no gates. Without it 111 consecutive card
rounds sat ready past the task-runner harness's 45m bound between
2026-12-17 and 2026-12-20 while the local queue never emptied; every
round was cancelled, its card blocked, and the blocked card queued yet
another local fix job — the backlog feeding the gate that starved the
runtime. 0 disables the failover (the pre-failover behaviour).

A local job that only *ranks* above the loop's queue (`Store.
LocalOutranksLoop`) does **not** stop the claim: it drops the runtime
hold so agent-run takes that job off slot 0, and Step goes on to claim
and tick the loop's own job. The two runtimes claim disjoint sets —
`Store.Next` refuses `DriverLoop`, `NextLoop` takes only `DriverLoop` —
so idling the loop could never make the local job run sooner, and on a
box with a standing local backlog it starved the loop instead: a Plane
card round (loop job, class fix, priority 0) sat ready behind 15 ready
local fix jobs for the whole 45-minute task-runner bound on
2026-12-18 and the card blocked with its acceptance check failing on
files no round had written. Only a live local round is real contention,
and `LocalRunning` above is the gate for it.
The loop runs the hook layer (cards ELR-131, ELR-132; M4.9b/c):
`Deps.Hooks` is the `runtime/hooks` runner built from the daemon's
`.claude/settings.json` (ELR-131: exit 2 blocks with the stderr
reason, `{"decision":"block"}` on stdout also blocks, an empty matcher
matches everything; a nil runner runs the loop as before). Before every
model tool call the tick runs the `PreToolUse` hook (the runtime's
internal ops answer no call and no hook gates them): a block records
the op failed with the hook's reason as its result and the model sees
it as a tool message on the next tick — the op never starts. Before a
tick that finishes the job the loop runs the `Stop` hook with
`{session_id, stop_hook_active}` (`stop_hook_active` true from the
second consecutive block on): a block appends the reason as a user
message and the task keeps going, and after `max_stop_blocks`
consecutive blocks the task is finished as failed with the last
reason.

## Interfaces

- External plugins talk to loopd only through the HTTP API and the
  event stream (M9.1); the contract is documented in
  docs/plugin-contract.md and pinned by the tests in runtime/plugin.
- Task runner as a submitter (cards m9-3a..e): the task runner
  (`cmd/task-runner`) submits its card work as runtime tasks — a
  `POST /v1/tasks` with the bearer token (`TASK_RUNNER_LOOPD_TOKEN`) and
  an external `workspace` path (the card's tree under
  `/var/lib/jarvis/trees/<slug>/`, cut from the shared store by the
  runner since J4 — mounted into the container at the same path; used
  as-is: no worktree created, none removed on
  rollback), then polls `GET /v1/tasks/<id>` until the job is done or
  failed. The task spec carries no acceptance check, so the job settles
  done when the model reports done.
- Durable loop-event publish and the planein consumer (ELR M9.2,
  m9-2a/m9-2h): gated on `RABBITMQ_URL` — the durable `loop.events`
  publish alongside the SSE fan-out, and a consumer on the durable
  `plane.inbound` queue (bound `plane.#`, DLX) applying planetask
  events from plane-bridge; see Purpose.
- The review loop (cards l1-1..l1-8, L1): when a driver-loop task is
  marked done — the tick's finish, the acceptance pass, or Recover of
  a job already Done after a restart — the loop idempotently queues
  its review child (a no-op while `review_enabled` is false): a
  fresh-context loop job tagged `review` (id `review-` plus 8 hex
  chars), parented to the task with the task's root, working in the
  task's own worktree and branch (no new worktree), on the engine
  `review_model` names when one is configured and its `Health` reports
  it serving, else on the primary engine and slots. The child opens
  with the reviewer's instruction text (`runtime/instructions/
  review.md`, card l1-7 — the fix child too) instead of the
  builder's, and its brief names the reviewed task, its branch and
  its acceptance commands. Its final message ends with the verdict
  line: the LAST line starting `VERDICT:` (case-insensitive) carries
  the kind `approve`, `request_changes` or `escalate`, and the lines
  after it are the reason, redacted and clipped to 500 chars. When
  the child finishes, `settleReview` acts on it: `approve` leaves the
  task done and publishes `review.result` only; `request_changes`
  below the round cap queues the fix child — id `fix-` plus 8 hex
  chars, tagged `review-fix`, the reviewed task's original
  instructions plus the reviewer's reason, on the same worktree,
  branch and acceptance commands — and publishes `review.result`
  with the fix id; when the fix later finishes, the done hook queues
  the next review round. `escalate`, a missing or invalid VERDICT
  line (the reason `no valid VERDICT line in the reviewer's final
  message`), or the round cap — `review_max_rounds` counted as the
  jobs tagged `review` whose root is the task's root — publishes
  `review.escalated` and stops the loop for that root: no task status
  changes and nothing re-queues. The queueing is idempotent — a job
  tagged `review` already carrying the task as its parent stops a
  second call, a redelivered done and a restart recovery alike
  (Failure modes). The two events feed the Discord approver (card
  l1-9): an escalation and a `request_changes` round are DM'd to the
  owner, an approval posts nothing.
- The fix memory (cards l2-1..l2-7, L2): the review loop's record of
  past sent-back rounds, kept in `fix-memory.json` in the store
  directory (Data) and opened by `cmd/loopd` only while
  `fix_memory_enabled` is on (default true; Configuration) — off, the
  loop's `Deps.Memory` is nil and neither hints nor records happen.
  Each record ties one symptom (the reviewer's reason, normalized) to
  the fix that worked, the attempts that did not (the newest five,
  each with its time), the success and failure counts and a confidence
  between 0 and 1 (a fresh record starts at 0.5; a success raises it
  0.1 capped at 1, a failure lowers it 0.1 floored at 0). The review
  loop touches it at two points:
  - Hints (card l2-6): on a `request_changes` verdict the loop matches
    the redacted reason against the records — Jaccard token overlap of
    the normalized symptoms, kept at 0.2 and above, the best three by
    score, then confidence, then recency — and appends them to the fix
    child's instructions after the reviewer section as a
    `Hints from past fixes (they are hints, not truth - verify each
    before relying on it):` block: the symptom, the fix that worked
    (or `(none yet)`), the last three failed attempts and the
    confidence with two decimals. The matches are hints, never truth;
    the fix child verifies each before relying on it. No store, no
    records or no match appends nothing.
  - Outcomes (card l2-7): when a settled review judged a fix child,
    the loop records the outcome — `approve` counts a success and
    raises the confidence (the fix becomes the one that worked);
    `request_changes` or `escalate` records the attempt as not worked
    (the newest five kept) and lowers the confidence; a failure never
    erases a fix that previously worked. The symptom is read back out
    of the fix child's instructions (`fixmem.SymptomOf` — empty means
    there is nothing to record) and the fix is the reviewed job's
    summary, redacted and clipped to 500 runes. Store errors on this
    path are swallowed — the memory is a hint source, not a gate, and
    the review settles either way.
- `GET /healthz` on `loopd.listen` (default `:9110`; the `LOOPD_ADDR`
  env, when set, still overrides it) — returns 200 and the text `ok`.
  Containers on the compose network reach it at
  `http://loopd:9110/healthz`.
- `loopctl drain [--addr URL] [--token-file PATH] [--wait DURATION]`
  (ELR-99, M4.1g) — asks the daemon to stop taking new work: POST
  `/v1/drain` (the bearer token read from `--token-file`, default
  `/run/loopd/token`, against `--addr`, default `http://127.0.0.1:9110`),
  prints the running ops one `job/op` pair per line, and with `--wait`
  keeps polling `GET /v1/state` until `running_ops` is empty (exit 0)
  or the duration is up (exit 1, the still-running ops printed).
- Bearer-token guard (ELR-93, M4.1a): `runtime/api.Guard` requires the
  header `Authorization: Bearer <token>` on every path and method — GET
  included, nothing is served without it — and answers 401
  `{"error":"unauthorized"}` otherwise; `/healthz` and `/metrics` are
  exempt. `runtime/api.LoadToken` reads the token from the file at
  `loopd.token_file` and rejects a missing file, an empty file, and a
  mode with any group/other bit set (`mode & 0o077`). The daemon reads
  it at start, fails to start when it is unusable, and serves the API
  behind the guard (card ELR-98, M4.1f).
- Read API (ELR-94, M4.1b): `runtime/api.Server` (`New(Deps{Store,
  Runner, Redactor, Token, Version})`, `Handler()`) serves, behind the
  same Guard, `GET /v1/tasks/{id}` (the job's spec and state plus its
  ops; 404 `{"error":"not found"}` for an unknown id),
  `GET /v1/tasks/{id}/messages` (the job's conversation log as a JSON
  array, empty array for a job with no log), and `GET /v1/state`
  (`{"draining":..,"running_ops":[{"job":..,"op":..}],"jobs":{
  status:count}}` — `draining` reads the Drainer (M4.1e; false when
  the Server has none);
  `running_ops` joins the Runner's live ops to the store's running
  ops). Every string in a served message or log passes the Redactor
  before it is written (edge case 2026-11-24): no endpoint returns raw
  text. All the read routes are mounted in `cmd/loopd` (M4.1f).
- Overview and waiting pages (ELR-125, M4.8b), behind the same Guard,
  served from `runtime/api.overview.go` and the store's
  `internal/agentjob.waiting.go` (`Store.ListReadyLoop(limit)`: the
  ready DriverLoop jobs in NextLoop order — Recover + SweepDeps, then
  the grouped pick's order (plan pq-2: band, priority, then
  least-recently-served epic), dependencies done — at most `limit`;
  `Store.WaitingJobs()`: the jobs with status waiting):
  - `GET /v1/overview` answers the overview page in one object:
    `{"slots":[{"slot":n,"job":id}],"waiting":
    {"operation":n,"approval":n,"model":n,"child":n,"user":n},"next":
    [{"id":..,"title":..,"priority":n}],"models":[{"name":..,"slot":n,
    "tps":n}],"alerts":[{"level":..,"text":..,"since":..}]}`. `slots` comes from
    `Deps.Slots` — `slot.Manager.Warm`, wired by `cmd/loopd` — sorted by
    slot id (an unwarmed slot is absent); `waiting` counts the waiting
    jobs by their `WaitReason` (one key per reason, zero when none);
    `next` is `ListReadyLoop(5)` — what the loop will run next, at most
    five; `models` comes from `Deps.Models` (nil hook: the empty list),
    each entry carrying `tps` — the model's measured tokens per second
    from the rate table (card l3-7-wire-docs), omitted while unmeasured;
    `alerts` joins the built-ins — a started drain (warning), every op
    with status `lost` (error, `since` the op's start), every pending
    approval past its remind time (warning, `since` the remind time) —
    with the `Deps.Alerts` hook (nil adds none).
  - `GET /v1/waiting` answers the waiting page:
    `{"groups":[{"reason":r,"tasks":[{"id":..,"title":..,
    "waiting_since":ts,"seconds":n,"snapshot":
    {"file":..,"tokens":n,"bytes":n,"tier":..}}]}]}` — one group per
    wait reason in the fixed order `operation`, `approval`, `model`,
    `child`, `user`, empty groups present; a waiting job whose
    `WaitReason` is not one of the five appears in no group;
    `seconds` is the whole seconds since `waiting_since` (0 when it is
    missing or unparseable); `snapshot` is `null` when the job saved
    none.
  - `cmd/loopd` wires the hooks: `Slots` is the slot manager's `Warm`;
    `Models` reads `GET <engine url>/v1/models` (the OpenAI-compatible
    list llama.cpp serves; each model is slot 0 — the list carries no
    slot of its own); an unreachable engine, or an unparseable reply,
    answers the empty list and records the error, and `Alerts` then
    reports one `{"level":"error","text":"engine unreachable"}` alert
    until the next successful fetch clears it. Every string on both
    routes passes the Redactor (like every other served string).
- Write API (ELR-95, M4.1c), behind the same Guard:
  - `POST /v1/tasks` creates a task through `Deps.Submit`.
    `cmd/loopd` wires `api.NewSubmit` (ELR-104, M4.2d): it generates the
    branch `loop/<id>` when the request names none, refuses a branch a
    live job already uses — any status except done, failed, skipped and
    parked (the plan's "stopped") — and a branch checked out in another
    worktree (`workspace.ErrBranchInUse`), both as an error wrapping
    `api.ErrConflict`; it then `Create()`s the task's worktree (cut from
    `workspace.base` of the repo at `LOOPD_REPO` — the bare store since
    shared-mainline J3; an empty base falls back to `HEAD`), sets
    `Spec.Workspace` to the
    worktree's path, `Ingest`s the job (id `task-<unix seconds>-<8 hex>`
    from crypto/rand, class `build`, source `api`), and hands the id to
    the loop's `Submit` — any error after the worktree exists removes it
    again. 201 `{"id":..}`; 400 on bad JSON or empty instructions; 409
    on a branch conflict. A server without a `Deps.Submit` keeps the
    default: `Ingest` + `Deps.Submitter`, no worktree.
  - `POST /v1/tasks/{id}/cancel` cancels the job's running ops through
    `Runner.Cancel`, then takes the job to the then-state (card ELR-114).
    The optional body is `{"then": "stop"|"pause"|"restart"}`; an empty
    body is a plain cancel (`stop`). The then-state is set through the
    store's signal methods (`Store.Stop`/`Pause`/`Restart`) — `stop`
    parks the job (out of the active queue, its ready dependents
    dep-blocked by the sweep), `pause` leaves it paused, `restart`
    re-queues it ready — and a job those methods do not reach (not
    running) takes the target status directly via `SetStatus`. 200
    `{"id":..,"status":..}`; 400 on an unknown `then`; 404 for an unknown
    id; a second cancel, or a cancel of a finished job (done/failed/
    skipped), is a 200 no-op.
  - `POST /v1/tasks/{id}/messages` appends `{"text":..}` to the job's
    conversation log (messages.jsonl) as a user message; 200 with the
    message's seq, 400 on bad JSON or empty text, 404 for an unknown job.
  - `POST /v1/tasks/{id}/approvals` records the owner's decision on a
    parked approval (card ELR-109, M4.3d): body
    `{"approval_id":..,"hash":..,"decision":"approve"|"deny","note":..,
    "decided_by":..}`. The bearer token is the API owner identity; a
    `decided_by` of the form `discord:<id>` must name the configured
    `owner_discord_id` or the decision is 403 and changes nothing. The
    decision is recorded through `Store.DecideApproval`, then — only
    when it is new — acted on through `Deps.OnApprovalDecided` (the
    loop's `HandleApprovalDecided`: an approval starts the parked op, a
    denial finishes it as a failed op whose result carries
    `denied: <note>`) and published on the Broker as
    `approval.decided`. 200 `{"changed":true}`; 200 `{"changed":false}`
    for a second decision on the same approval; 400 on a hash mismatch,
    a bad decision, or a missing approval_id; 409 after the task lapsed
    (the job is done, failed or parked); 404 for an unknown job or
    approval.
  - `GET /v1/tasks/{id}/approvals` lists the job's approvals, the
    request text through the Redactor (card ELR-109); an empty array
    for a job with no approvals yet, 404 for an unknown job.
  Config changes are not an endpoint in M4.
- Queue explanation (ELR-53, M5.6), behind the same Guard — the rules,
  the Pin order and the reason text are in
  docs/runtime/scheduler.md ("The queue explains itself"):
  - `GET /v1/queue` (cards m5-6g, m5-6h) answers
    `{"queue":[...],"backlog":[...]}` (the Redactor round-trips through
    a map, so the keys come out alphabetical on the wire): `queue` is
    the ready order in the loop's `Queue(freeSlots)` order — one
    `sched.Entry` per task: `id`, `position`, `class`, `base`,
    `effective`, `pin`, `starts`, `reason` — with the job's `title`
    joined from the store (empty when the job is gone); `backlog` is
    every parked loop job (id, title, class, kind, reason, since) with
    kind one of `held`, `blocked`, `nightly`, `parked` (first match
    wins). Both lists are `[]`, never null; a Queue error is 500
    `{"error":"queue: <msg>"}`.
  - `POST /v1/queue/order` (card m5-6i): the body `{"ids":[...]}` is
    the full top-to-bottom ready order the owner dragged; it pins it
    through `Store.SetPins`, answers 204 and publishes a `queue` event
    (the open pages re-read). 400 bad JSON or an empty `ids` (use
    DELETE to clear); 409 an id the store rejects (not ready, unknown,
    duplicate); 413 a body over 64 KiB.
  - `DELETE /v1/queue/order` (card m5-6i): clears every pin, 204, the
    same `queue` event; 409 only on a store fault.
  - `POST /v1/tasks/{id}/hold` (card m5-6j): takes a ready job out of
    the queue — parks it with `Held` set and the optional body
    `{"reason":"..."}` (trimmed), clears its Pin. 204 and a `queue`
    event naming the job; 404 an unknown id; 409 not ready; 400 a body
    that is not JSON.
  - `POST /v1/tasks/{id}/release` (card m5-6j): puts a held job back
    to ready (undoes the hold and nothing else). 204 and the event;
    404 an unknown id; 409 not held.
  - `POST /v1/tasks/{id}/priority` (card m5-6j): reclasses a ready or
    parked job through `Store.SetOrder`, keeping its within-class
    `Priority`; body `{"class":"fix"|"build"|"background"}`. 204 and
    the event; 400 an unknown class or bad JSON; 404 an unknown id;
    409 a running, claimed or finished job.
  - Queue page (card m5-6m): `GET /ui/queue` on the web shell — the
    ready order with reasons (position, id/title, class, effective
    priority, pinned and starts-now tags, the reason text) and the
    backlog list (kind, reason, since via moment, in the viewer's local
    timezone). Its write forms — `POST /ui/queue/hold`, `/release`,
    `/class`, `/move` (card m5-6n) and `/order`, `/unpin` (card m5-6o,
    the drag) — are plain HTML forms that call the routes above through
    the shell's Client (they work with the scripts off); a failed write
    lands back on the page as a `?error=` banner, and the page's script
    re-renders after every `queue` event. Same loopback guard as the
    other pages; a present Origin header must name the page's own host
    (403 otherwise).
- Drain (ELR-97, M4.1e), behind the same Guard:
  `POST /v1/drain` starts the drain through `Deps.Drainer.Begin` and
  answers at once (it does not wait) with
  `{"draining":true,"running_ops":[...]}` — the same `job`/`op` join as
  `GET /v1/state`. The drain state is `runtime/api.Drainer`
  (`NewDrainer`, idempotent `Begin`, `Draining`, and `Wait(ctx,
  running)` which polls every 200 ms until `running()` is empty or the
  context ends and returns the op ids still running). Scheduler
  contract card m4-1f builds on: once `Draining()` is true no new tick
  is started; a tick already running finishes and checkpoints. A
  nil `Deps.Drainer` answers 503 and reports not draining.
- Event stream (ELR-96, M4.1d), behind the same Guard:
  `GET /v1/events` streams the runtime's events as server-sent events —
  `id: <id>\nevent: <type>\ndata: <json>\n\n`, flushed after each event.
  The subscription starts before the 200 is sent, so a connected client
  misses nothing published after it.
  The stream ends when the client goes away or the broker closes. The
  broker is `runtime/api.Broker`: `NewBroker(buffer)` gives each
  subscriber a buffered channel, `Publish` assigns the increasing id and
  never blocks (a subscriber whose channel is full drops the event), and
  `Subscribe` returns the channel and a cancel that closes it. Every
  event's data passes the Redactor (re-marshalled string fields) before
  it is written. The daemon wires the runtime's events into `Publish`
  (M4.1f): `op.progress` from `Runner.OnProgress`, `op.done` from
  `Runner.OnDone` (data: the result's status), one `tick` event at the
  end of every tick that ran, and `approval.decided` from the approval
  endpoint (data: the decision's status; card ELR-109). The loop's own
  approval events (card ELR-115, M4.4e) are published through
  `Deps.Publish` and wired into the same broker by `cmd/loopd`:
  `approval.requested` when a tool call parks the job for the owner's
  approval, and `approval.reminder` from the sweep — each carrying
  `job`, `approval_id`, the approval's `hash` and a one-line
  `summary` of the call in the data (the only text a watcher sees; the
  Redactor passes it through like every other event). The review
  loop's two events (cards l1-4-queue-review, l1-5-verdict) publish
  through the same `Deps.Publish`: `review.result` when a review
  child's verdict settles — data `parent` (the reviewed task),
  `review` (the child), `verdict` (`approve` or `request_changes`),
  `round`, and `fix` (the fix child's id) on a `request_changes`
  round — and `review.escalated` when the round cap or an `escalate`
  verdict stops the loop — data `root` (the task's root), `reason`
  and, when a verdict settled it, `review` (the child's id).
- Web shell (ELR-126, M4.8c): `runtime/web` — the skeleton every
  runtime page uses. `web.Client` (`web.NewHTTPClient(baseURL, token,
  hc)`, a nil `hc` uses `http.DefaultClient`) reads only the loopd API —
  `Overview`/`Waiting` (the M4.8b JSON, decoded into the client's
  mirror types), `Events` (the M4.1d stream body) and, since M9.6,
  `Queue`, `Connections`, `History`, `ConfigDoc`, `SaveConfig`,
  `SecretsList`, `SecretsAdd`, `SecretsRemove`, `Task`, `TaskMessages`,
  `TaskApprovals`, `Decide` and the queue write methods — with the
  bearer token added server side, so the browser never holds it.
  `web.New(c)` builds a loopback-only mux: `GET /ui/` (the Overview
  page, ELR-127, M4.8d — `templates/overview.html` redefines the
  layout's "content" block: a card per slot, the waiting counts by
  reason in the API's fixed order, the next five ready tasks, the
  loaded models and the alerts, live from `GET /v1/overview`; a Client
  error renders a banner in the page, not a 500; `?fragment=1` executes
  only the `content` template — the `<main>` block the page's script
  fetches and swaps in after every `/ui/events` event, so the page
  works without the script; read only — no forms, no approve button;
  the root template renders the whole document), `GET /ui/waiting` (the
  Waiting page, ELR-128, M4.8e — `templates/waiting.html` redefines the
  layout's "content" in its own template set, `waitingTemplates`,
  because the last "content" parsed wins and the two pages must not
  share one set: the five wait-reason groups in the API's fixed order,
  empty ones shown as "none", and per task its id, title, how long it
  has waited — a `<time datetime>` element carrying the ISO-8601
  duration, the human rendering of the API's whole seconds as the
  visible fallback — and its snapshot location: file, comma-formatted
  tokens and bytes, tier as a coloured tag (warm ok / cold warn /
  archived bad), live from `GET /v1/waiting`; a Client error renders a
  banner in the page, not a 500; `?fragment=1` executes only the
  `content` template — the `<main>` block the page's script fetches and
  swaps in after every `/ui/events` event, so the page works without
  the script; read only — no forms), `GET /ui/static/`
  (the embedded `ui.css` — the
  approved mock-up style — and `moment.min.js`, vendored, no CDN) and
  `GET /ui/events` (streams the M4.1d `/v1/events` body unchanged —
  `text/event-stream`, flushed per chunk — ending when the browser
  leaves; loopd down answers 502 with a one-line page, not a hang).
  `web.LoopbackOnly(next)` is the M4.8 rule (403 off 127.0.0.1/::1 or on
  any `X-Forwarded-For`); the shell now mounts under the session guard
  (card m9-6m) instead, and `LoopbackOnly` stays for tests. Every
  `<time datetime>` is rewritten client side with moment into the
  viewer's local timezone. `cmd/loopd` mounts the shell at `/ui/` on the
  same listener as the API (card ELR-129, M4.8f): the root handler adds
  `web.New(web.NewHTTPClient("http://127.0.0.1:<listen port>", token,
  nil), token, d.sessionTTL)` under `/ui/` — the pages read the API
  through the daemon's own loopback address with the bearer token added
  server side, so the browser never holds it. The API's Guard still
  protects `/v1`; `/ui` has its own access rule (below). Compose
  publishes 127.0.0.1:9110 only — there is no LAN access. Through the
  published port, docker's proxy presents the host as the bridge IP
  (172.17.0.1), so the guard answers 302/403 to the box's own curl too:
  the pages answer from the container's own netns
  (`docker exec jarvis-loopd curl …`), until the guard gains a
  trusted-proxy rule.
- M9.6 pages (cards m9-6a..o, one design): the same pattern as the two
  M4.8 pages — a page struct, a template that redefines the layout's
  "content" block, a route in `web.New`, a nav link in
  `templates/layout.html`, and a mock-up checked by
  `scripts/check-mockups.sh`. The nav is Overview, Waiting, Queue,
  Connections, Plugins, Models, Config, Secrets, History (the Task page
  has no nav link — it is reached from a task id on Waiting and Queue).
  - `GET /ui/connections` (card m9-6e) — the topology graph of
    `GET /v1/connections` as server-side SVG: loopd in the centre, the
    other nodes on a ring, one edge line per `Edges` entry, every node
    labelled with its name, detail and since/last-event. Reads
    `Client.Connections`. Read only.
  - `GET /ui/plugins` (card m9-6e) — the table of the plugin nodes of
    the same answer (id, since, last event, events, dropped) — who is
    listening on `/v1/events`. Reads `Client.Connections`. Read only.
  - `GET /ui/task/{id}` (card m9-6f) — one runtime task: header (title,
    state, class, priority, driver, created), the conversation log
    (`GET /v1/tasks/{id}/messages`), the ops table and the approvals
    panel with the Approve/Deny forms, carried by
    `POST /ui/task/{id}/approvals` through `Client.Decide`. The only M9.6
    page with a write form besides Config and Secrets.
  - `GET /ui/history` (card m9-6g) — the finished-jobs feed of
    `GET /v1/history?limit=n` (done and failed, newest first) as a table
    (id, title, state, driver, finished as a `<time datetime>`), every
    row linking to `/ui/task/{id}`, plus a limit input. Reads
    `Client.History`. Read only.
  - `GET /ui/models` (card m9-6h) — Models and memory: the models table
    (name, slot), the warm slots table (slot, job), the current alerts,
    and the memory panel (the done/failed counts plus the last ten
    finished jobs, each linking to its task page). No new API — reads
    `Client.Overview` (models, slots, alerts) and `Client.History`.
    Read only.
  - `GET /ui/config` + `POST /ui/config/save` (card m9-6j) — loopd's
    YAML in a textarea, prefilled from `GET /v1/config` with the
    parse-and-validate verdict line; Save posts the textarea through
    `Client.SaveConfig` (`POST /v1/config`), which validates before it
    replaces the file. A saved change applies on restart — the page
    says so, because the running daemon keeps the config it loaded.
  - `GET /ui/secrets` + `POST /ui/secrets/add` and
    `POST /ui/secrets/remove` (card m9-6l) — loopd's stored secrets
    (name, bytes, updated) with a remove button per row and an add form
    (name + value). Values are write-only: the list carries metadata
    only and loopd never returns a stored value, so the page says to
    remove and re-add a secret to change it. Reads
    `Client.SecretsList`/`SecretsAdd`/`SecretsRemove`.
  - `GET /ui/login` + `POST /ui/login` + `POST /ui/logout`
    (card m9-6m) — the sign-in form, reachable without a session. See
    "Login and sessions" below.
- Login and sessions (card m9-6m): `web.Sessions` is a mutex-guarded map
  of a random 32-byte hex cookie value to its expiry. `POST /ui/login`
  takes the loopd bearer token as the password (`token`), checks it
  against the one the daemon passes to `web.New`, and on a match
  `Issue()`s a session and sets the `loopd_ui` cookie — `Path=/ui/` (only
  sent to the web shell), `HttpOnly` (no page script can read it),
  `SameSite=Lax` (a cross-site form post does not carry it) — then
  redirects to `/ui/`. The token itself never travels to the browser
  again. The ttl is `loopd.session_hours` (default 12), handed to
  `web.New`; `Valid` drops expired entries as it passes over them, so
  the map cannot grow while browsers sit on the login page. `POST
  /ui/logout` drops the cookie's session. `web.sessionGuard` is the
  /ui/ access rule (it replaces the M4.8 `LoopbackOnly` wrap): any
  `X-Forwarded-For` header is refused 403 — the shell is not behind a
  proxy; `/ui/login`, `/ui/logout` and `/ui/static/` pass without a
  session; a request from 127.0.0.1 or ::1 passes; anything else needs
  a valid `loopd_ui` cookie and is 302'd to `/ui/login` without one.
- TLS and the non-loopback rule (card m9-6n): when both
  `loopd.tls_cert` and `loopd.tls_key` are set, `cmd/loopd` loads the
  pair with `tls.LoadX509KeyPair` and wraps the listener
  (`tls.NewListener`) before `Serve`, so `/ui/` — and the API — are
  reachable beyond localhost over HTTPS; the startup log then reads
  `loopd listening on <addr> (tls)`. A bad pair fails startup with the
  pair's own error. `Validate` requires the pair for a listen address
  that is not loopback (`0.0.0.0` binds every interface and counts as
  non-loopback, as does a hostname), so the default (`:9110`) cannot be
  the all-interfaces listener by accident. The login guard is unchanged
  either way.
- The secrets store (cards m9-6k, m9-6l): `runtime/secrets.Store` keeps
  loopd's runtime secrets encrypted at rest — one file per secret under
  `secrets.dir` (default `~/.config/jarvis/loopd-secrets`, 0700), each
  file a 12-byte nonce followed by AES-256-GCM ciphertext of the value
  (0600, atomic writes), keyed by `secrets.key_file` (default
  `~/.config/jarvis/loopd-secrets.key`; created 0600 from `crypto/rand`
  when missing, and an existing key file must be exactly 32 bytes or
  `New` fails). A name is 1-128 chars of letters, digits, `.`, `_` and
  `-`, starting with a letter or digit (`nameRe` — no separators, so no
  path traversal; no leading dot). One value is capped at 1 MiB
  (`MaxValueLen`). Write-only by policy: `Info` has no value field and
  the API and UI paths never carry one; `Get` exists for the CLI and
  the tests only. The routes are `GET /v1/secrets` (name, bytes,
  updated — no value), `POST /v1/secrets` (`{"name","value"}`, answered
  `{"ok": true}`, never echoing the value) and
  `DELETE /v1/secrets/{name}`, all behind the bearer-token Guard. A
  store that will not open is logged and does not kill the daemon — the
  routes then answer 503 and the Secrets page shows its banner.
- `GET /v1/history` (card m9-6c): `{"jobs":[HistoryJob...]}`, the
  finished jobs, most recent first — each `id`, `title`, `status`,
  `driver`, `pr_url`, `started`, `finished` (RFC3339).
  `HistoryFromStore` keeps only the done and failed jobs, sorts by
  `FinishedAt` descending (unparseable sorts last, ties by id ascending)
  and takes at most `?limit=n` — default 50, capped at 200; `limit <= 0`
  takes all. `Jobs` is always an array, never null.
  Wired to `Deps.History`.
- `GET /v1/connections` (card m9-6d): `{"nodes":[ConnNode...],
  "edges":[Edge...]}` — the topology snapshot the Connections and
  Plugins pages draw. A node is `id`, `type`, `name`, `detail`, `since`,
  `last_event`; an edge is `from`/`to`. `Nodes` is always an array;
  `Edges` may be empty. Built by `Deps.Conns`; a server without the hook
  answers the loopd node alone. Every string passes the Redactor
  (`writeJSON`), so `name` and `detail` never leak a secret.
- `GET /v1/config` and `POST /v1/config` (card m9-6i): the GET answers
  the file at `Deps.ConfigPath` with a parse-and-validate verdict (the
  yaml plus `valid`/`error`); the POST takes `{"yaml": ...}`, parses and
  validates it, and replaces the file only when it passes — the running
  daemon keeps the config it loaded, so a saved change applies on
  restart. Both behind the Guard; the Config page is the only UI that
  writes the config.
- Event subscriber identity (card m9-6b): `Broker.Subscribe` returns a
  `SubInfo` — `id` (`s1`, `s2`, … in connect order), `Since` (RFC3339),
  `LastEvent` (`<Type>/<id>`), and the `Events`/`Dropped` counters — and
  `Broker.Subs()` snapshots the live subscribers sorted by id, which is
  what the Plugins page shows. `Publish` bumps the delivered/dropped
  counters under the broker lock. `sse.go` discards the identity, so
  `/v1/events` itself is unchanged.
- `memory_search` tool (card ELR-134, M4.9e): `runtime/tools.
  MemorySearch`, registered in `cmd/loopd`'s `ops.NewRegistry` — a
  loop task searches the vector graph the way a Claude Code round
  does. It POSTs `{"query","k","source"}` to the memory service's
  `/search` (the `MEMORY_URL` env, default
  `http://jarvis-memory:8101` — the compose container name, since
  loopd runs in a container), and answers each hit as
  `<source> <path> (score)` plus the first 400 characters of its
  text, the whole result through the Redactor before it is stored.
  `query` is required; `k` defaults to 5 and is clamped to 10;
  `source` is optional, one of `job`, `jobs`, `repo-doc`, `queue`.
  A service that is down, past its 10 s request bound, or erroring
  (non-2xx, bad JSON) is a failed op result with a one-line error —
  the op never panics or hangs.
- `capability` tool (cards m6-4c, m6-4d): `runtime/tools.
  CapabilityTool`, registered in `cmd/loopd`'s `ops.NewRegistry` — a
  loop task requests a capability as an op and blocks until its Result.
  Arguments: `capability` (required, the dotted name, e.g.
  `image.generate`), `input` (a free-form JSON object), `input_refs`
  (paths the worker reads), `out_dir` (default `<job store>/artifacts/
  <job-id>` — under the job store, so the file tools can read the
  Result's artifact paths), and `location` (pin the device: `gpu`,
  `igpu`, `cpu` or `remote:<host>`). Class `Long`: the op must outlive
  a swap window, and a Long op has no runner deadline — the 2-hour
  envelope deadline (`tools.CapDeadline`) and the M8.5 stall rule
  govern it instead. It publishes the v2 envelope to `cap.<capability>`
  (`correlation_id` the op id, `reply_to` the task's
  `taskreplies.<job-id>`, card m6-4a) and waits on the loop's per-op
  waiter (`AttachCapResult`, card m6-4b), fed by the task's consumer on
  that queue (`EnsureCapConsumer`). The Result becomes the tool message:
  `ok` carries the summary, the worker (and the model, when set) and
  the artifact paths, one per line — the paths are what the task reads
  next; `error` fails the op with the Result's error; `timeout` fails it
  as timed out ("capability deadline passed"); `cancelled` cancels it. A
  broker that is still unreachable after the startup wait
  (`LOOPD_BROKER_WAIT`, default 180s) leaves the daemon up, and a
  capability op then fails with a clear error until a restart re-enables
  the tool.
- `download` tool (card m8-5b): `runtime/tools.Download`, registered
  in `cmd/loopd`'s `ops.NewRegistry` — downloads an http(s) URL to a
  file in the work dir. Arguments: `url` (required, an http or https
  URL), `path` (required, relative to the work dir), `sha256`
  (optional, the expected hex digest). Class `Long`, `Resumable`: no
  duration deadline — the stall rule (`timeouts.stall_minutes`) bounds
  the op instead. It checks the free disk before writing, streams the
  body to a partial file `<path>.part`, reports progress (at most one
  tick per second), and verifies the finished file — the given
  `sha256`, else the server's Content-Length. A stream that makes no
  byte for the stream stall (default 60 s), or a daemon restart, is
  retried by resuming from the partial's size with a Range request, up
  to 3 attempts; a 200 answer truncates a pre-seeded partial and starts
  over.
- `repo_map` tool (card m8-6d): `runtime/tools.RepoMap`, registered
  in `cmd/loopd`'s `ops.NewRegistry` — the model maps its own
  workspace: a compact ranked summary of the files, top-level symbols
  and signatures, cut to a token budget. Arguments: `paths` (optional,
  keep only the files under these relative path prefixes) and
  `budget_tokens` (optional; default the mapper's — `repo_map.
  brief_tokens`). The root is the call's workspace; an empty
  workspace, bad args or a failed map is a failed result, never a
  panic. Class `Normal`, `ExpectFast`: a quick read, never a long op.
  The map is served by the injected mapper (the `repo_map` section,
  Configuration): the inventory walks the worktree, skipping VCS dirs,
  vendored and build trees, binary files and files over 1 MiB; Go
  files are parsed with the standard library for their top-level
  funcs, types, consts and vars, every other text file by a line
  regex; the ranked text — files by symbol count, then each file's
  symbols — is cut to the budget estimated at 4 chars per token; and
  the inventory is cached per commit (Data), so a second call at the
  same commit costs nothing.
- `POST /v1/chat` (cards m5-5g, m5-5h): one chat turn on a slot of
  its own, beside the build ticks, without a store job. The OpenAI
  chat-completions shape — `messages` (roles system/user/assistant/
  tool), `stream`, `class` (`"chat"` default, `"voice"`), `max_tokens`
  (capped at `chat_max_tokens`), `tools`, `chat_template_kwargs.
  enable_thinking`; unknown fields (`model`, `id_slot`, …) are
  ignored. The reply is the `chat.completion` JSON, or server-sent
  `chat.completion.chunk` events ending in `data: [DONE]` when
  `stream: true`. Errors: 400 bad JSON/role/class, 413 a body over
  `chat_max_prompt_bytes`, 503 `chat is busy` + `Retry-After: 2` when
  no slot frees within `chat_wait_ms`, 502 `engine: <msg>` for any
  other failure before the first byte. The chat lease (owner `chat`)
  takes a warm `chat` slot first (warm prefix reuse), never a
  snapshot; while it waits it may preempt a running tick through
  `sched.Preempt` (the victim resumes from its warm slot or
  snapshot) — docs/runtime/chat.md.
- Per-device routing (cards m6-5b, m6-5d) — with the registry's
  `devices` section present, a tick runs on the device its model
  names: the job's model is `Spec.WantModel` when set, else the
  loop's own model, and `backendFor` resolves the model's registry
  entry to the device's engine and slot manager — the tick acquires
  and releases its slot on that device's slot manager and asks that
  device's engine. Two devices tick at the same time: each has its
  own engine and its own slots, so a busy slot on one device holds
  back no tick on the other. A model that does not resolve to a
  registered device (unknown model, or a registry/config mismatch)
  runs on the loop's own engine and slots — see Failure modes.
- Model suspend and resume (cards m6-2i, m6-2j, m6-2k) — the loop's
  half of the brain swap window, docs/runtime/suspend.md:
  `POST /v1/models/{id}/suspend` (optional body `{"grace_ms": n}`,
  otherwise `suspend_grace_ms`; 200 `{"parked":[...],
  "preempted":"","snapshots":[...]}`, 400 a bad body or a negative
  `grace_ms`, 504 `loop: tick did not stop` — the marker stays set and
  a retry continues), `POST /v1/models/{id}/resume` (no body; 200
  `{"released":[...],"still_waiting":[...]}`, idempotent — a model that
  is not suspended answers with empty lists) and `GET
  /v1/models/{id}/state` (200 `{"id":...,"suspended":bool}`, the read
  the swap bracket polls). `{id}` must be the model the loop drives
  (`engine.model`, default `brain`), anything else 404; a server
  without a Suspender wired 503s. The park scope is per model
  (card m6-5c): with devices registered, Step parks only the ready
  jobs whose own model is suspended — the jobs on the other models
  and devices keep ticking through the window — and the settle of a
  finished op checks the job's own model the same way; with no
  devices, the single-model gate holds (while the loop's model is
  suspended, Step starts no tick and parks every ready job).
  Operations keep running.
- MCP client role (M9.5, cards m9-5b, m9-5c, m9-5d, m9-5e): every
  `mcp.servers` entry (Configuration) names a local MCP server loopd
  spawns over stdio as a client — the daemon completes the MCP
  handshake (an `initialize` request, then the `notifications/
  initialized` notification, protocol `2025-06-18`), calls
  `tools/list`, and exposes every advertised tool as one of the
  runtime's own ops tools through `runtime/mcp.Adapter`: the spec name
  is the server's `name` + `'_'` + the MCP tool name
  (collision-safe across servers), the description and JSON Schema
  come from the MCP tool, class Normal. Run calls `tools/call` and
  maps the content text onto an `ops.Result` — done with the joined
  text on success, failed with the error text when the tool answers
  `isError` or the transport fails. A server that cannot be spawned,
  fails the handshake or fails `tools/list` is logged and skipped,
  never fatal; the spawned processes are closed before the daemon
  exits.
- MCP server role (M9.5, cards m9-5f, m9-5g, m9-5h): `POST /mcp` on
  `loopd.listen`, mounted under the same bearer-token Guard as `/v1`
  (the Guard runs before the handler, so `/mcp` needs the token
  exactly like `/v1`; a non-POST method is 405). It answers JSON-RPC
  2.0 MCP requests — `initialize`, `tools/list`, `tools/call`;
  notifications are accepted with no reply — from `runtime/mcp.Server`
  (codec card m9-5a), advertising exactly three tools, each reusing
  the calls the HTTP API makes:
  - `submit` — builds an `api.TaskRequest` (title required;
    instructions, branch, workspace optional) and calls the deps'
    `Submit`, the same function `POST /v1/tasks` runs, so a task
    submitted over MCP takes the same workspace and routing path;
    answers the new task id.
  - `status` — no id: the job counts by state and the running jobs
    (the store data `GET /v1/overview` builds); with an id: that job's
    title, instructions and state plus its approvals, each with its id
    and hash (the data `GET /v1/tasks/{id}` and
    `GET /v1/tasks/{id}/approvals` use) — the hash an `approve` call
    needs.
  - `approve` — arguments `id`, `approval_id`, `decision`
    (`approve`|`deny`), `hash` (the approval's stored hash, from the
    status tool) and optional `note`; validates the hash through
    `Store.DecideApproval` as `decided_by` `mcp`, then acts on a new
    decision through `OnApprovalDecided` (the loop's
    `HandleApprovalDecided`, as `POST /v1/tasks/{id}/approvals`
    does); a second decision changes nothing (`changed:false`). A
    wrong hash or an unknown id is an error that changes nothing.
  Tool-level failures come back inside a successful result with
  `isError` set (the error text as content); only an unknown tool or
  bad params is a JSON-RPC error. Worked `tools/call`:

      {"jsonrpc":"2.0","id":1,"method":"tools/call",
       "params":{"name":"status","arguments":{}}}

  with the bearer header answers 200 with the counts and the running
  jobs as text content.

## Configuration

- `RESOURCED_URL` (compose: `http://host.docker.internal:9104`, with the
  `host.docker.internal:host-gateway` extra host) — the lease ledger the
  planein placement reads free memory from; unset falls back to nvidia-smi.

- `LOOPD_ADDR` — the old env override (ELR-6): when set, it wins over
  `loopd.listen`.
- `LOOPD_POOL` (card loopd-doorbell-claim) — the dispatch pool this
  daemon belongs to: its doorbells are `dispatch.<pool>.any` and
  `dispatch.<pool>.<node>` on the `dispatch` topic exchange. Default
  `loop`.
- `LOOPD_NODE` (card loopd-doorbell-claim) — the node half of the
  doorbell key; default the container hostname.
- `LOOPD_BROKER_WAIT` — how long the startup dial retries the broker
  (every 5s) before loopd gives up and runs broker-less; a Go duration,
  default `180s`. Unparsable = the default; `0s` or less = a single
  attempt (the pre-2026-12-17 behavior). The compose service additionally
  gates on rabbitmq's healthcheck (`depends_on: service_healthy`), so
  this wait is the backstop for non-compose starts.
- `LOOPD_REPO` — the git repo the task worktrees are cut from (ELR-104,
  M4.2d); unset, `NewSubmit`'s `ws.Create` fails and `POST /v1/tasks`
  answers 500. Since shared-mainline J3 the deploy points it at the
  bare store `/var/lib/jarvis/repos/ai-agent-build.git` (bootstrapped
  by `jarvis-worktree ensure`, kept fresh by `jarvis-repo-refresh.timer`),
  mounted read-write into the container at the same path — `git worktree
  add` writes the worktree registrations into the store and a job's
  commits write objects there. The store's `HEAD` names no branch, so
  `workspace.base` (origin/main) must be a real ref.
- The runtime config file (`$LOOPD_CONFIG`, default
  `~/.config/jarvis/loopd.yaml`) carries the `loopd` keys (ELR-93,
  M4.1a), defined and validated in `runtime/config`:
  - `loopd.token_file` — bearer token file, default `/run/loopd/token`
    (must be owned and private, no group/other bits).
  - `loopd.shutdown_grace_seconds` — default 60, must not be negative.
  - `loopd.listen` — default `:9110`, must not be empty. A listen
    address that is not loopback requires TLS (card m9-6n): both
    `loopd.tls_cert` and `loopd.tls_key` must be set or `Validate`
    fails with "non-loopback listen requires TLS".
  - `loopd.session_hours` — how long a `/ui/` login session cookie
    stays valid after `POST /ui/login` (card m9-6m); default 12.
  - `loopd.tls_cert`, `loopd.tls_key` — the PEM certificate and key
    files loopd serves with (card m9-6n); both default empty (plain
    HTTP). See `loopd.listen` above for the non-loopback rule.
  - `secrets.dir` — the directory holding loopd's encrypted secret
    files (cards m9-6k, m9-6l); default `~/.config/jarvis/loopd-secrets`
    (0700), must not be empty.
  - `secrets.key_file` — the 32-byte AES key that decrypts them
    (card m9-6k); default `~/.config/jarvis/loopd-secrets.key` (0600,
    created from `crypto/rand` when missing), must not be empty. Never
    committed, never exposed by the API or the UI.
  - `workspace.root` — validated (must not be empty, default
    `/var/lib/jarvis/workspaces`, card ELR-105, M4.2e) but not read by
    the daemon: `cmd/loopd`'s `workspaceManager` puts the worktrees
    under the job store's data dir
    (`<JARVIS_DATA_DIR or ~/.local/share/jarvis>/workspaces/<jobID>`,
    in the container `/home/agent/.local/share/jarvis/workspaces`,
    which rides the job-store mount). Documented as-is since J3; wiring
    the key is left to a later card.
  - `workspace.repo` — validated (must not be empty, default
    `/home/agent/ai-agent-build`, card ELR-105) but not read by the
    daemon either: the repo path comes from the `LOOPD_REPO` env
    (card ELR-104), which the deploy points at the bare store since J3.
  - `workspace.base` — the ref task worktrees are cut from. The claim
    path (`ClaimNext`) creates a worktree for a store-ingested loop job
    that arrives without one (chat, queue) and records it via
    `agentjob.Store.SetWorkspace`; since shared-mainline J3 the API
    submit path (`api.NewSubmit`) cuts from the same base instead of a
    hardcoded `HEAD`. Default `HEAD`; the deploy sets `origin/main` —
    required in the bare store, whose HEAD names no branch — so a job
    never runs against a stale or branch-less ref. A failed create
    leaves the job claimed and unticked; the startup Recover adopts it.
  - `instruction_files` — the files the instruction text is assembled
    from, in order, before the task workdir's CLAUDE.md and AGENTS.md
    (card ELR-130, M4.9a); default empty, an empty-string entry is
    rejected by `Validate`. A repo-relative entry whose absolute path is
    missing falls back to the task workdir's copy (cutover): the
    checkout can sit on a branch without the file while every worktree
    cut from `workspace.base` carries it. The deploy sets
    `docs/agent-loop.md` (the loop-edition agent brief) and wires
    `Deps.Instructions`, which was nil before the cutover.
  - `approval_expiry_hours` — how long a parked approval waits before
    the sweep (card ELR-110) denies it `expired`; default 24, must not
    be negative (card ELR-107, M4.3b).
  - `approval_remind_minutes` — how long after the request the sweep
    (card ELR-110) sends the owner's one reminder of a pending
    approval; default 60, must not be negative.
  - `owner_discord_id` — the owner's Discord id approval requests and
    reminders are addressed to, and the id a
    `POST /v1/tasks/{id}/approvals` `decided_by` of the form
    `discord:<id>` must name or the decision is 403 (card ELR-109);
    default empty.
  - `discord.approver` — start the Discord approver goroutine (card
    ELR-115, M4.4e); bool, default false. The approver's bot
    credentials come from the same config the jarvis-discord CLI reads:
    the `DISCORD_BOT_TOKEN` and `DISCORD_OWNER_ID` env vars, or the
    `KEY=value` file at `$JARVIS_DISCORD_ENV` (default
    `~/.config/jarvis/discord.env`) for the vars not set; when they are
    unusable the approver logs and stays off — the daemon still runs.
  - `max_stop_blocks` — how many consecutive `Stop` hook blocks (card
    ELR-132, M4.9c) a task may survive before the loop finishes it as
    failed; default 5, must be at least 1.
  - `sched.priorities`, `sched.aging_per_minute`,
    `sched.reservation_floor`, `sched.slots`, `sched.reservations`,
    `sched.priority_gap`, `sched.min_run_ms`, `sched.swap_budget`,
    `sched.swap_window_ms`, `sched.shared_context`,
    `sched.context_tokens`, `sched.context_headroom`,
    `sched.reply_reserve` — the priority map, aging, reservation
    floor, slot count, reservations, the anti-thrash preemption keys and
    the context budget keys of the scheduler (cards M5.1a, M5.2a, M5.3a,
    M5.4a); documented in docs/runtime/scheduler.md.
  - `slots` / `sched.slots` / `sched.shared_context` — the shipped
    `config/runtime.yaml` is one slot (`[0]`, `sched.slots: 1`) to match the
    engine's `PARALLEL=1` (specs/engine.md), with `shared_context: false`
    because Strata's KV is per slot, not one pool (docs/engine-choice.md).
  - `chat_slot` — default 1; the reserved slot a chat takes first,
    must be in `slots`; ignored when there is only one slot (the chat path, cards m5-5d through
    m5-5h).
  - `chat_wait_ms` — default 15000; the slot wait before
    `POST /v1/chat` answers 503 busy.
  - `tick_max_tokens` — default 16384; the cap on one tick's reply
    `max_tokens` (0 = no cap).
  - `chat_max_tokens` — default 1024; the cap on one chat reply's
    `max_tokens`.
  - `chat_max_prompt_bytes` — default 262144; the `POST /v1/chat`
    body cap, 413 beyond it.
- `suspend_grace_ms` (card M6.2a) — how long a running tick may finish
  before a suspend preempts it; default 30000, 0 preempts at once,
  negative is rejected by `Validate`. The suspend request's `grace_ms`
  overrides it per call.
- `engine.model` (card m6-2k) — the registry id (M6.1,
  `config/models.yaml`) of the model this runtime drives; default
  `brain`. Its suspend marker (Data) gates the loop's ticks, and it is
  the `{id}` the `/v1/models` routes accept.
- The review-loop keys (card l1-1-config, L1.1) — the review loop
  (Interfaces):
  - `review_enabled` — bool, default false: nothing is reviewed until
    the owner turns it on.
  - `review_model` — default empty: a review child runs on the same
    engine as its task. When set, it names an entry of `engines`
    (`Validate` rejects a name that matches no entry) and the review
    children tick on that engine while it is healthy, falling back to
    the primary when it is not (Failure modes).
  - `review_max_rounds` — how many review rounds a task may go
    through; default 2, must be at least 1 (`Validate`). At the cap
    the loop stops with an escalation (`review.escalated`, reason
    `review_max_rounds reached`) instead of queueing another review.
  - `engines` — the named map of secondary engines the review children
    may run on: each entry is `url` (the engine's base URL) and
    `slots` (the slots a review child may take); `Validate` rejects an
    entry with an empty url or an empty slots list. `cmd/loopd` builds
    one engine and one slot manager per entry, and the pair
    `review_model` names becomes the loop's review backend; the
    primary engine keeps its `engine.url` / slot keys — the map adds
    secondary engines on top, backward compatible. These engines (and
    the per-device ones) use the llama.cpp client: a server that answers
    a slot action with 501 (no `--slot-save-path`, as the iGPU engine
    runs) latches `Caps().SlotSave` false for that client, so its
    ticks re-prefill and `EraseSlot` is a no-op from then on.
- The fix-memory key (card l2-1-config, L2.1) — `fix_memory_enabled` —
  bool, default true: the review loop's fix memory (Interfaces, Data)
  is on unless the config turns it off. When false `cmd/loopd` does
  not open the store and the loop's `Deps.Memory` is nil: fix children
  get no hints section and no outcome is recorded. No `Validate` rule.
- The L3 model-backend and rate keys (cards l3-5-config,
  l3-7-wire-docs):
  - `engine.moe_vram_mb` — the VRAM-hot part of a MoE model's weights in
    MiB, 0 (default) and negatives rejected by `Validate`; with either
    part > 0 `cmd/loopd` wraps the engine in the moe adapter
    (`ExpertOffload` on the caps).
  - `engine.moe_ram_mb` — the RAM-pinned part of the split in MiB, same
    rules; a partial split (one part zero) is legal. The declared split
    joins the unified memory budget (when `memory.cap_mb` is set) as two
    `KindWeight` holders Put after the first successful engine Info:
    `<model>-vram` (Resident, no fallback — it lives in the engine, not
    the page cache) and `<model>-ram` (Resident, the model file on disk
    as fallback).
  - `engine.vllm_url` — the base URL of an optional OpenAI-compatible
    engine (vLLM itself, or Strata — the brain); when set, loopd builds
    the vllm backend (`runtime/engine/vllm`) as the primary engine
    instead of the llama.cpp client. The backend has no slot
    save/restore, so a model it serves re-prefills every tick
    (`Caps().SlotSave` false — the slot manager saves no snapshot on
    eviction and drops any stale reference on Acquire). The selection
    covers the primary engine only: the per-device registry and the
    secondary engines stay on the llama.cpp client. A declared MoE split
    beside this URL is warned about and ignored. Empty by default.
  - `engine.vllm_api_key_file` — path to a file whose content (trimmed)
    is the Bearer credential for `engine.vllm_url`: set on every engine
    request and on the overview's `/v1/models` fetch (Strata's `/v1/*`
    routes require it; vLLM and keyless servers ignore the header).
    Read at wiring time, never committed; a missing file fails startup.
    Set without `engine.vllm_url`, `Validate` rejects. Empty by default.
  - `default_tps` — the fallback tokens per second a cost estimate uses
    for a model the rate table has not measured yet; default 2, negative
    rejected by `Validate`.
  - `rate_alpha` — the EMA weight of the newest measured stream in the
    per-model rate table the loop records; default 0.3, outside (0,1]
    rejected by `Validate`.
- `snapshot.disk_dir`, `snapshot.write_behind_queue` and
  `snapshot.ram_cap_mb` (cards m7-1a, m7-1i, m7-2a) — the two-tier
  snapshot store: `disk_dir` is the durable copy of the slot
  snapshots, kept there by a write-behind goroutine that copies and
  fsyncs each one; empty (the default) turns tiering off and the
  managers behave as before. `write_behind_queue` is how many pending
  copies the goroutine buffers before it blocks — default 64, must be
  at least 1, and a set `disk_dir` must be an absolute path different
  from `engine.slot_dir`. `engine.slot_dir` is the RAM dir: the engine
  saves and restores only inside it (its `--slot-save-path`), which
  the deployed config points at tmpfs. `ram_cap_mb` (cards m7-2a..f)
  bounds the total RAM the snapshots may occupy — default 8192 MiB, 0
  means no cap, and a negative value is rejected by `Validate`; over
  the cap, the least recently used snapshots leave the RAM tier once
  their disk copy exists, and a snapshot of a task waiting on an
  approval is evicted before any less recently used one (the loop
  flags a job parked on an approval through its `SnapshotWaiting`
  hook, card m7-2e, and unflags it when the approval is decided).
- `compact_at` (cards m8-3a..e, M8.3) — the context tokens a
  long-lived job's conversation may reach before the tick compacts it;
  default 0 = off, and a negative value is rejected by `Validate`.
- `compact_keep` (cards m8-3a..e, M8.3) — the number of the most
  recent messages kept verbatim after a compaction; default 30, a
  negative value is rejected by `Validate`.
- `heartbeat_silence` (cards m8-4a, m8-4b) — how long a Quick or
  Normal op may stay silent before it is hung; default 5m, 0 turns the
  heartbeat watchdog off, and a negative value is rejected by
  `Validate`. A Long op is exempt from the watchdog (the stall rule,
  `timeouts.stall_minutes`, covers it).
- `loop_claim_poll` (card loopd-doorbell-claim) — the claim gate's poll
  fallback: loopd claims a task only on a dispatch doorbell, a finished
  task, or this timeout since the last claim; default 30s (the shipped
  `config/runtime.yaml` sets it explicitly), 0 claims on every step
  (the pre-gate behaviour, an escape hatch), and a negative value is
  rejected by `Validate`. See Purpose ("Claim gating") for the rule.
- `loop_claim_starve_after` — the starvation failover for Step's
  coexistence gates (`Store.LocalRunning`, `Store.LocalOutranksLoop`):
  a driver-loop job that has been ready, dependencies done, for longer
  than this is claimed or ticked even while a local job runs or a local
  job outranks the loop's queue; default 15m (well inside the
  task-runner harness's 45m card-round bound), 0 disables the failover,
  and a negative value is rejected by `Validate`. See Purpose
  ("Slot 0 is shared with agent-run") for the incident it bounds.
- `timeouts.stall_minutes` (cards m8-5a, m8-5d) — how long a Class
  Long op may make no progress before the runner's stall watchdog
  kills it; default 10, 0 turns the stall rule off (a Long op runs
  until it is cancelled), and a negative value is rejected by
  `Validate`. It applies to Class Long ops only — Quick and Normal ops
  are governed by `heartbeat_silence` (M8.4).
- `gpu_lease_capacity` (cards m8-4a, m8-4d, m8-4e) — how many NeedsGPU
  ops may run at once: the GPU ledger's unit count; default 1, 0 means
  NeedsGPU ops take no lease (no ledger is built), and a negative value
  is rejected by `Validate`.
- `repo_map` (M8.6, card m8-6f) — the repo map: `enabled` (default
  true) turns the child-brief map on — off, a child's brief is the
  packed brief alone (the `repo_map` tool stays registered and a call
  to it still answers from the mapper); `brief_tokens` (default 2000)
  is the token budget of the map a child brief carries and the
  default budget of the `repo_map` tool; `cache_dir` is where the
  mapper keeps its per-commit inventory cache — empty (the default)
  puts it under the job store root, `<store>/repo-map`, wired in
  `cmd/loopd` (Data).
- `routes:` (M9.4, cards m9-4a, m9-4f) — the router's routing table:
  a list of rules, each with a match side (`tags` — intersects the
  job's tags, or `keywords` — occur in the job's title+instructions,
  both case-insensitive; a rule needs at least one, `Validate`
  rejects an empty pair) and an action side (`capability`, `model`,
  `class`, `priority` — all optional; a `class` must be one of
  `fix`, `build`, `background`). The first rule that matches wins and
  only its non-empty action fields fill the decision. The default is
  no routes, so work falls through to the fast classifier and the
  default local model.
- `mcp.servers` (M9.5, cards m9-5b, m9-5e) — the list of local MCP
  servers loopd spawns as a client over stdio (Interfaces); each entry
  is `name` (the handle every advertised tool is prefixed with —
  non-empty, ASCII letters, digits, `-` and `_` only), `command` (the
  program to spawn, non-empty), `args` (the command's arguments) and
  `env` (extra environment variables in `KEY=VALUE` form; args and env
  may be empty). `Validate` rejects an empty name, a name with a
  character outside that set, an empty command and an `env` entry
  without an `=`. Default empty: no external servers are spawned, and
  a server that fails to spawn, handshake or `tools/list` is logged
  and skipped, never fatal. The server side (`POST /mcp`, Interfaces)
  needs no config.
- The `devices` section of the registry file (cards m6-5a, m6-5d) —
  one entry per device: `id`, `engine` (the engine type, e.g.
  `llama.cpp`), `endpoint` (e.g. `http://127.0.0.1:11435`) and `slots`
  (the device's slot count; the validator requires a non-empty
  endpoint, `slots >= 1` and unique ids). A local model names the
  device it runs on with the `device` field — a cloud model may not,
  and with the section present every local model must. loopd builds one
  engine (llama.cpp at the device's endpoint) and one slot manager per
  device (`devicesFromRegistry`); when the section is absent — or the
  registry file is unreadable, which the daemon logs and degrades to
  the same wiring — the legacy single-engine wiring stays unchanged.
- No compose profile since ELR-100 (M4.1h): it starts with plain
  `docker compose up -d`.
- `read_only: true` and `tmpfs: /tmp:exec` (card ELR-105, M4.2e; `exec`
  so `go test` can run the binary it builds there): the
  rootfs is read-only; the container writes only to the job store, the
  workspace root and the slot dir (the Data mounts) and to /tmp.
  `GOCACHE` and `GOMODCACHE` are pinned to /tmp so the in-container Go
  builds and tests keep working on the read-only rootfs.
- The bearer token file `~/.local/share/jarvis/secrets/loopd-token`
  (mode 0600) is bind-mounted read-only at `/run/loopd/token` — the
  default of `loopd.token_file`.
- `stop_grace_period: 70s` — `loopd.shutdown_grace_seconds` (default 60)
  plus 10s of headroom; raise it in compose if the grace is raised.
- `env_file: agent.env`, like the other agent services.
- `HOME: /home/agent` — the image has no passwd entry for uid 1001, so
  the runtime leaves HOME at "/" and `agentjob.DataDir()` (which reads
  $HOME) would resolve the job store to `/.local/share/jarvis` (card
  ELR-100: the container crash-looped on the lock's mkdir until HOME
  was pinned at the mount point).
- The jarvis CLIs a loop task calls inside the container (card ELR-133,
  M4.9d) read their config from env and files, names only:
  - `JARVIS_REPO_DIR` — the repo root the CLIs resolve paths against;
    pinned to the image workdir `/opt/jarvis` (the notes mount under
    it).
  - `JARVIS_AGENT_NOTES_DIR` — the notes dir `jarvis-notes` writes
    (`notes/agent`); pinned to the mount at `/opt/jarvis/notes/agent`.
  - `MEMORY_URL` — the vector graph `jarvis-notes` pushes to and the
    `memory_search` tool queries; the
    compose service (port 8101), not 127.0.0.1 (which is the
    container's own loopback). The name resolves only while loopd
    shares a network with the `memory` service — see Failure modes for
    the `epic-elr-1` project, which does not.
  - The Plane keys come from `env_file` (the agent env file, named only
    — no value in the compose file or the image); the Discord keys
    come from the discord env file mounted read-only at the CLI's
    default `$JARVIS_DISCORD_ENV` path under `~/.config/jarvis/`
    (the file does not live in the agent env file on this box).

## Data

- The job store (`~/.local/share/jarvis`), mounted into the container:
  the daemon reads and writes the job specs, states, ops, and message
  logs (ELR-8, ELR-9) through `agentjob.Open(agentjob.DataDir())`.
- The fix-memory file (cards l2-2-store, l2-5-deps, L2):
  `<store>/fix-memory.json` — a sibling of the `jobs/` directory — a
  JSON array of records, one per symptom the review loop has seen:
  `symptom` (the normalized reviewer reason), `fix` (the fix that
  worked, empty until one lands), `attempts` (the fixes that did not
  work, the newest five, each `{fix, at}`), `successes` / `fails`,
  `confidence` (0..1; a fresh record starts at 0.5) and `updated_at`.
  Written atomically (temp file plus rename, mode 0600) on every
  recorded outcome; the first save creates it, and a missing or empty
  file is an empty store, not an error. Opened only while
  `fix_memory_enabled` is on (Configuration).
- `loop.lock` in the store directory — the single-runtime flock
  (ELR-87) the daemon holds for its whole life; the kernel releases it
  when the process dies. The store's dead-claimer rule (card ELR-111,
  M4.4a) anchors on this file: `ClaimLoop` records a claim with
  `RanWith: loop` and PID 0 on purpose (container PIDs mean nothing on
  the host), and in `Claim` and `Recover` such a claim is dead exactly
  when nobody holds `loop.lock` — a non-blocking flock probe, never a
  PID — while every other claim keeps the `alive(PID)` rule unchanged.
  This rule is files mode's; the db modes reap expired leases instead
  (pgq-14 — a loop claim whose lease lapsed goes back to ready with a
  `lease_expired` event, and a loop claim with no lease is left alone as
  pre-switch; specs/jarvis-jobs.md, "Job leases, reaper and fencing").
- Runtime hold marker (card ELR-116, M4.5a): while the daemon has
  unfinished work it leaves `<store>/runtime.hold` (or the file at
  `$JARVIS_RUNTIME_HOLD_FILE`, when set) — `Loop.syncHold` writes it
  after every pass, on while any loop job is ready, claimed or running,
  off otherwise. A waiting job (parked on a child, an operation or an
  approval) does not hold — it does not touch slot 0 until it wakes to
  ready, and the next pass turns the marker back on. The marker holds
  only together with `loop.lock`: `agentjob.RuntimeHold` is true exactly
  when the marker exists AND the non-blocking probe finds `loop.lock`
  held, so a marker a crashed daemon left behind is no hold (the kernel
  released its flock). The hold yields to priority: while
  `Store.LocalOutranksLoop` says a ready local job comes before every
  ready or claimed loop job (band, then priority), `Step` claims and
  ticks nothing and `syncHold` takes the marker down, so agent-run can
  run it; the loop resumes when that job ends (`LocalRunning`). The
  starvation failover (`loop_claim_starve_after`) lifts both yields:
  a loop job ready past the threshold is claimed even while a local job
  runs or outranks the queue, marker down — the two runtimes then share
  the engine's parallel slots rather than idling each other out.
- Model suspend marker (card M6.2b): `<store>/suspended-models/<model>`
  — set by `Suspend`, cleared by `Resume`, written atomically (the
  content is the RFC3339 UTC set-time). A loopd restart in the middle
  of a brain swap does not forget the suspension: the daemon logs
  `model <id> is suspended; ticks are held` at startup and stays
  gated; the resume comes from the swap bracket, not from loopd
  (docs/runtime/suspend.md).
- Task reply queues `taskreplies.<job-id>` (card m6-4a): one per loop
  task that runs a capability op — created on demand by
  `EnsureTaskReplyQueue`, durable with the standard `jarvis.dlx`
  dead-letter args (a Result rejected or past its delivery budget lands
  on `dead` with a reason), and never bound to the `tasks` exchange —
  the capability worker reaches it by name through the request's
  `reply_to` property, so only the task's own consumer sees it. The
  loop keeps one consumer per task (`EnsureCapConsumer`, card m6-4b)
  that routes each Result to the waiting op (`deliverCapResults`), and
  a consumer that dies is restarted by the next call, so a broker
  hiccup cannot leave a task without its results.
- Picker split (card ELR-112, M4.4b): the daemon picks its own jobs with
  `Store.NextLoop` — the same Recover + SweepDeps + grouped ready walk as
  `NextExcluding` (plan pq-2: epic heads, round-robin by
  least-recently-served group, per-epic cap, `not_before` back-off),
  restricted to jobs whose spec driver is
  `loop`. `NextExcluding` (what `jarvis-jobs next` / agent-run poll)
  skips exactly those jobs, so one job can never be offered to both
  runtimes; a skipped loop job stays `ready` for the daemon.
- Finish write (card ELR-113, M4.4c): a finished loop job's state
  carries `summary` (the last reply, clipped to 500 chars), `pr_url`
  (the first `https://github.com/<owner>/<repo>/pull/<n>` in the task's
  messages, else empty), `ran_with: loop`, `finished_at` and
  `duration` — written through `Store.SetStatus`, the same call
  `jarvis-jobs finish` uses, so a finished task leaves its summary and
  PR link in the store.
- Queue explanation fields (ELR-53, M5.6c/d): `pin` on the job spec
  (job.json; `Pin int` — the owner's position in the ready order from
  `Store.SetPins`, `ids[0]` is 1; ignored for any job that is not
  ready, and cleared by `Store.Hold`), and `held` / `held_reason` on
  the state (state.json; `Held bool`, `HeldReason string` — set by
  `Store.Hold`, ready → parked with the owner's trimmed reason, and
  cleared by `Store.Release`, parked-held → ready).
- Router decision fields on the task spec (M9.4, cards m9-4f, m9-4g):
  a task's `capability` and `want_model` are filled by the router —
  at submit (`runtime/api/submit.go`, the routes table and the fast
  classifier, steps 2-3; the submitter's own explicit fields, step 1,
  win and are never overwritten) or at the first tick
  (`runtime/loop/tick.go`, step 4, the brain classify, persisted
  through `Store.SetRouting` — empty parts are no-ops). Empty means a
  plain model round on the runtime's default local model.
- Workspace root `/var/lib/jarvis/workspaces` (`workspace.root`,
  default): one of the three writable mounts (card ELR-105, M4.2e) —
  the bind mount that holds the task worktrees.
- Snapshot tiers (cards m7-1a..m7-1k): `/var/lib/jarvis/slots-ram`
  (`engine.slot_dir` in the deployed config; host
  `/dev/shm/jarvis-slots`, tmpfs) — the volatile RAM tier the engine
  saves and restores slot snapshots in (its `--slot-save-path`);
  `/var/lib/jarvis/slots` (`snapshot.disk_dir`) — the disk tier, the
  durable copy a write-behind goroutine copies there and fsyncs. The
  slot-dir mount dates from card ELR-105; M7.1 made it the RAM tier and
  added the disk tier. The RAM budget's eviction (card m7-2c) never
  removes a disk copy and never touches a snapshot the write-behind
  has not finished copying.
- The repo's notes dir (card ELR-133, M4.9d), mounted read-write at
  `/opt/jarvis/notes` (under the image workdir, so `JARVIS_REPO_DIR`
  and the hooks' relative `notes/` paths resolve to it): `jarvis-notes`
  writes `notes/agent/*.md` from inside the container and the hook
  scripts read `notes/conversations`. The kanban data dir
  (`<store>/kanban`, what `jarvis-kanban` reads and writes) needs no
  mount of its own — it rides on the job-store mount above.
- Task worktrees (ELR-104, M4.2d) under `workspaces/<jobID>` in the
  job-store directory — one per submitted task or store-claimed job,
  cut from `workspace.base` (`origin/main`) of the bare store at
  `LOOPD_REPO` since shared-mainline J3, created by `POST /v1/tasks`
  (and by the claim path) and removed again when the submit fails
  after the create. The worktree registrations live in the store's
  `worktrees/` directory; a job's commits write objects into the store.
  The task-runner's own epic/task trees ride a second store mount,
  `/var/lib/jarvis/trees` (J4), at the same absolute path the runner
  sends as the external `workspace`; the old checkout mount
  (`/home/agent/ai-agent-build`, card m9-3b) is gone since J4 moved
  the card trees there.
- Repo-map cache (M8.6, card m8-6f): `<store>/repo-map` (the
  `repo_map.cache_dir` empty, the default) — the mapper's per-commit
  inventory cache: one JSON inventory per root plus git HEAD commit.
  A map at the same commit reads the cache and skips the walk; a new
  commit re-walks once; a non-git root is mapped but never cached, and
  a failed cache write is ignored — the map still goes out.
- Approval requests the loop parks for the owner live under the job's
  `approvals/` directory in the job store — one JSON per request,
  pending until decided or expired (card ELR-107); a recorded decision
  is acted on by the loop (card ELR-108). The sweep (card ELR-110)
  reminds once at `approval_remind_minutes` and expires at
  `approval_expiry_hours`; the records survive a restart, where the
  jobs wait on the approvals holding no slot.
- Restart survival (decision, card ELR-100, M4.1h; realized by card
  M8.5c): operations do NOT survive a container restart — the children
  die with the container. At the next start Recover restarts a running
  op of a tool whose spec is Resumable (the download) through the
  normal start path, and it continues from its on-disk state — the
  download picks up at its partial `<path>.part` file — while every
  other op keeps the adopt-or-lost path (a known PID whose process is
  alive is adopted by a watcher, a missing or dead PID is reported
  lost), and the deploy guard (card ELR-99) refuses a restart while
  ops run. There is no separate loop-ops container in M4.
- No other state: the loop's metrics registry is in-process and resets
  on restart.

## Deploy

    scripts/install_loopd.sh [--force]

The script does no repo refresh (shared-mainline J3): the worktrees are
cut from the bare store at `LOOPD_REPO`, and `jarvis-repo-refresh.timer`
on the host owns its freshness (`jarvis-worktree ensure` bootstraps the
store). It installs the RAM tier's
tmpfiles entry —
`config/tmpfiles.d/jarvis-slots.conf` into `/etc/tmpfiles.d/`, then
`systemd-tmpfiles --create` (card m7-1j) — and exits 1 unless
`/dev/shm/jarvis-slots` is agent-owned after; it then builds the image
and runs `docker compose --profile loop build loopd && docker compose
--profile loop up -d loopd`, and waits for `/healthz` — the
`--profile loop` flags are inert since the service lost its profile
(ELR-100); the plain equivalent is `docker compose build loopd &&
docker compose up -d loopd`. The deploy
guard (ELR-99, M4.1g) runs first: it asks the running daemon
`GET /v1/state` (token from `$LOOPD_TOKEN_FILE`, default
`/run/loopd/token`; address `$LOOPD_API_URL`, default
`http://127.0.0.1:9110`) and exits 1 with the running ops when
`running_ops` is not empty, unless `--force` is given (which names the
ops and goes ahead). When the daemon is not reachable — or the token
file is missing, so it cannot be up — the install proceeds.
On the box the compose service mounts `config/runtime.yaml` (slots
`[0, 1]`, `chat_slot` 1; the cutover of 2026-12-10 sets
`engine.vllm_url` `http://jarvis-engine:8080` — Strata listens on 8080
inside the container, the host's 11434 mapping is loopback-only — with
`engine.vllm_api_key_file` `/opt/strata-key/strata-api-key`, a read-only
mount of `/var/lib/jarvis/engine`, the same source the chat service uses;
`workspace.base` `origin/main`; `instruction_files` `docs/agent-loop.md`,
resolved against the image workdir where `./docs` is mounted read-only at
`/opt/jarvis/docs`; `memory.lock_weights` false, since Strata is not
declared `engine.mlock`; `secrets.dir`/`key_file` under the writable
job-store mount `~/.local/share/jarvis`, not the read-only rootfs)
at `/etc/jarvis/runtime.yaml` via `LOOPD_CONFIG`, the model registry
`config/models.yaml` at `/etc/jarvis/models.yaml` via `LOOPD_MODELS_FILE`,
`RABBITMQ_URL` from the compose `env_file`
`/home/agent/.config/jarvis/rabbitmq.env` — never inline in the compose
file (the capability client's only broker setting; unset it dials
localhost and the tool is off), and the line `loopd: primary engine (openai-compatible) at
http://jarvis-engine:8080 with 2 slot(s), chat slot 1` at start (the
`engine igpu at ...` line is only the review engine), and the shared
mainline store `/var/lib/jarvis/repos` read-write at the same absolute
path `LOOPD_REPO` names (`/var/lib/jarvis/repos/ai-agent-build.git`,
shared-mainline J3) so task branches can be cut from the store; the
working checkout `/home/agent/ai-agent-build` stays mounted for the
task-runner's card worktrees until J4. A `safe.directory` through
`GIT_CONFIG_*` trusts both paths. Bring it up in the `ai-agent-build` compose project
(`COMPOSE_PROJECT_NAME=ai-agent-build`), so it shares a network with
the engine, chat and voice. Gate: `docs/runtime/gate-chat.md`.
Before the first `up`, the writable mount sources must exist on the
host owned by the agent user (`/var/lib/jarvis/workspaces`,
`/var/lib/jarvis/slots`, and `/dev/shm/jarvis-slots` — the tmpfiles
entry above is what creates the last one): Docker creates a missing
bind source root-owned, which the container's uid 1001 cannot write.

## Verify live

    docker compose build loopd && docker compose up -d loopd
    curl http://127.0.0.1:9110/healthz          # → ok
    curl http://127.0.0.1:9110/metrics          # → 200, the loop's series
    curl -s http://127.0.0.1:9110/metrics | grep '^loopd_snapshot'
                                              # → the tier series (present
                                                # when snapshot.disk_dir is
                                                # set): loopd_snapshot_tier_restores_total{tier=ram|disk},
                                                # loopd_snapshot_tier_misses_total,
                                                # loopd_snapshot_writebehind_copied_total,
                                                # loopd_snapshot_writebehind_errors_total,
                                                # loopd_snapshot_writebehind_pending,
                                                # and the RAM budget series
                                                # (cards m7-2a..f):
                                                # loopd_snapshot_ram_usage_bytes,
                                                # loopd_snapshot_ram_cap_bytes,
                                                # loopd_snapshot_ram_evictions_total,
                                                # loopd_snapshot_ram_evictions_waiting_total
    curl http://127.0.0.1:9110/v1/state         # → 401 {"error":"unauthorized"}
    curl -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/state         # → 200 {"draining":false,...}
    curl -s -H "Authorization: Bearer $(cat /run/loopd/token)" \
         -H 'Content-Type: application/json' \
         -d '{"messages":[{"role":"user","content":"hello"}],"stream":false}' \
         http://127.0.0.1:9110/v1/chat
                                              # → 200, the OpenAI
                                              #   chat.completion JSON (id,
                                              #   choices[0].message, usage) —
                                              #   "chat is busy" + Retry-After: 2
                                              #   when no slot in chat_wait_ms
    # Cutover (2026-12-10): the loop-jobs switch. With
    # /home/agent/.config/jarvis/loop-jobs present (the chat container
    # mounts ~/.config/jarvis), a Discord !build stores driver "loop"
    # and loopd claims it: the job's spec carries a worktree under
    # <DataDir>/workspaces (in the container
    # /home/agent/.local/share/jarvis/workspaces) cut from origin/main
    # (workspace.base) of the bare store, and its tick prompt opens
    # with docs/agent-loop.md (instruction_files).
    # Removing the file rolls chat back to driver "local" — agent-run,
    # the fallback path, stays up and takes it. The two runtimes never
    # take the same job (Store.NextLoop vs NextExcluding).
    # Shared-mainline J3 (2026-12-10): a throwaway POST /v1/tasks gets a
    # worktree cut from the store at origin/main — check the base and
    # the store registration, then cancel and remove it:
    TOK=$(cat /run/loopd/token)
    curl -s -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
         -d '{"title":"j3-probe","instructions":"reply OK and finish"}' \
         http://127.0.0.1:9110/v1/tasks          # → 201 {"id":"task-..."}
    git -C /var/lib/jarvis/repos/ai-agent-build.git worktree list | grep "$ID"
                                              # → the tree under
                                              #   /home/agent/.local/share/jarvis/workspaces/<id>
    git -C /home/agent/.local/share/jarvis/workspaces/$ID rev-parse --abbrev-ref HEAD
                                              # → loop/<id>; its tip ==
                                              #   the store's origin/main
    git -C /var/lib/jarvis/repos/ai-agent-build.git worktree remove \
         /home/agent/.local/share/jarvis/workspaces/$ID   # release the tree
    curl -s -X POST -H "Authorization: Bearer $TOK" \
         http://127.0.0.1:9110/v1/tasks/$ID/cancel        # then cancel the job
    docker exec jarvis-loopd curl -s -o /dev/null -w '%{http_code}' \
         http://127.0.0.1:9110/ui/              # → 200, the Overview page
    docker exec jarvis-loopd curl -s http://127.0.0.1:9110/ui/ \
         | grep -o 'id="[a-z]*"' | sort -u      # → the five Overview
                                                #   sections: alerts models
                                                #   next slots waiting
    docker exec jarvis-loopd curl -s -o /dev/null -w '%{http_code}' \
         -H "X-Forwarded-For: 111.1.2.27" \
         http://127.0.0.1:9110/ui/              # → 403, loopback only
    curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:9110/ui/
                                                # → 403 on the host: the
                                                #   published-port mapping
                                                #   presents the host as the
                                                #   bridge IP, not 127.0.0.1
                                                #   (the pages are
                                                #   reachable from the box's
                                                #   own netns only — the
                                                #   container's — until the
                                                #   guard gains a
                                                #   trusted-proxy rule)
    docker cp scripts/loopd-image-check.sh jarvis-loopd:/tmp/
    docker exec jarvis-loopd bash /tmp/loopd-image-check.sh
                                              # one line per capability: ok/MISSING
    docker exec jarvis-loopd sh -c 'touch /etc/x'
                                              # must FAIL: read-only rootfs
    docker exec jarvis-loopd sh -c \
      'touch /var/lib/jarvis/workspaces/x && rm /var/lib/jarvis/workspaces/x'
                                              # must work: writable worktree mount
    docker logs --tail 20 jarvis-loopd          # loopd listening on :9110
    docker logs jarvis-loopd | grep "discord approver"
                                              # only when discord.approver is
                                              # on: "discord approver on (port 9110)"
    # The jarvis CLIs from inside the container (card ELR-133, M4.9d) —
    # the workdir is /opt/jarvis, so the hooks run by relative path:
    docker exec jarvis-loopd jarvis-notes add system "m4-9d probe"
                                              # appends the line to
                                              # notes/agent/system.md on the
                                              # host (remove the probe line
                                              # by hand afterwards)
    docker exec jarvis-loopd jarvis-kanban --help
    docker exec jarvis-loopd jarvis-board item ELR-1
                                              # prints the item's one-line
                                              # summary with state
    docker exec jarvis-loopd bash scripts/notes-stop-hook.sh </dev/null
                                              # runs (empty stdin → exit 0)
    docker exec jarvis-loopd jarvis-discord --help
                                              # no send is made; --help is
                                              # enough
    # The queue gate (card m5-6q) — the M5.6 live check: the repo
    # script is not in the image, hence the docker cp. It runs inside
    # the loopd container, reads the token from the mounted token file
    # (never printed), submits three gate tasks (gate-a/-b/-c, class
    # build) and keeps them ready, checks GET /v1/queue shows all
    # three with a non-empty reason, pins the order [c, a, b] via
    # POST /v1/queue/order and checks c's reason starts 'pinned at
    # position 1', holds b (it leaves the queue and appears in the
    # backlog kind held) and releases it (back), reclasses gate-a to
    # fix and clears the pins (gate-a is position 1 with a 'fix
    # priority' reason), checks the /ui/queue page shows the tasks and
    # the backlog, cancels the three tasks — one 'ok <step>' line per
    # step and the final line 'queue-gate: PASS'; it exits 2 with
    # 'cannot run: <why>' when the queue is not idle at start
    docker cp scripts/queue-gate.sh jarvis-loopd:/tmp/
    docker exec jarvis-loopd bash /tmp/queue-gate.sh
    # Model suspend (card m6-2n) — the M6.2 live check: suspend the
    # model the loop drives, read the state, resume; the parked jobs
    # come back ready, the warm slots are snapshotted and erased
    curl -s -X POST -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/models/brain/suspend
                                              # → 200 {"parked":[...],
    #                                                 "preempted":"",
    #                                                 "snapshots":[...]}
    curl -s -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/models/brain/state
                                              # → 200 {"id":"brain",
    #                                                 "suspended":true}
    curl -s -X POST -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/models/brain/resume
                                              # → 200 {"released":[...],
    #                                                 "still_waiting":[]}
    curl -s -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/models/brain/state
                                              # → 200 {"id":"brain",
    #                                                 "suspended":false}

The API is loopback-only (published on 127.0.0.1:9110): the verify
commands run on the box itself; from other machines the port is not
reachable. The image-check script is not in the image (the report on
card ELR-100), hence the docker cp.

The review loop's live gate is card **L1.11 (l1-11-live-gate)**: on
the deployed loopd with `review_enabled: true` and an `engines` entry
for the iGPU helper (`url http://127.0.0.1:11435`, `slots [0]`) named
by `review_model` — or, when the iGPU engine is not healthy, no
`review_model` and the review on the primary, said so in the record —
POST a small real build task with an acceptance command and watch it
go done → its `review` child appear in the store with the right parent
and tags → the review tick on the review engine → the verdict land; a
`request_changes` verdict is followed through its fix child to the
next review round. The record lands in `docs/runtime/measurements.md`
under `## L1 review loop gate`: the task id, each review id, the
engine used per round, the verdict, and the seconds from task done to
verdict. Until that gate runs, the review loop is verified by the
unit tests in `runtime/loop` (review.go, review_test.go) and
`runtime/config`, not live.

The vllm backend (card vllm-backend) is verified live against Strata
from inside the loopd network, without touching either running
container: build a throwaway probe that drives `runtime/engine/vllm`
(Health, Info, SaveSlot, a small Chat) and run it in a one-shot
container on the compose network with the key file mounted read-only:

    CGO_ENABLED=0 go build -o /tmp/strata-probe <throwaway probe package>
    docker run --rm --network ai-agent-build_default \
      --entrypoint /probe -v /tmp/strata-probe:/probe:ro \
      -v /var/lib/jarvis/engine/strata-api-key:/key:ro jarvis/loopd:local \
      -url http://jarvis-engine:8080 -keyfile /key

Strata listens on **8080** inside the container; the host's 127.0.0.1:11434
is the published mapping (the URL the host-side tools use), so
container-to-container the base URL is `http://jarvis-engine:8080` —
`:11434` there is connection refused.

Expect: Health ok (keyless), Info lists the served model, SaveSlot
fails with `ErrNoSlotSave` (the degradation the slot manager now
enforces), Chat streams a reply with `reasoning_content` deltas
ignored. Never print the key.

## Failure modes

- Broker-down at boot left loopd degraded for hours (2026-12-17, ~02:05
  PST stack restart). loopd's container came up before RabbitMQ
  accepted connections; the one-shot `queue.NewConn()` failed, and the
  old code logged "broker unavailable, capability tool off until
  restart" and stayed that way: capability tool off (loop tasks could
  not submit cap.* work — including GPU capabilities, while the GPU
  workers sat idle), durable loop.events publisher and consumer off
  (backlog grew to ~1800), plane.inbound consumer off. Fixed: the dial
  retries every 5s up to `LOOPD_BROKER_WAIT` (default 180s), and
  compose holds loopd behind rabbitmq's healthcheck. Check after a
  stack restart: no "broker unavailable" in `docker logs jarvis-loopd`,
  and a consumer on `loop.events` (`rabbitmqctl list_consumers`).
- Broker unreachable at start, or a doorbell consumer dies
  (card loopd-doorbell-claim): loopd stays up — the gate is built
  listener-less (no broker) or logs `loopd: claim gate
  dispatch.<key>: … (retrying)` every 5 s. In both cases claims still
  happen on the `loop_claim_poll` timeout (default 30s) and on finished
  tasks, so a lost doorbell costs at most a late claim — doorbells are
  signals, the store stays the source of truth (the dispatch contract's
  own guarantee).
- **The 5 s retry does NOT re-dial, so a broker restart kills the
  doorbell for the life of the process (measured 2026-12-21).** The
  retry re-enters `ClaimGate.consume`, which opens a channel on the same
  `*queue.Conn` captured once at `NewClaimGate` (`runtime/loop/claim.go`
  `listen`/`consume`). An AMQP channel belongs to its connection: once
  the broker restarts, every channel on that connection is dead and no
  new one can be opened on it, so each attempt fails identically with
  `declare exchange: Exception (504) Reason: "channel/connection is not
  open"` and the loop never recovers. Observed live: jarvis-rabbitmq
  restarted 14:58:50Z, loopd logged that error every 5 s for the next
  1 h 30 m and counting — 2172 lines, zero recoveries — while the
  broker itself was healthy and switchboard/task-runner/plane-bridge had
  all reconnected. Only a `docker restart jarvis-loopd` clears it.
  Claims were still expected to fall back to `loop_claim_poll` per the
  entry above; that fallback was **not** verified end-to-end this round,
  so do not read "loopd is fine, it just logs" — check
  `rabbitmqctl list_consumers` for the `dispatch.loop.*` doorbells
  after any broker restart, and restart loopd if they are absent.
- agent-run starved behind parked loop jobs (2026-12-12, ~18:47 to
  the fix). Two loopctl benchmark jobs from that morning each had a fix
  side-task parked `waiting` on a `read_file` op stuck in
  `awaiting_approval` (no one approves); the hold counted waiting jobs,
  so `runtime.hold` stayed on and `jarvis-jobs next` skipped every local
  job ("the loop runtime has unfinished tasks") while agent-run logged
  "queue empty, idle-polling". Fixed: only ready, claimed and running
  loop jobs hold. Check: `jarvis-jobs next` prints no such skip while
  loop jobs are only waiting.
- Every loop job stuck and agent-run starved (2026-12-12, ~13:10 to the
  fix). The iGPU engine (`review_model: igpu`) runs without
  `--slot-save-path`, so `POST /slots/0` answered 501 while the
  llama.cpp client claimed `Caps().SlotSave` true: each step that
  evicted or restored on it failed (`loopd: step: POST /slots/0: HTTP
  501`) and backed off. The loop jobs stayed ready, so `runtime.hold`
  never dropped and `jarvis-jobs next` skipped every local job ("the
  loop runtime has unfinished tasks"). Fixed: the client latches
  SlotSave off on the first 501 (`llamacpp.ErrNoSlotSave`) and the
  slot manager re-prefills. A log line with that 501 now appears at
  most once per engine per loopd start.
- Reset agent-run's host rounds to ready mid-round (2026-11-29 to
  11-30, fixed by RecoverLoopClaims). `NextLoop` and `ListReadyLoop` ran
  a full `Store.Recover`; inside the container the PID of every host
  round is invisible, so each running agent-run job looked dead and went
  back to ready. The round's finish read that as a `!restart`, so
  agent-run ran the finished job again: ELR-135 ran about 65 times on
  sonnet, ELR-136 and ELR-137 several times. loopd now recovers only its
  own claims (`RanWith == loop`); host claims are recovered on the host.
- The deploy guard (ELR-99): `scripts/install_loopd.sh` exits 1 with
  the running ops while `running_ops` is not empty; that is the guard
  working — drain first (`loopctl drain --wait 10m`) or pass `--force`.
- The store missing or its `origin/main` stale (shared-mainline J3):
  worktree creation fails — `POST /v1/tasks` answers 500 and a
  store-claimed job stays claimed and unticked — when
  `/var/lib/jarvis/repos/ai-agent-build.git` is gone (bootstrap with
  `jarvis-worktree ensure ai-agent-build`) or the refresher timer has
  stopped (`systemctl status jarvis-repo-refresh.timer`; jobs then cut
  from an old mainline, not a broken one). Do not point `LOOPD_REPO`
  back at a `--mirror` clone: a mirror fetch `--prune` deletes local
  worker branches even while checked out (J1's probe, 2026-12-10).
- An unusable token file (missing, empty, or group/other readable —
  `mode & 0o077` != 0, ELR-93) makes the daemon fail to start: `run`
  returns before the listener opens (card ELR-98).
- Another runtime holds `loop.lock` (ELR-87): the daemon prints the
  holder and exits 3 without serving anything.
- SIGTERM with a tick or ops still running at the grace deadline: the
  daemon exits 0 anyway and names what is still running in the log line
  (`shutdown deadline reached; still running: ...`); the ops are
  adopted or reported lost on the next start (ELR-90 — a running op of
  a Resumable tool is restarted instead, card M8.5c).
- A hard restart (crash, or a forced redeploy): the running ops die
  with the container — there is no loop-ops container (decision, card
  ELR-100). At the next start Recover restarts a running op of a
  Resumable tool (the download) and it continues from its on-disk
  state (the partial file); every other op is adopted or reported
  lost (card M8.5c), and the deploy guard (ELR-99) refuses a graceful
  restart while ops run.
- The `/ui/` pages show 502 when loopd's API is down: the shell's HTTP
  client reads the API through the daemon's own loopback address, and a
  failed fetch renders the one-line 502 page instead of the overview.
  The pages are loopback only until login exists (card ELR-129).
- A listed instruction file missing when a task's prompt is first
  built (card ELR-130): `runtime/instructions.Load` errors naming the
  file and the tick fails — a missing workdir CLAUDE.md or AGENTS.md is
  not an error.
- A `Stop` hook that never lets go (card ELR-132): after
  `max_stop_blocks` consecutive blocks the task is finished as failed
  with the hook's last reason in its error — a hook that always blocks
  cannot loop a task forever.
- An ambiguous work item costs one extra engine call (card m9-4g):
  when steps 1-3 left capability and model empty, the first tick asks
  the brain (the fixed classify prompt, the capability catalog and the
  job's title+instructions) in the job's own slot, between mark-Running
  and the task's ask; the slot is erased afterwards whatever the answer
  returned — it holds the classify conversation, not the task's, and
  the task round must start clean.
- A failed or unparseable classify reply is not a failure (card
  m9-4g): the spec stays untouched and the job runs on the default
  local model, class build — the router is a hint, not a gate, and the
  tick proceeds.
- `jarvis-notes` run inside the container cannot reach the vector
  graph while loopd runs in a different compose project than
  `memory` (card ELR-133, live check 2026-11-29): `epic-elr-1` has its
  own network, so `http://memory:8101` fails name resolution. The push
  is non-fatal — the note still lands on the host notes mount and the
  host's 15-minute reindex picks it up.
- A chat with no free slot within `chat_wait_ms` (default 15 s):
  `POST /v1/chat` answers 503 `{"error":"chat is busy"}` with
  `Retry-After: 2` — the request is not queued behind the wait.
- An engine failure mid-chat: 502 `{"error":"engine: <msg>"}` before
  the first byte (or one `{"error":{"message":...}}` event, then
  `[DONE]`, after the stream has started) — the slot goes back empty
  so the next chat does not trust a half-written cache (card m5-5h).
- A preempted build: the victim tick is cancelled in its model round —
  its partial reply is discarded, the slot returns with the pre-tick
  token count, and the job goes back to ready to resume from its warm
  slot or saved snapshot; each preemption is one `chat.preempt` event
  and one `jarvis_loop_chat_preempt_total` count (card m5-5e).
- A suspend that cannot stop the tick (card M6.2e): the tick does not
  end in the grace plus the 5 s post-preemption wait, and the API
  answers 504 `loop: tick did not stop` — the marker stays set, the
  next Step parks everything ready, and a retry of the suspend
  continues where this one left off (docs/runtime/suspend.md).
- A loopd restart in the middle of a brain swap: the suspend marker is
  on disk, so the daemon comes back already gated (it logs `model <id>
  is suspended; ticks are held`) and stays suspended — the resume
  comes from the swap bracket, not from loopd.
- A job left waiting on the model without the marker (a crash after
  the clear): the next `Resume` releases it — resuming a model that is
  not suspended is not an error; its sweep runs with or without the
  marker.
- A device's endpoint is down (cards m6-5b, m6-5d): the ticks on that
  device fail at the engine error — the job gets the
  `[runtime] your last reply could not be used: ...` note and goes
  back to ready, where it parks and retries while the device is down.
- A claim-path worktree that cannot be cut (cutover): the job stays
  claimed and unticked — `ClaimNext` returns the error, the next claim
  takes the following ready job, and the startup Recover adopts the
  stranded one. A `loop/<id>` branch already checked out elsewhere
  (workspace.ErrBranchInUse) fails the same way; finish or stop the
  other holder, then restart loopd.
- The loop-jobs switch left on while loopd is down: chat-queued jobs
  store driver "loop" and no runtime takes them (agent-run skips loop
  jobs, loopd is not running). Rollback is `rm
  ~/.config/jarvis/loop-jobs` plus `jarvis-jobs requeue -driver local
  <id>` for the stranded jobs — or bring loopd back up.
  The other devices are unaffected: they have their own engines and
  slots, so their tasks keep ticking.
- A model whose device is unknown (card m6-5b): the model's registry
  entry names a device the loop did not build (the registry and the
  running wiring disagree), so the tick silently falls back to the
  loop's own engine and slots — a registry/config mismatch to fix in
  `config/models.yaml` (or the deploy), not a routing feature.
- A capability op whose Result never comes (card m6-4b): the op fails
  at the 2-hour envelope deadline with `timeout` ("capability deadline
  passed") — the task sees the error in its tool message and can retry
  the op or report it; the deadline and a late Result race for the same
  registration and only one completes the op.
- A stale capability Result (card m6-4b): a Result whose op already
  finished, timed out or was cancelled is dropped and acked — the
  waiter is registered once per op, and the first delivery (a real
  Result or the deadline) removes it, so a late copy or a redelivery
  cannot complete the op twice.
- A loopd restart with a capability op running (card m6-4e): the op
  has no process to adopt — the Result is already on the durable
  `taskreplies.<job-id>` queue, so Recover re-establishes the task's
  consumer and re-attaches the waiter, bounded by the op's recorded
  deadline; a broker that is down at the restart is not a recovery
  failure — the waiter still stands and the op re-attaches on the next
  restart.
- A capability that needs the brain out (cards m6-4c, m6-4f): the
  window controller opens the swap bracket on the cap queue depth
  (`internal/resources.DecideWindow`), and rule 3 holds because a loop
  task is not a local round — so the op waits through the bracket: it
  is Long, the task's model call is suspended around it (M6.2/M6.3),
  and the Result lands on `taskreplies.<job-id>` when the worker
  finishes, with the brain back.
- A reboot empties the RAM tier: `/dev/shm/jarvis-slots` is tmpfs, so
  the snapshots in it are gone; a restore of one of them then reads the
  disk copy (`loopd_snapshot_tier_restores_total{tier=disk}`), and at
  start loopd logs how many disk names are missing from RAM (`loopd:
  snapshot tiers: ram=... disk=... on disk but not in RAM: N`).
- A write-behind lag or a failed copy
  (`loopd_snapshot_writebehind_errors_total`): the snapshot exists only
  in RAM until the copy lands — a reboot in between loses it, and the
  task that needs it re-prefills (a snapshot in neither tier is a miss,
  not an error).
- A full write-behind queue (`snapshot.write_behind_queue`, default
  64): writing a new snapshot drops the oldest queued name — a later
  save of the same name re-queues it, so it is copied once the queue
  drains.
- A missing RAM dir (`engine.slot_dir`): the tier store's build errors
  and loopd refuses to start (a build error is fatal at start) — the
  tmpfiles entry (Deploy) is what makes `/dev/shm/jarvis-slots` exist
  before the first up.
- RAM over the cap with nothing evictable (every snapshot still being
  copied, card m7-2c): the eviction pass stops — no name has a
  finished disk copy yet, and a name with a copy in flight is not a
  candidate — and the RAM tier sits over the cap until the copies
  land; each finished copy re-runs the pass, which then evicts down
  to the cap.
- A task waiting on an approval loses its snapshot from the RAM tier
  (cards m7-2c, m7-2e): by design — the waiting flag is evicted before
  any less recently used one, and it restores from disk when the
  approval is decided, so nothing is lost.
- A long-lived job whose log is shorter than the keep window
  (cards m8-3d, m8-3e): the split point is 0 — the keep window reaches
  the front of the log — so there is nothing to summarize yet: the tick
  leaves the log alone and compaction waits until the job has grown
  past it.
- A failed compaction summary round (card m8-3e): the error is returned
  before the log is rewritten, the tick rolls the job back to ready,
  and the next tick retries on the same log — compaction is idempotent:
  the log is either untouched or fully rewritten, and the snapshot and
  warm slot are invalidated only after the summary succeeded.
- A Quick or Normal op that is silent for `heartbeat_silence` (default
  5m) is hung (cards m8-4b, m8-4g): the runner's watchdog cancels the
  op's context, the op's process group is killed, and the op ends as a
  `timeout` with the error `hung: no output for <duration>` (5m0s at
  the default). Long ops are exempt from the watchdog (the stall rule,
  `timeouts.stall_minutes`, covers them).
- A Class Long op that makes no progress for `timeouts.stall_minutes`
  (default 10) is stalled (cards m8-5a, m8-5d): the runner's stall
  watchdog — a per-op timer armed at start and re-armed on every
  progress tick — cancels the op and it ends as a `timeout` with the
  error `stalled: no progress for <duration>` (10m0s at the default).
  A Long op that keeps making progress runs as long as it takes — it
  has no duration deadline — and a user cancel that lands first still
  reports `cancelled`; `stall_minutes: 0` turns the rule off (the
  Long op runs until it is cancelled).
- A timeout — the op's deadline or a hung op (cards m8-4b, m8-4c) —
  kills the op's process group: the command runs in its own group, so
  the whole tree dies, not just the shell. The result carries a short
  output — the last 500 runes plus the pointer `[truncated; full output
  in <op log>]`, since the full output was already streamed to the op
  log — and every non-timeout result keeps its output whole.
- A cancel cascades to the task tree (card m8-4f): `POST
  /v1/tasks/{id}/cancel` cancels the job's running ops and takes the
  job to its then-state, and the same cancel walks the descendants
  breadth-first, landing every one of them in the same then-state; a
  descendant already stopped or finished is left alone, so a cancel
  that lands after a clean finish touches nothing.
- A NeedsGPU op waits for a ledger lease before it starts (cards
  m8-4d, m8-4e, m8-4g): with the GPU ledger at its capacity (default 1)
  it blocks in FIFO wait order — a newcomer cannot jump the queue — and
  it never runs without the lease; the unit is returned when the op
  ends, after its result is computed and before its done callback, so
  the unit frees even if the callback blocks.
- A repo map that cannot be built (M8.6): the map is best-effort — a
  failed or empty map is skipped, the child's brief is the packed
  brief alone, and the spawn goes on; a spawn never fails on the map
  (card m8-6e). The `repo_map` tool answers the same failure as its
  normal failed op result (one-line error, card m8-6d).
- The review engine down (card l1-6-review-engine): a review child
  ticks on the engine `review_model` names only while that engine's
  `Health` reports it serving; down or unhealthy, the review child
  ticks on the primary engine and slots instead — the review still
  runs, just not on the model the owner named. A `review_model` that
  names no `engines` entry never starts: `Validate` rejects it.
- A reviewer with no valid VERDICT line (card l1-5-verdict): a missing
  line, or one whose kind is not approve / request_changes / escalate,
  settles as `escalate` with the reason `no valid VERDICT line in the
  reviewer's final message` — the loop publishes `review.escalated`,
  stops for the root (no task status changes, nothing re-queues) and
  the owner is DM'd by the approver when it runs.
- A loopd restart between a task's done and its review being queued
  (card l1-4-queue-review): the startup Recover runs the done hook
  over every recovered job whose status is Done, and the queueing is
  idempotent — the review child is queued on the next start, and a
  redelivered done while one is already queued changes nothing, so
  the review is never lost and never doubled.
- A corrupt or unreadable `fix-memory.json` (cards l2-2, l2-6, l2-7,
  L2): `Load` errors and the two memory paths degrade differently. An
  approve or escalate settlement swallows the outcome-note error — the
  review settles as usual and the loop keeps running without memory.
  A `request_changes` settlement fails the tick like any other step
  error: the fix child is not queued, the job stays done, the daemon
  logs the step error and keeps running, and the done hook is retried
  by Recover after a restart — so the settlement goes through once the
  file is repaired or deleted. A failed run never writes: a save
  happens only after a successful load, so a corrupt file is never
  silently overwritten; it stays until it is repaired or deleted, and
  deleting it resets the memory to empty (a missing file is not an
  error).
- The vllm backend (card vllm-backend): a 401 on any engine route means
  the Bearer key is missing or wrong — check `engine.vllm_api_key_file`
  points at a readable file with the server's current key (Strata's
  lives at `/var/lib/jarvis/engine/strata-api-key`); the overview
  reports it as the usual "engine unreachable" alert. A missing key
  file fails the daemon at startup rather than serving anonymous
  requests. A snapshot reference left by a llama.cpp run is not an
  error on a vllm-backed engine: Acquire drops it and re-prefills
  (`Caps().SlotSave` false), so a Strata-driven loopd never fails an
  Acquire with `ErrNoSlotSave`. A very small `max_tokens` on a thinking
  model can be consumed entirely by reasoning deltas: the reply parses
  as empty (the chunk parser ignores `reasoning_content`) — not a
  backend failure; give chat requests a realistic completion budget.
