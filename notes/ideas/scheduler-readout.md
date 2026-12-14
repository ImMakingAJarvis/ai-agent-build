# scheduler-readout — the raw RabbitMQ scheduler is a zombie; only plan_epic and the weekly audit are real

Audited 2026-11-26 from live state (RabbitMQ queue depths + consumer list,
`docker logs jarvis-worker` since 11-19, plane-bridge journal, container start
times) + the code (`cmd/worker`, `internal/queue/consumer.go`,
`cmd/sched-audit`, `cmd/sched-tick`, `docs/scheduled-work.md`).

The job framed three containers as "the raw RabbitMQ scheduler":
`jarvis-worker`, `sched-audit`, `sched-tick`. They are not one system — only the
first was ever a real dispatcher. The other two are a cron and a trigger that
feed the agent-job loop. Current state, from the queue depths and logs:

## What each container is actually doing now

- **`jarvis-worker` is a zombie — it has dispatched nothing since 11-20.**
  Last real work: two `plan_epic` jobs from plane-bridge, 11-20 14:17–14:19.
  Then, at **2026-11-22 23:41:07** all five consumer channels logged
  "deliveries channel closed" — the same second the **broker restarted**
  (rabbitmq `StartedAt` 23:41:09). The worker has **no reconnection**:
  `cmd/worker/main.go` opens one AMQP conn at start, `consumeLoop` returns when
  a channel closes (`internal/queue/consumer.go:129`) and is never re-run. The
  process is still "Up" (started 11-19, never restarted) but the live consumer
  list shows **zero consumers on `voice/fix/image/coding/background`**.
  One message is **stuck in `background`** (unconsumed since the channels died;
  plane-bridge has only label-synced since 11-20, so its origin is not
  confirmable from logs — peek it before dropping).
- **Its four "worker" queues have no live producer at all.** `wake-queue`
  (the only `voice` publisher) sits in the `optional` compose profile and is
  not running; `jarvis-chat` routes fix/build through the agentjob store, and
  `image` requests become photo agentjobs — neither touches the raw queues.
  The **only live producer left is plane-bridge's `plan_epic`/`replan_epic`**
  into `background` (fired on-demand when an epic gets a `plan:<model>` label in
  Plane; last fired 11-20). So of the five queues, only `background` matters.
- **`sched-audit` is alive and still useful — but it is a trigger, not a dispatcher.**
  It has `connectWithRetry` + re-consume-on-drop (`cmd/sched-audit/main.go:49,182`),
  so it **survived the 11-22 broker restart** and still holds its consumer on
  `sched.weekly`. It consumed the 11-23 (Mon) tick and enqueued
  `audit-weekly-2026-11-23` **into the agentjob store** — i.e. it *creates a normal
  brain round* for `agent-run` to pick up. It does no dispatching of its own.
- **`sched-tick` fires four cadence queues; only one has a subscriber.**
  `sched.weekly` → sched-audit (consumed). `sched.hourly` = **99 msgs**,
  `sched.daily` = **4**, `sched.monthly` = 0 — the other three cadences fire
  every hour/day/month into queues **nobody drains** (fire-and-forget into the
  void, accumulating since 11-11). Pure overhead.

## Has it done anything since the agent-job loop took over?

No, not as a dispatcher. `agent-run` + `jarvis-jobs next` is the brain's primary
dispatcher; the worker's general text/coding/voice path has no producers and its
consumer is dead. The worker's last *any* dispatch was 11-20 (plan_epic) and
since 11-22 it has done nothing. `sched-audit`/`sched-tick` are still *producing*
(the weekly audit job), but their output lands in the agent-job store — they are
upstream triggers of the new loop, not a competing one. Net: **the only
genuinely live "old scheduler" function is `plan_epic`, and even that is currently
unreachable because the worker can't reconnect.**

## Options

1. **Fix the worker's reconnect and keep it as plan_epic-only (minimal, safe).**
   Port the `connectWithRetry` + re-subscribe loop that `sched-audit` already has
   (or lift both into a shared helper) and add a supervisor that re-establishes
   consumers on channel close. Drop the four dead queues' consumers — keep only
   `background`. Peek + clear the one stuck message. The worker stays, but it can
   no longer silently zombie across a broker restart.
2. **Retire the worker; move `plan_epic` into the agent-job loop (cleanest end state).**
   plane-bridge publishes a `plan` job into the agentjob store (a new class);
   `agent-run` runs the Plan→Decompose→Review pipeline (`internal/planworker`).
   One dispatcher, and the worker + all five raw queues + `wake-queue` go away.
   Higher effort than (1); do it only if we want a single dispatch path.
3. **Stop the cadence leak now (cheap, independent of 1/2).**
   `sched.hourly`/`sched.daily`/`sched.monthly` have no subscribers — either stop
   firing them (sched-tick only needs `weekly` now) or drop the three queues
   (drain the 99/4 first; they are worthless). Keeps the broker tidy and makes
   the "what is the cron for" answer honest.
4. **Retire the weekly audit too, if the think system replaces it.**
   The idle/think system now has a family of topic-specific `*-audit` think jobs
   but no automatic *recurring standing* notes audit. If we adopt a weekly
   `notes-audit` think job (or a backlog line the 08:00 digest re-queues), we can
   retire `sched-audit` + `sched-tick` together and drop all four `sched.*` queues.
   Until then, `sched-audit` is the cheapest reliable weekly-audit mechanism we have.

## Recommendation

Do **1 + 3** now (small, unblocks a stuck job, stops the leak, keeps
`plan_epic` reachable), and **decide 2 vs keep-worker separately**:

1. Fix the worker reconnect (reuse `sched-audit`'s pattern), restart it so it
   drains the stuck `background` message — peek it first to decide drop vs keep.
   Trim its consumers to `background` only.
2. Stop firing `sched.hourly`/`daily`/`monthly` (or drop those queues); keep the
   weekly tick for `sched-audit`.
3. Keep `sched-audit` as the weekly notes audit for now; only retire it (with
   `sched-tick`) if a think-based weekly audit is adopted (option 4).
4. If we want one dispatcher, do option 2 as its own job — but the zombie fix in
   (1) is worth doing regardless, because a broker restart will silently kill
   `plan_epic` again otherwise.

One-line for the digest: **the "old scheduler" is effectively dead — the worker
hasn't dispatched since 11-20 (and went zombie on the 11-22 broker restart, no
reconnect), its four worker queues have no producers, and the only live bits are
plane-bridge's on-demand `plan_epic` and the weekly `sched-audit` trigger that
feeds the agent-job loop.**
