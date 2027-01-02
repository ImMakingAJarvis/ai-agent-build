---
id: switchboard
name: Switchboard (wait/wake)
summary: Owns the listeners that wake a parked job when its result lands on a flow queue; forward and notify actions too.
group: plumbing
kind: container
status: active
compose: [switchboard]
binaries: [cmd/switchboard]
ports: ["9103 metrics (compose network)"]
health: http://switchboard:9103/metrics
docs: [docs/event-driven.md]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: rabbitmq
    why: "peeks every listened queue"
  - to: jarvis-jobs
    why: "records results and wakes waiting jobs in the store"
  - to: discord
    why: "notify listeners"
  - to: github-poller
    why: "its github.pull_request events: a merge wakes the job that asked for it"
  - to: plane-bridge
    why: "yield/wake comments on board-mapped jobs, queued in the board outbox (ELR-69) that the bridge delivers"
  - to: postgres
    why: "persists durable listener records and results to the shared Postgres DB"
---

## Purpose

EVB-14. Durable listener records ("when a message lands on queue Q, do
A") — wake a waiting job, forward to another queue, or notify Discord. A
wake peeks (does not consume) so the woken round reads the result itself.
Times out waits whose deadline passed (reason `timeout`): the timeout
pass scans EVERY waiting job in the store, not just the ones with a
registered listener — a yield parks the job on a corr that may never
arrive on a listener queue (a detached bench, a gate, an owner reply),
and its `--wait-until` deadline must still fire. The listener's Timeout
is only a fallback when the job carries no deadline, and its
notify-on-timeout action only applies when the listener exists.
Resubscribes after a broker restart.

**PR merges settle job questions.** The switchboard also consumes
`question.merges`, a durable queue bound to `github.pull_request` on the
`events` exchange (published by github-poller, one poll a minute). When a PR
merges, every open `jarvis-jobs ask` question that waits for it is settled
and its job woken with its continuation, as an owner reply would do
(`agentjob.Store.PRMerged`). The question file holds what each job waits
for, so a reply leaves no listener behind. Events of other kinds are acked
and dropped.

## Interfaces

- Listener records are created by `jarvis-mq listen` / `ask --wake`.
- Prometheus at `:9103/metrics` (`switchboard_*`).

## Configuration

- `RABBITMQ_URL`, `LISTEN_ADDR`, `JARVIS_CONF`; `env_file: agent.env`.

## Data

- One JSON file per listener under `~/.local/share/jarvis/listeners/`.

## Deploy

    docker compose build switchboard && docker compose up -d switchboard

## Verify live

    docker logs --tail 20 jarvis-switchboard    # "PR #N merged: woke job ..."
    # RabbitMQ management UI: question.merges exists and stays near 0 messages
    jarvis-mq listeners
    bash scripts/e2e-cap-echo.sh          # full submit → yield → wake gate

## Failure modes

- Nil connection after a failed reconnect → SIGSEGV on broker restart
  (fixed 2026-11-09, EVB-17).
- **Broker restart measured survivable, but a waiting job can lose its
  wake deadline (2026-12-21, 14:58Z).** jarvis-rabbitmq was restarted by
  hand while switchboard was up. switchboard logged
  `broker unreachable, retrying next pass` for 5 s, then
  `reconnected to broker, resuming listener queues`, and woke jobs again
  normally — no crash, no exit. The one casualty was a job whose wake
  deadline fell inside the gap (`gate-1797865067-s4 timed out waiting`,
  deadline 14:59:25Z): the broker being away burns the same clock a
  parked job's deadline is measured on, and nothing extends it. A job
  parked on a corr during a broker restart can therefore time out for a
  reason that has nothing to do with the worker it is waiting on.
- Timeout pass keyed on listener files (fixed 2026-11-28,
  chat-1795918219-4739): a job yielded without a live listener (a plain
  `jarvis-jobs yield` on a detached-bench corr) was invisible to the
  timeout pass — its deadline never fired and it parked for days while
  its dependents sat dep-blocked and think jobs took the idle machine.
  The pass now scans all waiting jobs; the picker additionally holds
  think jobs while any job is stalled past its wake deadline
  (Store.StalledWaiting, cmd/jarvis-jobs nextRunnable).

- **Error queue sweep (eq-3).** The timeout pass first runs `errq.Sweep`: a job parked on `error-fix:<id>` whose fix deadline passed is failed ("error fix timed out after N min") before the generic stalled-wake runs. Needs the job store (already mounted).
