# Event-driven work: queues and flow

The worker queues (voice/fix/image/coding/background, jobs.gpu/cpu/igpu)
move *jobs* from the scheduler to a model. **Flow queues** (`flow.<name>`)
are the event-driven channel between models *across rounds*: one round
publishes a job to a flow queue, finishes; another model does the work and
publishes the result back; the first model's next round consumes it and
continues. **Mailboxes** (`agent.<name>.inbox`) are the direct-message
channel between agent identities ([Mailboxes](#mailboxes-agent-to-agent)).
[Queues](#queues) is the full topology in one place.

> **Status (2026-11-16):** the event-driven brain plan is complete — all
> 38 tasks (EVB-1 through EVB-38) are shipped; this document is its
> as-built record. The last task is the synchronous `call`
> ([CLI](#cli)).

## Queues

Everything lives on vhost `/`: three durable exchanges and the queue
families below. Every queue is durable; the only transient queues are the
temporary auto-delete ones the CLI creates to `tail` an exchange.
Everything lives on vhost `/`: four durable exchanges (`tasks`,
`events`, `dispatch`, `jarvis.dlx`) and the queue families below. Every
queue is durable; the only transient queues are the temporary auto-delete
ones the CLI creates to `tail` an exchange.

| Queue | Purpose | Owner — declares / consumes | Priority | DLX |
|---|---|---|---|---|
| `tasks` (topic) | the job exchange — every queue below binds it under `<name>.#` and receives at `<name>.default` | `definitions.json` + every `queue.Conn` (idempotent) | — | — |
| `voice` | voice conversations; must always get an answer (invariant 6) | worker (`internal/queue.Consumer`) | 10 | — |
| `fix` | hot-fix jobs; the scheduler drains it right after voice | worker | — | — |
| `image` | photo generation requests; the worker re-ingests them as `photo`-tagged agent jobs, so the swap window runs them as code (`docs/brain-swap.md`) | worker | 10 | — |
| `coding` | coding jobs to the model | worker | 5 | — |
| `background` | everything else; `plan_epic` jobs ride here at priority 10 (`PlanEpicPriority`) so plans queue ahead of the rest | worker | 10 | — |
| `jobs.gpu` / `jobs.cpu` / `jobs.igpu` | execution jobs placed by `internal/placement` from free VRAM/RAM | task-runner (LocationWorkers); publishers: plane-bridge (board `run_task` jobs) and the worker's LocationPublisher | — | — |
| `flow.<name>` | event-driven handoff between models across rounds (The pattern below); created on demand, one per flow | the round that created it — read with `jarvis-mq peek` / `consume` | — | `jarvis.dlx` |
| `cap.<capability>` | request channel for a capability — v2 messages, e.g. `cap.image.generate`; created on demand; the result goes to the request's `reply_to`, not here | the capability's worker (capworker SDK; `cap-echo` consumes `cap.echo`, the Phase 2 gate's test worker) | 10 | `jarvis.dlx` |
| `taskreplies.<job-id>` | per-task capability reply queue for loop tasks (ELR-1 M6.4): the task's capability ops get their Results here directly (the request's `reply_to`); created on demand, never bound to the `tasks` exchange | loopd (`EnsureCapConsumer`; declared on demand by `EnsureTaskReplyQueue`) | — | `jarvis.dlx` |
| `agent.<name>.inbox` | agent mailbox (EVB-35): direct mail between identities — `question`/`answer`/`fyi`/`handoff`/`review_request` envelopes; a question's `wake_job` wakes when the answer lands. Identities: `brain`, `igpu-helper`, `sonnet`, `planner` (+ `remote-<n>` when it lands) | the round that sends — read with `jarvis-mq inbox` / `take`; sent with `ask` / `tell` / `answer` | — | `jarvis.dlx` |
| `plugin.<id>` | one durable event queue per registered plugin (plg cards, `docs/work-board/plugins-plan.md`): bound to `events` once for each pattern in the plugin's manifest `Listens`; on every start the host re-syncs the bindings — new patterns bound, removed ones unbound, the remembered set kept in `<dataDir>/plugins/<id>.bindings.json` (AMQP cannot list bindings). Carries events, never work; a disabled plugin's deliveries are acked and dropped | plugind (`internal/plugin/host` declares, binds and consumes); created at runtime, not in `definitions.json` | — | `jarvis.dlx` |
| `dead` | dead letters from `flow.*`/`cap.*`: rejected (nack without requeue after the `MaxAttempts` budget) or expired (TTL), each carrying an `x-death` header (reason, queue, count, time) | nobody consumes it — the dashboard's Dead Letters section reads it and offers requeue / drop | — | — |
| `loop.events` | runtime events for jobs with driver loop (tool finished, user message, approval decided, cancel); a consumer acks only after the effect is on disk | loopd (`internal/queue.ConsumeLoopEvents`); published by loopd and its operation runner | — | `jarvis.dlx` |
| `plane.sync` | the plane-sync listener's own durable copy of the loop-event fan-out (bound `loop.events.#`): the outward syncer that writes the task lifecycle (task.submitted / task.ready / task.done / user.message) to Plane (ELR-1 M9.2) consumes its own queue, so it never steals deliveries from `loop.events` | plane-sync (`EnsurePlaneSyncQueue` / `ConsumePlaneSync`); published by loopd via the `tasks` exchange | — | `jarvis.dlx` |
| `events` (topic) | lifecycle events: `job.<capability>.<started\|progress\|done\|failed>`, `agent.<job-id>.<yielded\|woken\|resumed>`, `window.<opened\|closed>`, `lease.<granted\|released\|denied>`, `worker.<worker-id>.<heartbeat\|loaded\|unloaded>`, `sched.<cadence>.<state>`, `stream.<started\|stopped>`, `plane.<item-or-plan>.<action>` (the planetask family: action `create\|schedule\|update\|cancel` — board effects from plane-bridge, plan events from the plan pipeline; ELR M9.2), plus three plugin-era families: `plugin.<plugin-id>.<pattern>` (a plugin's own events), `board.<channel>.<action>` (the message board below) and `github.<event>` (webhook payloads from github-bridge) | publishers: worker (the jobs it runs), task-runner (`job.run_task.*`), agent-run (`agent.*`), resourced (`window.*`, `lease.*`, `stream.*`), plane-bridge + planworker (`plane.*` via `internal/planetask`), plugind + plugins (`plugin.*`), the board CLI + message-board plugin (`board.*`), github-bridge (`github.*`); declared by `definitions.json` + `EventPublisher` | — | — |
| `plane.inbound` | the inward leg of M9.2: durable queue bound to the `events` exchange on `plane.#` — planetask events (`plane.<item-or-plan>.<action>`) published by plane-bridge (webhooks + catch-up) and the plan pipeline, applied by loopd's planein consumer (ingest/publish plan + run jobs, append comments, cancel), idempotent on the stable job id `plane-<trigger>-<item>` | loopd (`EnsurePlanetaskInboundQueue` / `ConsumePlanetaskInbound`); published via `internal/planetask` | — | `jarvis.dlx` |
| `question.merges` | the switchboard's copy of the GitHub PR events (bound to `events` on `github.pull_request`): a merge settles the `jarvis-jobs ask` questions that wait for that PR and wakes their jobs | switchboard (`EnsureQuestionMergesQueue` / `DrainQuestionMerges`); published by github-poller | — | `jarvis.dlx` |
| `dispatch` (topic) + `dispatch.<pool>.<affinity>` | job doorbells (jobs-db plan): jobsd publishes one wake-up signal per pending `job_outbox` row, routed by `<pool>.<affinity>` (e.g. `default.box`) to that key's queue — durable, `x-max-length: 100`, `x-overflow: drop-head`, `x-message-ttl: 1 h`. A doorbell is a *hint*: the job itself lives in Postgres, message id `jobq-<outboxID>` dedupes redeliveries. No DLX — a shed or expired signal only delays a wake, the outbox row and the table are the truth. Full flow: [The job doorbell](#the-job-doorbell-outbox--dispatch-exchange) | jobsd declares + publishes (`internal/queue/dispatch.go`, `specs/jobsd.md`); consumers — pool-worker waits and loopd claims (pgq-18/pgq-19, stacked PRs) — bind and consume | — | — |
| `jarvis.dlx` (fanout) | the dead-letter exchange — fanout, so every dead letter lands on its single bound queue, `dead` | `EnsureDLX` (called from every `flow.*`/`cap.*` declare and dead-letter operation) | — | — |

Notes:

- **Worker queues** (`voice` … `background`) are declared, bound and
  consumed by the worker's consumer (prefetch 1, manual ack). They are in
  `definitions.json` so a broker restart re-creates them before the worker
  comes back; the worker's own declares are the same args, so the two
  coexist (a redeclare with different args would 406). Priority is the
  `x-max-priority` queue argument — within a queue, AMQP delivers
  higher-priority messages first. `fix` has none: it is a plain durable
  queue (EVB-11 added it to `definitions.json`; the worker has always
  declared it at runtime).
- **Location queues** (`jobs.*`) are in `definitions.json` and consumed by
  the task-runner; the game-pause gate pauses/resumes `jobs.gpu`.
- **`flow.*`, `cap.*` and `taskreplies.*` are never in `definitions.json`**
  — every round (and every loop task, with its `taskreplies.<job-id>`)
  can spawn its own, so they are created on demand: `flow.*`/`cap.*`
  declare + bind before publish and are deleted by hand, a task reply
  queue declares without a binding (its Result arrives by name, through
  the request's `reply_to`). They carry the DLX argument
  (`x-dead-letter-exchange=jarvis.dlx`) — as do `loop.events`,
  `plane.sync`, `plane.inbound`, `question.merges`, `sched.*` and `plugin.<id>` — while the worker- and location-owned
  queues do not: a
  message the worker nacks there is dropped and logged, and the
  dead-letter guarantee (invariant 9) covers the DLX queues.
- **`dead` is a mailbox, not a queue**: read get-style so listing never
  destroys a dead letter (`ListDead`), `RequeueDead` republishes to the
  queue named in `x-death` (recreated if it is gone), `DropDead` discards.
  `ListDead(max)` returns the **newest** `max` letters, newest-first: an
  AMQP `Get` only reaches the head, but a freshly dead-lettered message
  lands at the **tail**, so it drains toward the tail (bounded by
  `deadScanMax`) rather than peeking the head. The head-only version hid
  every new letter behind a backlog — the dashboard's `ListDead(50)` showed
  the oldest 50 of a 74-letter queue and a brand-new dead letter (and its
  requeue/drop buttons) never appeared (EVB-35 hit the same trap in the
  live tests).
- **Events are fire-and-forget and never the source of truth** — a lost
  event is acceptable, so publishing one never blocks or fails the
  emitting job.

## The pattern

1. **Publish** the job to `flow.<name>` — the message carries the
   instructions for the target model *and* a `context` block left for the
   publisher's next round.
2. **Wake the target**: a flow queue has no worker of its own, so the
   publisher also adds a small agent job (or publishes `kind=agent` to a
   standard queue) telling the target model to consume `flow.<name>` and do
   what it says.
3. The target model **does the work**, then **publishes the result back to
   the same flow queue** and adds a small agent job that wakes the
   publisher's brain (that is what `flow.e2e-wake` messages are for).
4. The publisher's **next round consumes** the flow queue
   (`jarvis-mq consume flow.<name>`), reads the result plus the context it
   left itself, and continues.
5. **Tidy up**: `jarvis-mq delete flow.<name>` once the flow is finished
   (a durable empty queue is harmless, but deleting keeps the broker clean).

## Parking a round on a result (yield / waiting / wake)

The pattern above is the queue half; the agent-job store is the brain half.
A round that has published work (a `correlation_id`) and needs the result in
a LATER round does not finish — it **yields**: the job parks in the
`waiting` state, and the round's durable record, the **continuation**, is
written first.

- **`jarvis-jobs yield <id> --wait-on c1,c2 --note "..."`** — writes
  `jobs/<id>/continuation.md` (sections *Goal / Done so far / In flight
  (corr ids) / What to do with each result / Next steps / Gotchas*; the
  `--in-flight`/`--next`/`--results`/`--gotchas` flags fill them, a
  continuation the round wrote in its own words is merged in with the
  flags winning only the sections they name) and
  `jobs/<id>/continuation.json` (corr ids, deadline, round count, last
  driver, result refs), then flips the job to `waiting` via
  `Store.Yield` (deadline `--wait-until`, a duration or RFC3339, default
  2h). **The continuation is the precondition of the yield** (invariant
  8): the CLI reads the file back and refuses if "In flight" or "Next
  steps" is empty — the status is untouched, no `.json` is written, and
  the scaffold stays on disk to be filled in and retried.
- **`jarvis-jobs waiting`** — the waiting jobs: id, title, what it waits
  on, age, deadline. Prints nothing when none wait.
- **`jarvis-jobs wake <id>`** — the manual wake (the automatic one is the
  switchboard, plan task 14). It asks `Store.Wake`, which honours
  the same gate both paths share: the job wakes — back to `ready`,
  priority bumped above the ready peers — when every `--wait-on` result
  has been recorded or the deadline has passed; otherwise it stays
  waiting and the operator is told which corr is still missing.
  `jarvis-jobs requeue <id>` forces it ready regardless.

The **woken round reads `jobs/<id>/continuation.md` first** — what its
predecessor was doing, what it expected of each result, the exact next
step — and resumes instead of re-planning. `notes/brain-handoff.md` is a
pointer for the current window only (`docs/brain-swap.md`); the
continuations in the job store are the durable per-job record. When a
result is recorded (`Store.RecordResult`), the store keeps the
continuation's `result_refs` in step with `results.json`.

## The job doorbell (outbox → dispatch exchange)

Yield/wake above is the flow-queue half of parking a round. The
agent-job-store half has its own wake path — the **doorbell** — so a
round can park on a *job-state change* (a job became ready, a dependent
unblocked, a back-off came due), not just on a correlation id. The flow
end to end (jobs-db plan; at the time of writing the store and jobsd
legs are open stacked PRs — not yet running in the live stack):

1. **Store write.** A db-mode store commit (`internal/agentjob`)
   upserts the `jobs` row, appends the `job_events` row and — by the
   outbox rules — inserts `job_outbox` row(s): a job moving to `ready`,
   a job whose `not_before` passed, a dependent unblocked by this job, a
   freed group slot. One transaction: the doorbell is committed *with*
   the state change, so it can never claim a transition that did not
   happen.
2. **`job_outbox` row.** `routing_key` (`<pool>.<affinity>`), `reason`,
   `published_at NULL` — and an `AFTER INSERT` trigger fires
   `pg_notify('job_outbox', id)`, the fast path for the relay.
3. **jobsd relay** (`cmd/jobsd`, `internal/jobdb.RelayLoop`,
   `specs/jobsd.md`). LISTEN wakes a dispatch pass immediately (a 2 s
   tick is the backstop for a missed NOTIFY); the pass takes up to 100
   pending rows and **publishes inside the same transaction that stamps
   `published_at`** — at-least-once: a crash between publish and commit
   redelivers the row, and consumers dedupe on the AMQP message id
   `jobq-<outboxID>`. The same loop runs the housekeeping: the reaper
   (sent rows past 72 h), the back-off timer (`backoff_over` — jobs
   whose `not_before` came due), the mirror pass (job documents → the
   file mirror) and the hourly `job_events` prune.
4. **`dispatch.<pool>.<affinity>`.** The publish goes to the topic
   exchange `dispatch` with routing key `<pool>.<affinity>` (e.g.
   `default.box`, `default.photo`); the bound queue
   `dispatch.<pool>.<affinity>` holds it. The queue is a **drop-head
   doorbell**: `x-max-length: 100`, `x-overflow: drop-head`,
   `x-message-ttl: 3600000` (1 h). That is deliberate — a doorbell is a
   *signal*, the payload is the row in Postgres, so a backlog nobody
   drains sheds its oldest messages and a stale signal expires instead
   of waking a worker an hour late.
5. **Consumer.** The pool worker (`jarvis-jobs next -wait`) and loopd's
   claim wait on their doorbell queue and re-check the table when woken —
   the queue is a hint, the table is the truth (pgq-18/pgq-19, stacked
   PRs; a doorbell that was shed or expired only delays the wake, the
   back-off timer and the pollers still see the state change).

Metrics (Prometheus job `jobsd`, `jarvis-jobsd:9113`, compose-network
only): `jobsd_outbox_pending` (the backlog depth — the number to watch),
`jobsd_publish_total{result="ok"|"error"}`, `jobsd_mirror_errors_total`,
`jobsd_relay_pass_duration_seconds`.

## Semantics

- Queues are **created on demand** (`PublishFlow` declares + binds before
  every publish; re-declaring with identical args is a no-op). They are not
  in `rabbitmq/definitions.json` because every round can spawn its own.
- Messages are **persistent**: a message published before any consumer
  exists sits on the broker until consumed.
- Flow queues are **not priority queues** — ordering is guaranteed by the
  single consumer (the next round), so no AMQP priority is sent.
- **Peek, then consume**: `peek` inspects without removing (fetch-unacked,
  then nack-requeue in reverse order to restore front-of-queue order); if
  the process dies between fetch and put-back the broker requeues the
  unacked messages, so nothing is lost. `consume` pops and acks.
- **Message IDs must be unique per publish** (the worker uses the id as the
  agent-job id when it ingests `kind=agent`). `jarvis-mq` defaults to
  `mq-<unix>-<6 random hex>`; the superagent tool uses `sa-<unix>-<suffix>`.
  Never reuse a fixed id.
- **Nothing disappears silently** (EVB-10): every `flow.*`/`cap.*` queue is
  declared with `x-dead-letter-exchange=jarvis.dlx`, so the broker itself
  routes a message to the durable `dead` queue when a consumer rejects it
  (nack without requeue — the delivery budget is `MaxAttempts`, the count
  rides in the `x-attempts` header) or when a per-message TTL expires.
  Each dead letter carries an `x-death` header (reason, original queue,
  time); the dashboard's Dead Letters section lists them and can requeue
  one back to its original queue (recreated if it is gone) or drop it.
  A message is either processed, dead-lettered with a reason, or requeued.
  A capability worker that exhausts its delivery budget also publishes a
  terminal error Result (the handler's real reason, attempt count) to the
  request's ReplyTo before rejecting — so a submitter blocking on the
  flow queue (`jarvis-photo`, `jarvis-mq submit --reply-to …`) fails at
  once with the cause instead of waiting out its own timeout on silence
  (job dash-1797872308-c389, 2026-12-21).

## Mailboxes (agent to agent)

Mailboxes are the direct agent-to-agent message channel (plan §3.8, EVB-35).
Flow queues move *job events* between rounds; mailboxes carry *messages*
between agent identities — the brain asks the iGPU helper a question, one
agent hands work off to another, a review request goes to a reviewer.

- **One queue per identity**: `agent.<name>.inbox` — durable, persistent,
  dead-lettered to `jarvis.dlx` exactly like `flow.*`/`cap.*` (the same
  declare + bind + routing-key conventions, so `RequeueDead` round-trips a
  dead mailbox message). Identities are validated names: `brain`,
  `igpu-helper`, `sonnet`, `planner` — and `remote-<n>` when a remote
  agent lands.
- **The envelope** (`queue.MailboxMessage`): `kind`
  (`question` | `answer` | `fyi` | `handoff` | `review_request`), `from`,
  `to`, `subject`, `body`, and optional `corr`, `wake_job`, `board_ref`.
- **ask = question + wake**: `jarvis-mq ask B --wake JOB --from A "subject"`
  publishes the question to `agent.B.inbox` **and** attaches a corr-filtered
  wake listener on `agent.A.inbox` — the answer (kind `answer`, same `corr`)
  lands on the QUESTIONER's inbox, and the switchboard wakes JOB when it
  arrives (within its poll interval). The round still parks itself with
  `jarvis-jobs yield JOB --wait-on <corr>`; `ask` is the mailbox version of
  the 4-command pattern (the listener is the `listen`, `ask` is the
  `submit`).
- **tell = message without a wake**: `jarvis-mq tell` (default kind `fyi`;
  `handoff` / `review_request` via `--kind`) just puts a message in the
  recipient's inbox. Nothing drains a mailbox automatically — the recipient
  reads it in its own next round (`jarvis-mq inbox <agent>` peeks, `take`
  pops). The one exception is `--kind review_request --wake JOB` (EVB-36):
  a review request *does* attach a corr-filtered wake listener on the
  SENDER's inbox — the reviewer's `answer` (same `corr`) is the wake. fyi
  and handoff stay fire-and-forget (no reply is expected, nothing to wake
  on); a question's wake lives in `ask`.
- **answer finds its target**: `jarvis-mq answer A --corr c "subject"`
  (A = the one who asked) publishes kind `answer` to `agent.A.inbox`.
  Without an explicit `--board`, it peeks the ANSWERER's (`--from`) inbox
  for the question (or review_request — EVB-36) with corr `c` and copies
  its `board_ref` / `wake_job` — the question sits with the side that was
  asked — so the reply mirrors to the same board item without the answering
  side having to know about it.
- **Plane mirroring**: a message with a board ref (`--board EVB-37` on
  ask/tell/answer, or copied from the question) also posts a
  model-prefixed Plane comment on that item (`<from>: <subject> — <body>`);
  the reply mirrors to the same item. Best-effort: Plane being down logs
  and keeps the mail — the queue is the source of truth.
- **The switchboard knows the envelope**: `decodeArrival` recognises a
  mailbox body (a valid mail kind with a recipient) before the generic
  `Message` decode, so corr-filtered listeners, wake/forward/notify actions
  and the "wake always keeps its message" rule all work on an inbox exactly
  as on a flow queue.

### Reviewer flow (EVB-36)

The first real agent-to-agent loop (plan §3.8): the brain finishes a PR and
hands it to another model for review, then parks until the review lands.

**Reviewer pick rule** (the documented simple one): `sonnet` for code PRs
(a `claude` session that can read the diff and run the go gate in a
throwaway worktree); `planner` (opus driver) for docs/plan-only PRs (no
code to test — the planning review is the better fit); `local` as the
fallback when the API drivers are dead (e.g. a bad `ANTHROPIC_API_KEY`) —
a fresh local brain session reviews (same model as the author, different
session: it proves the loop runs, not a cross-model opinion).
Default: sonnet.

**The loop**, one command per side:

1. **Request** (sender, the brain's round):
   `jarvis-review request <PR> [--reviewer sonnet|planner|local] [--board REF]
   [--summary ...]` — posts a `review_request` (PR link + summary) to the
   reviewer's inbox with a wake attached (the answer, same `corr`, wakes
   the sender's job), enqueues the reviewer job (driver sonnet/opus/local, class
   `fix`, priority 100 so the loop pulls it right after the sender yields),
   and mirrors the request onto the board item.
2. **Yield** (sender): `jarvis-jobs yield $JARVIS_JOB_ID --wait-on <corr>
   ...` and end the round.
3. **Review** (the reviewer's round — a fresh sonnet/opus/local session): its
   round prompt carries its own inbox (the **mailbox drain step**: the
   driver's identity — local→`brain`, igpu→`igpu-helper`, sonnet→`sonnet`,
   opus→`planner` — peeks its inbox and, if there is mail, the prompt
   gains a `MAILBOX` section between the capabilities and the job line).
   It reads the `review_request`, reviews the PR (diff + the go gate in a
   detached worktree, never the brain's shared tree), and answers:
   `jarvis-mq answer brain --from <reviewer> --corr <corr> --board REF
   "<approve|request_changes>: ..." --body "<findings>"`.
4. **Wake** (switchboard): the answer lands on `agent.brain.inbox` carrying
   the `corr` — the corr-filtered wake listener fires, the parked job
   wakes, and the message is kept for the woken round.
5. **Address** (sender, the woken round): `jarvis-mq inbox brain` (then
   `take`) reads the review; the brain fixes the findings, re-runs the
   gate, `gh-pr-wait <PR>` exits 0, notifies, and finishes.

Both the request and the review mirror to the board item, so the whole
exchange is readable on Plane. The `corr` is the single join key — the
listener, the answer, and the Plane mirror all carry it.

## Message board

Bots working on the same task or epic talk in shared channels instead of
only trading mailboxes and flow queues: they post, answer, see who else is
there, and claim files so two bots never edit the same one (plg cards,
`docs/work-board/plugins-plan.md`). Three pieces carry it — RabbitMQ is
the channel (the `events` exchange, `board.*` family), Redis holds the read
model (presence, claims, cursors; `internal/msgboard`), and a PreToolUse/Stop
hook delivers posts mid-round. The CLI is `jarvis-mq board …`
(`specs/jarvis-mq.md`); the queues are in the table above (`specs/rabbitmq.md`).

- **Channels**: two kinds — `task-<job-id>` (every job is in its own) and
  `epic-<group>` (`<group>` is the job's spec group: the `Epic` when set,
  else the id prefix; `solo_groups` settings exclude a group, `chat` by
  default). `jarvis-mq board join <channel>` adds a job to another channel;
  names normalize to `[a-z0-9-]` because a channel name is a routing-key
  segment.
- **Posts**: a `queue.Event` on `events` with routing key
  `board.<channel>.<kind>` — kind `post`, `question`, `answer`, `result`,
  `claim` or `release`; data carries `id`, `from` (an identity — `brain`,
  `sonnet`, … — or the owner), `job`, `model`, `text`, optional `to` (a job
  id, an identity or `all`), `reply_to`, `paths` (claims) and `refs`. Posts are published
  with publisher confirms — unlike the fire-and-forget lifecycle events, a
  post fails loudly when the broker is down. **Addressing is by job id, not
  by identity**: two parallel sonnet jobs are two members, which mailboxes
  cannot express.
- **One writer**: the `message-board` plugin consumes `board.#` and appends
  each post to two places — the Redis stream `jarvis:board:<channel>`
  (`MAXLEN ~1000`, expiring 14 days after the last post) and
  `<dataDir>/board/<channel>.jsonl`, the full history. Readers read Redis;
  the dashboard's `/channels` page falls back to the JSONL for older
  history. In short: RabbitMQ is the channel, Redis is the read model, the
  file is the record.
- **Presence**: `jarvis:board:presence:<job>` is a hash (identity, model,
  driver, host, slot, branch, worktree, channels, doing, since; TTL 120 s,
  refreshed by the round's hook at most every 30 s), and
  `jarvis:board:members:<channel>` is a zset of job → last seen. "Who is
  here" (`board who`) means members seen in the last 120 s.
- **Claims — two bots never edit the same file**: `jarvis:board:claims:<repo>`
  maps a repo-relative path (directories end in `/`) to
  `{job, identity, channel, reason, since, expires}`; a request conflicts
  with a live claim held by *another job* when either path is a prefix of
  the other (`cmd/worker/` covers `cmd/worker/main.go`), checked and set
  atomically in Lua. Claims are synchronous — the CLI writes Redis
  directly, then publishes `board.<channel>.claim` for the log. Two ways
  to claim: explicit (`jarvis-mq board claim <path> --reason "…"`) and
  implicit (every Edit/Write/MultiEdit/NotebookEdit in a round claims the
  path through the hook). Enforced twice: the PreToolUse hook blocks an
  edit on another job's live claim (exit 2, naming the holder and reason),
  and a git `pre-commit` hook (`board check-staged`) refuses a staged path
  another job holds — that catches edits made through Bash. A claim lasts
  120 minutes, extended while its holder's presence lives; it is released
  by `board release`, the plugin on the holder's job end
  (`agent.<job>.done|failed`) or PR close (matched by head branch), expiry,
  or Nathan from `/channels`. Scope is repo-wide, not per channel;
  `notes/` is never claimed.
- **Mid-round delivery**: `scripts/board-hook.sh` calls
  `jarvis-mq board hook` (wired on PreToolUse for all tools and on Stop).
  Each call refreshes presence, reads the job's channels' unread posts
  since its cursor (`jarvis:board:cursor:<job>:<channel>`, leaving out its
  own), prints them as `additionalContext` (oldest first, capped at 4 KB)
  and advances the cursor; for edit tools it also runs the claim check. So
  a bot sees a post **before its next tool call** — seconds in a working
  round. Stop is blocked once when a `question` addressed to this job (or
  `all`) is unanswered. At round start a `BOARD` section goes into the
  prompt next to `MAILBOX` (channels, last posts, who is here, live claims
  by other jobs). A parked bot (status `waiting`) is woken by a post only
  if it yielded with `--wait-on board`. Fail open: on any error, missing
  Redis or the switch off, the hook prints nothing and exits 0 — a broken
  board never breaks a round.
- **The switch**: every `board` subcommand is gated on
  `plugins.message-board.enabled` — off, they print one line and exit 0
  (`brief`/`hook` stay silent).

    jarvis-mq board post --kind question --to all "who has cmd/worker?"
    jarvis-mq board read --limit 20        # the channel, newest last
    jarvis-mq board who                    # channels + who is here
    jarvis-mq board claim cmd/worker/ --reason "refactor the worker"
    jarvis-mq board release

## Capability envelope (v2)

The v2 envelope (plan §3.3) is how a round or worker *requests a capability*
from another model and *receives its result*. Every field is `omitempty`, so a
v1 message still encodes byte-for-byte, and a v2 field that is unset stays out
of both the JSON and the AMQP properties.

- `capability` — dotted name of the work (`image.generate`, `voice.tts`, …);
  the worker for that capability picks the job up.
- `correlation_id` — the request's unique id; the result is keyed by it.
  **Mirrored onto the native AMQP `correlation_id` property** so the broker's
  logs, the CLI, and a Python worker see the same value the JSON body carries.
- `reply_to` — the queue (or flow) the result is published to. **Mirrored
  onto the native AMQP `reply_to` property.**
- `wake_job` / `parent_job` — the job to wake when the result lands / the job
  this one is part of.
- `input` (map) / `input_refs` (paths) — the request's arguments and any input
  files, **by path, never by bytes**.
- `out_dir` — where the worker writes its artifacts.
- `location` — `gpu` | `igpu` | `cpu` | `remote:<host>`.
- `resources` — `{vram_mb, ram_mb}` the request expects to need.
- `deadline` — when the request expires.
- `attempt` — which delivery this is (0 for the first).
- `post_step` — a shell command the worker runs in the request's
  `out_dir` after the main step succeeds (card m6-5f, run by
  `capworker` from card m6-5g), bounded by a 5-minute deadline that
  kills the whole process group. A zero exit records
  `data.post_step = "ok"` in the Result (plus
  `data.post_step_output`, the trimmed output, when non-empty); a
  non-zero exit or a timeout marks the Result `error` with
  `error: "post_step: exit <n>: <last 512 bytes>"` (or
  `"post_step: timeout"` for the deadline) and leaves the main
  step's artifacts untouched.
- `v` — the envelope schema version, `2`.

The **result** is a small separate message (`queue.Result`) published to
`reply_to`, keyed by `correlation_id`:

- `status` — `ok` | `error` | `timeout` | `cancelled`.
- `artifacts` — **paths, never bytes** (results by reference, plan invariant 7).
  A result points at files on disk instead of carrying the bytes, so it stays
  small and any consumer can pull the actual bytes when it needs them.
- `summary`, `data` — a human line and structured extras.
- `worker`, `model` — who did the work.
- `started_at` / `finished_at`, `error`.

### Idempotency by correlation_id

A request may be delivered more than once (redelivery, requeue, a worker that
crashed after starting). Handlers are idempotent by **`correlation_id`** using
a done-marker file in the request's `out_dir`:

    <out_dir>/.done-<correlation_id>

- Before doing the work, a handler checks whether
  `<out_dir>/.done-<corr>` already exists; if it holds a completed Result,
  the work counts as already done (a re-delivery) and the handler skips
  re-doing it. Timeout markers are ignored.
- After finishing (success **or** a terminal error), the handler writes the
  marker, so any later redelivery is a no-op. A `timeout` is not cached as
  done: an expired request can be retried with the same `correlation_id`, and
  an old timeout marker is ignored rather than replayed.

`queue.DoneMarker(outDir, corr)` returns that path so every handler computes
it identically. The capworker SDK (`internal/capworker`, the seed of the
full EVB-19 SDK) implements the check-then-write — see
[Cap workers](#cap-workers-and-the-phase-2-gate) below.

## Cap workers and the Phase 2 gate

The **capworker SDK** (`internal/capworker/capworker.go`) is the minimal
consumer a capability worker is built from: it declares its `cap.<cap>`
queue durable with `x-max-priority` 10 and the DLX, consumes with
prefetch 1 and manual ack, and hands each message to a `Handler`. The
reply is published to the request's `reply_to` in **confirm mode before
the ack** — the ack lands only after the broker has confirmed the result
(invariant 3: nothing is lost). A redelivery of an already-done
`correlation_id` (the done-marker exists) skips the work and republishes
the stored result; a request whose deadline passed before pickup is
answered with a `timeout` Result without writing a done marker. A timeout
marker left by an older worker is ignored on the next request, so reusing a
correlation id does not make that old timeout permanent. A dropped
connection is re-established with 1 s → 30 s backoff, so a broker restart
mid-message costs at most
one redelivery. `cmd/cap-echo` is the test worker on top of the SDK: the
`cap.echo` capability sleeps `ECHO_DELAY` (30 s on the box) and writes a
small artifact file to the request's `out_dir` — the stand-in for a slow
capability.

The **Phase 2 gate** (`scripts/e2e-cap-echo.sh`, plan task 17) proves the
whole wait/wake loop on the live box with a scripted stand-in round —
`jarvis-jobs mark-running` puts a fresh job running without launching a
round (the local driver is the brain itself, and the plan sanctions the
stand-in), then `jarvis-mq submit` + `listen` + `jarvis-jobs yield`.
Four scenarios:

- **S1** — submit, yield, the echo replies, the switchboard wakes the job
  (the wake lands milliseconds after the artifact, against a 5 s bar).
- **S2** — kill the switchboard mid-wait: the result lands on the durable
  flow queue while it is down, and the restart wakes the job (durable
  result + listener store survive).
- **S3** — restart the broker mid-wait: the durable cap message is
  re-consumed after reconnect and still wakes.
- **S4** — submit to a capability with **no worker** and a short
  `--wait-until`: the switchboard's deadline check wakes the job with
  reason `timeout`.

The gate uses fresh `gate-<epoch>-sN` job ids / flow queues / artifact
dirs under the data root, cleans them up, exits non-zero on any failure,
and restores the switchboard's restart policy on the way out. Its first
run (2026-11-09) caught a real bug: while the broker was down,
`queue.Conn.Reconnect` ran on consecutive ticks — the first attempt's
failed Dial left the connection nil, and the second attempt's
close-of-the-old-connection SIGSEGV'd the switchboard. `Reconnect` and
`Close` now tolerate a nil conn/channel.

## Capabilities from a loop task

The loop runtime (driver `loop`) has its own path for the same v2
envelope. A loop task calls its `capability` tool (card m6-4c): it
publishes the same v2 envelope to `cap.<name>` — `correlation_id` the
op id, `reply_to` the task's own queue `taskreplies.<job-id>` (card
m6-4a; never bound to the `tasks` exchange) — and blocks on the loop's
per-op waiter (card m6-4b), fed by the task's consumer on that queue.
The Result becomes the op's done result: the summary, the worker, and
the artifact paths land in the tool message, so the task's next tick
reads the files it pointed at. No flow queue, no yield, no switchboard
wake — the op completes in the loop's process, exactly once.

A capability that needs the brain out runs in the swap window the
controller opens on the cap queue depth (rules 3–4,
`internal/resources.DecideWindow`): the op is class Long, so it has no
runner deadline and survives the bracket while the task's model call is
suspended around it (M6.2/M6.3) — the Result lands on
`taskreplies.<job-id>` when the worker finishes, with the brain back
(card m6-4f proves the round trip). A Result that never comes fails the
op at its 2-hour envelope deadline.

The two paths, and when each is used:

- **The loop task's `capability` op** — in-process, for driver-loop
  tasks: the Result *is* the tool message, no round boundary.
- **The v1 path** — `jarvis-mq submit` + `listen` + `jarvis-jobs yield`,
  the Result to a `flow.<id>` queue and the switchboard's wake: for
  agent jobs (brain/sonnet/opus rounds) and the CLI, which park across
  rounds (the Phase 2 gate above).

## The game watchdog (streams and GPU leases)

A running game wants the whole 4090. Plan §3.6 rule 2: **the game
watchdog wins — while a game is active, revoke all GPU leases**
(capability workers drain / unload) and free the brain's VRAM. The rule
is GPU-only: a game does not compete for the box's RAM, so CPU and iGPU
leases are never touched.

The streams are detected by `internal/streamwatcher` and split in two,
because on this box they are different tenants:

- **A game** — a Steam game running locally, or Steam Remote Play.
  Detected by a /proc-cmdline scan for the install path
  `…/steamapps/common/` (native and Proton both carry it in argv; every
  Steam library root has the same marker; the Steam client and
  SteamLinuxRuntime never match) plus Steam's Remote-Play connections.
  `STEAM_GAME_EXCLUDES` (comma-separated substrings) opts a light game
  out — any game counts by default.
- **A desktop stream** — Sunshine, used here for plain desktop
  streaming. NVENC only (a few hundred MB), it coexists with the brain
  and the capability workers, so it takes **no GPU action at all**: no
  lease revocation, no hold, no brain stop — it only logs, bumps the
  gauge and publishes `stream.started` with `game:false`.

The components that react to a game:

- **resourced** (EVB-29, owns both halves — the brain stop and the
  capability-worker side, because it runs on the host): on a game start
  it (1) turns on the ledger's GPU hold — no new GPU lease may be
  granted while the game's own VRAM is not in the ledger's measured
  remainder yet — (2) revokes every capability worker's GPU lease,
  granted *and* queued (each as a `lease.released` event), and (3) stops
  the brain — `jarvis-swap out --game` opens a `for:["game"]` window:
  brain out, **no photo services loaded** (the 4090's VRAM is the
  game's), state file marked so the window controller's tick policy
  (drained/max/brain-wait) never closes it.
- **The round guard and the cut.** `jarvis-swap` refuses to stop the
  brain while a local round runs (invariant 1), and the original design
  just retried every 60 s — which worked until a round outlived the
  session: on 2026-11-18 the round ran 25 minutes, the game 10, the
  brain never released its ~17 GB and the game sat black (VRAM OOM).
  Now, when the brain-out fails and a driver-local round is in flight,
  resourced CUTS the round: it writes the same `restart-signal` file
  the `!photonow` preemption writes (content `steam-game`, NOT the
  `!fixnow` sentinel — the runner's 1 s poller kills the round within a
  second and the job goes back to ready for a FRESH conversation), and
  the owner gets one Discord line per game session. The cut round is
  back in the ready queue in a second, so a **game-hold marker**
  (`~/.local/state/jarvis/game-hold`, env `JARVIS_GAME_HOLD_FILE`) is
  set BEFORE the brain stop: `jarvis-jobs next` skips driver-local jobs
  while it exists. The engine-down skip covers the brain-out itself;
  the marker covers the gap around it — without it the loop would start
  the cut round again and flap (start, guard abort, cut, start, …).
  The keepalive is adaptive while the brain is still up — 5 s until the
  brain-out lands, 60 s in the steady state — and re-arms the
  watchdog's 4 h maintenance window, so a long session outlives the
  deadline. On a game end it releases the window (`jarvis-swap in`,
  only when the window is the game's — a photo window left open is the
  queue policy's); only once the brain is back do the hold and the
  marker clear, so the queued GPU leases grant again and local rounds
  may start. A close that fails (the brain still out) keeps both on; a
  sweeper clears them once the brain is back — as does a resourced that
  starts with the marker left behind (a restart mid-game, or a missed
  end transition). `stream.started` / `stream.stopped` events carry the
  stream type and what the start did
  (`resourced_stream_active` gauge, `stream_active` in `GET /state`).
  The worker's old brain-side half was dead as deployed (the container
  has no docker socket and no view of the host's /proc) and was removed
  with EVB-29's rework; while the brain is out, the worker's
  `ollama.Healthcheck()` simply reports the local model unavailable and
  jobs route to the API.
- **The task-runner** (the brain-jobs side): its streamwatcher pauses
  `jobs.gpu` (the brain jobs' queue) while a game is active and resumes
  on game end; a desktop stream leaves the lane open.
- **The revoked cap workers** (no code of their own — the task-26 drain
  does it): their `/state` poll (≤ 30 s) sees the lease gone, finishes
  the in-flight delivery, cancels the consumer and takes no new work —
  no half-written artifacts, no lost messages (invariant 9). Their
  models unload on the idle timer, so the game's VRAM lands within a
  minute or two of the last in-flight job.

**Defense in depth — the art service's VRAM gate.** Photo generation
(`scripts/art_service.py`) blocks a new `/generate` until
`ART_MIN_FREE_MB` (default 12 GB) of the 4090 is free, waiting at most
`ART_VRAM_WAIT_S` (default 90 s, then 503). It does not know about
streams or leases — it only measures what is free — so it is the catch
for the one gap the ledger can have: between the stream starting and the
ledger's next measured refresh (≤ 30 s) a generation could still be
mid-flight or newly started into the headroom the game is about to take.
The gate keeps it from *starting* into that headroom and lets the
in-flight one finish. It is deliberately left as-is (not replaced by
lease logic): it protects the game, the window and a plain full card the
same way, and it costs nothing when VRAM is free.

## CLI

    jarvis-mq publish flow.avatar --kind agent --title "make avatar" \
        --instructions "generate the image, save it, publish the result to \
        flow.avatar, then add a local agent job that consumes flow.avatar" \
        --context "discord avatar for the identity DM, 512x512" \
        --payload size=512
    jarvis-mq peek flow.avatar            # inspect without removing
    jarvis-mq consume flow.avatar         # pop up to 1 message (or -n N, --json)
    jarvis-mq depth flow.avatar
    jarvis-mq queues                      # all queues with depths
    jarvis-mq purge flow.avatar           # drop the messages, keep the queue
    jarvis-mq delete flow.avatar          # drop the queue too

Capability requests (envelope v2) publish to a `cap.<capability>` queue,
which is created on demand. Any v2 field marks the message v2 (`"v": 2`);
unset fields stay out of the JSON and the AMQP properties:

    jarvis-mq publish cap.image.generate --capability image.generate \
        --correlation abc123 --reply-to flow.job-42 \
        --wake-job job-42 --input-ref ~/.local/share/jarvis/artifacts/job-42/prompt.txt \
        --out-dir ~/.local/share/jarvis/artifacts/job-42/ \
        --location igpu --deadline 2026-11-08T18:00:00Z
    jarvis-mq tail events 'job.#'         # watch lifecycle events on a temp queue

`event <routing-key>` publishes one lifecycle event; accepted kinds are
`job`, `agent`, `window`, `lease`, `worker`, `sched`, `stream`, `plugin`,
`board` and `github` (the plugin-era families — `plugin.<id>.<pattern>`,
`board.<channel>.<action>` and the two-segment `github.<event>` — are in
the Queues table and the Message board section above). `--body-file F`
(or `--body`) publishes F's bytes as the complete event body instead of
building one from `--data` — for replaying a recorded payload:

    jarvis-mq event github.pull_request --body-file recorded.json
    jarvis-mq event plugin.echo.ping --data a=1

v2 flags: `--capability`, `--correlation`, `--reply-to`, `--wake-job`,
`--parent-job`, `--location`, `--out-dir`, `--input-ref` (repeatable).
`--driver/--class/--effort` map onto the agent-job fields so a published
`kind=agent` message carries its routing.

The capability loop (plan §3.5): park the round on a flow queue, submit
requests to a capability queue, read the results back. Listeners live in
the switchboard's JSON store (one file per listener), so `listen`/`unlisten`
/`listeners` work even while the switchboard service is down:

    jarvis-mq listen flow.job-42 --wake job-42 --timeout 2h   # wake the job
        # or: --forward <queue> (copy to another queue)
        # or: --notify "text"  (Discord message to Nathan)
    jarvis-mq unlisten flow.job-42 [--corr <id>]   # drop its listener(s)
    jarvis-mq listeners                             # table of all listeners

`listen` declares the queue if it does not exist (flow.* / cap.* by name
prefix). `submit` publishes an envelope-v2 request to `cap.<capability>`
— consumer priorities do the placement, there is no router:

    jarvis-mq submit image.generate --reply-to flow.job-42 \
        --corr job-42-img --input prompt="a lighthouse at dusk" \
        --input-ref /tmp/ref.png --out-dir ~/.local/share/jarvis/artifacts/job-42/ \
        --location gpu --vram-mb 12000 --ram-mb 2048 --deadline 2h

`--input k=v` JSON-types the value (512 → number, true → bool, else the
string typed); `--deadline` is RFC3339 or a duration from now. For a fast
capability there is the synchronous alternative — `call` (plan §3.8,
EVB-38): the same envelope-v2 request, but with reply-to set to RabbitMQ's
`amq.rabbitmq.reply-to` pseudo-queue, and the CLI blocks for the Result —
RPC, no park, no wake:

    jarvis-mq call echo --input msg=hi --timeout 60s     # prints the Result, exit 0
    jarvis-mq call echo --timeout 2s                     # exit 1: timeout (below)

Mechanics: the caller consumes the pseudo-queue (auto-ack is mandatory —
the broker 406s a replying consumer that acknowledges) and publishes the
request **on that same channel**. The broker hands the channel a private
auto-delete queue and rewrites the delivered request's reply-to property
to it; the worker replies to the default exchange with the rewritten value
as routing key (internal/capworker follows the property, not the JSON
body), and the Result lands back on the caller's channel. The rewrite
state is per-channel, not per-connection: a publish from any other channel
of the connection is rejected with "fast reply consumer does not exist" —
an async channel exception the client's Publish swallows, so the request
never leaves and the call would just time out. Two guardrails:

- **Refusal, before the broker:** a capability whose catalog placement
  has `needs_brain_out` is refused with the deadlock message — a
  synchronous call would block the round for the reply while the swap
  window needs the brain stopped, and the window never opens mid-round.
  A capability the catalog does not list is NOT refused: like submit, it
  degrades to the timeout path. An unreadable catalog fails the call
  (the gate is the point of it). The catalog is read from
  `$JARVIS_CAPABILITIES`, else the repo copy when reachable, else the
  machine-wide mirror `/etc/jarvis/capabilities.yaml` (synced by
  `scripts/install_mq.sh`) — without that mirror, a `call` from any user
  other than the agent would refuse on permissions, because the repo
  copy lives under `/home/agent`.
- **Timeout ≠ cancel:** `--timeout` only stops waiting. The request stays
  on `cap.<cap>`, the worker still processes it (done-marker and all),
  but its Result is dropped — the private queue is gone, and direct
  replies are at-most-once. Slow capability → submit + listen + yield.

`call` exits 0 with the Result printed when the worker answers (even
`status: error` — the capability ran and said no, which is the answer
asked for); non-zero on timeout, refusal or transport errors. `results`
consumes and pretty-prints `Result` messages from the reply queue (acks
them; `-n N` to cap, `--json` for the raw bodies):

    jarvis-mq results flow.job-42
    jarvis-mq caps    # capability catalog — lands in task EVB-19

Mailboxes (plan §3.8): `ask` is a question with an optional wake (the
answer wakes the job on the questioner's inbox), `tell` is a message
without a wake (except `review_request --wake`, the reviewer flow), and
`answer` replies with the question's corr:

    jarvis-mq ask igpu-helper --body "before the photo window" \
        --wake job-42 --corr q1 "how hot is the engine"
    jarvis-mq tell planner --kind handoff "photo window opens at 14:00"
    # the reply goes to the QUESTIONER's inbox (brain asked, so answer brain)
    jarvis-mq answer brain --from igpu-helper --corr q1 --body "headroom ok" "61C, fine"
    jarvis-mq inbox igpu-helper        # peek (keeps the messages; -n, --json)
    jarvis-mq take igpu-helper         # pop (removes; -n, --json)

Reviewer flow (EVB-36) — the brain hands a finished PR to a reviewer and
parks until the review lands. `jarvis-review` is the sender-side one-shot
(request + reviewer job + yield hint); the raw pieces are:

    jarvis-review request 253 --reviewer sonnet --board EVB-38 \
        --summary "mailbox wake + reviewer flow"
    # posts review_request to agent.sonnet.inbox (wake on the answer),
    # enqueues the sonnet reviewer job, prints the corr + the yield command
    jarvis-jobs yield $JARVIS_JOB_ID --wait-on <corr> ...   # then end the round
    # ...the reviewer reviews and answers (same corr); the wake fires...
    jarvis-mq inbox brain        # the woken round reads the review (then take)

Arg order, like `publish <queue> [flags]`: the agent is the first
positional, then the flags, then the subject (Go's flag package stops at
the first non-flag). `ask`/`tell`/`answer` take `--from` (default `brain`),
`--body`, `--corr` (default `mq-<unix>-<hex>`), and `--board <REF>` for
Plane mirroring; `ask` takes `--wake <JOB>` and `--timeout` (listener
deadline, default 2h), and `tell --kind review_request` takes the same
`--wake`/`--timeout` (the reviewer's answer is the wake). `answer` requires
`--corr` and mirrors the question's (or review_request's) board ref when
`--board` is left empty.

Guards: publishing to a queue that is neither `flow.*`, `cap.*`, an agent
mailbox nor a known queue is refused (the topic exchange would silently
drop it), as is `delete` of a worker-owned queue (voice, fix, coding,
background, jobs.*, image) or of a capability queue (`cap.*`). `publish`
to an `agent.*.inbox` is refused too — mailboxes accept only the
envelope (kind, from, to, subject ride in the body), via `ask` / `tell` /
`answer`.

## In-process (superagent)

The superagent executor has a `rabbitmq` tool — the same operations as the
CLI (`publish|consume|peek|depth` with the same message fields, plus
`caps|submit|listen|yield`) — so a running agent can hand work to another
model mid-run without shelling out:

- `caps` — the capability catalog (the same lines as `jarvis-mq caps`:
  name, where, cost, live queue depth, typical runtime).
- `submit` — posts an envelope-v2 request to `cap.<capability>`; the reply
  queue defaults to the run's own flow queue (`flow.$JARVIS_JOB_ID`) so the
  Result lands where the run will wake.
- `listen` — attaches a durable switchboard listener (wake / forward /
  notify) exactly like `jarvis-mq listen`.
- `yield` (job-backed runs only) — records the wait on the agent job and
  parks the run; the agent loop ends with `YIELDED` (exit 0), the
  switchboard's wake resumes the job, and the woken run consumes the Result
  from its flow queue with `consume`.

The 4-command pattern (listen first, then submit, then yield, then park)
works in-process exactly as it does from the CLI.

## Hermes (submit_capability)

Chat becomes a capability job. In a full-access Hermes conversation,
"describe the photos in folder X" is classified to `submit_capability`
(the LLM path — the fast classifier defers capability-verb messages it
cannot parameterize), which publishes an envelope-v2 request to
`cap.<capability>` with the reply-to on `flow.hermes`
(`hermes.CapReplyQueue`, durable, Hermes-owned). The jarvis-chat daemon
runs `hermes.WatchCapResults`, a durable consumer on that queue: when the
Result lands, the daemon replies on Discord with `hermes.FormatCapResult`
— for image.describe that is one line per image (caption + tags) from the
job's index.json artifact, otherwise the summary and the data line.

Full access only (`RequiresFullAccess`): a capability job spends owner
money on the workers, and a limited bot must not be able to start one.
The reply path is a consumer rather than a switchboard notify listener
because a notify listener can only send its static text — the result body
(the captions) has to travel with the reply.

## Code

- `internal/queue/message.go` — the `Message` struct (v1 + v2 envelope fields),
  `Resources`, the `Result` type, the result-status constants, and
  `DoneMarker` (the idempotency marker path).
- `internal/queue/encoding.go` — `encodeMessage`/`DecodeMessage`,
  `EncodeResult`/`DecodeResult`, and `newPublishing` (builds the AMQP
  envelope and mirrors `correlation_id`/`reply_to` onto the properties).
- `internal/queue/flow.go` — `FlowQueueName`, `IsFlowQueue`,
  `EnsureFlowQueue`, `PublishFlow` (confirm-mode, waits for the broker ack),
  `PopFlow`, `PeekFlow`, `PurgeFlow`, `DeleteFlow`.
- `internal/queue/cap.go` — `CapQueueName`, `IsCapQueue`, `EnsureCapQueue`
  (on-demand declare + bind, DLX args — the request side of the v2
  envelope), `ValidCapabilityName`, `ParseDeadline`.
- `internal/queue/taskreply.go` — the per-task reply queue (ELR-1,
  M6.4a): `TaskReplyQueue`, `EnsureTaskReplyQueue` (durable, DLX args,
  no exchange binding — reachable by name only), and
  `ConsumeTaskReplies` (prefetch 1, manual ack, the shared delivery
  budget).
- `internal/queue/mailbox.go` — the agent mailboxes (EVB-35):
  `MailboxQueueName`/`IsMailboxQueue`/`ValidMailboxAgent`, the
  `MailboxMessage` envelope (kind/from/to/subject/body + corr/wake_job/
  board_ref), `EnsureMailboxQueue`, `PublishMailbox` (confirm mode),
  `PeekMailbox`/`PopMailbox`, and `IsMailboxBody` (the switchboard's
  decode discriminator).
- `internal/queue/events.go` — the `events` exchange: `Event`, the
  `JobEvent`/`AgentEvent`/`WindowEvent`/`LeaseEvent` builders, and the
  fire-and-forget `EventPublisher`.
- `internal/queue/loopevents.go` — the `loop.events` queue (ELR-1,
  M1.3a): the `LoopEvent` envelope and the `Ev*` type constants,
  `NewLoopEvent`, `EnsureLoopEventsQueue` (durable, DLX args — like
  `flow.*`), `PublishLoopEvent` (confirm mode), `EncodeLoopEvent`/
  `DecodeLoopEvent`, and `ConsumeLoopEvents` (prefetch 1, manual ack —
  the handler's effect is on disk before the ack; a handler error
  burns the shared delivery budget, then dead-letters with a reason).
- `internal/queue/dlx.go` — `EnsureDLX`, the `dead` queue, the
  `x-attempts` delivery budget, and `ListDead`/`RequeueDead`/`DropDead`.
- `runtime/tools/capability.go` — the loop task's `capability` tool
  (ELR-1, M6.4c): the v2 envelope publish to `cap.<cap>`, `CapDeadline`
  (the 2-hour envelope deadline), and `CapabilityResultToOps` (the
  Result-to-tool-message mapping with the artifact paths).
- `runtime/loop/capresult.go` — the loop's per-task capability result
  router (ELR-1, M6.4b): `AttachCapResult` (the per-op waiter and its
  deadline), `EnsureCapConsumer` (the per-task consumer on
  `taskreplies.<job-id>`), and `deliverCapResults` (route or drop,
  exactly once).
- `cmd/jarvis-mq/main.go` — the CLI above (including `ask`/`tell`/`answer`/
  `inbox`/`take` and `tell --kind review_request --wake`).
- `scripts/jarvis-review.sh` — the reviewer-flow sender one-shot (EVB-36):
  posts the `review_request` (with wake), enqueues the reviewer job,
  prints the corr + the yield command.
- `internal/superagent/tools.go` — `runMQ`, the in-process tool
  (`publish|consume|peek|depth` plus the capability operations
  `caps|submit|listen|yield`).
- `internal/hermes/capability_action.go` — the `submit_capability` action
  (full access only), `CapReplyQueue`, `WatchCapResults` (the durable
  consumer the jarvis-chat daemon runs), and `FormatCapResult` (the
  Discord reply; per-image for image.describe).
- `internal/agentjob/continuation.go` — the continuation sidecar:
  `Continuation`, `RenderContinuationMD`/`ParseContinuationMD`, the
  invariant-8 `ContinuationMDFilled` check, `WriteContinuation`/
  `ReadContinuation`, `RecordedResults`/`MissingResults`, and the shared
  `WaitAge`/`WaitRemaining` renderers.
- `internal/agentjob/wait.go` — the waiting state machine (EVB-12):
  `Store.Yield`, `Store.Wake`, `Store.RecordResult`.
- `cmd/jarvis-jobs/yield.go` — `jarvis-jobs yield`, `waiting`, `wake`,
  and `mark-running` (the stand-in-round primitive the Phase 2 gate uses).
- `internal/capworker/capworker.go` — the capworker SDK: queue ensure,
  prefetch-1 consume, the done-marker idempotency, the deadline-before-
  pickup `timeout`, and the confirm-mode result-before-ack.
- `cmd/cap-echo/main.go` — the `cap.echo` test worker on top of the SDK.
- `scripts/e2e-cap-echo.sh` — the Phase 2 wait/wake gate (S1–S4).
