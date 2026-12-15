---
id: plugin-weekly-audit
name: Weekly audit plugin
summary: The weekly notes & files audit — a sched.weekly tick enqueues one idempotent brain round, moved out of cmd/sched-audit.
group: plugins
kind: plugin
status: optional
plugins: [weekly-audit]
health: http://plugind:9120/plugins/weekly-audit/health
docs: [docs/plugins.md, docs/scheduled-work.md]
depends_on:
  - to: plugind
    why: "the host that runs it (queue plugin.weekly-audit, the switch, the delivery)"
  - to: rabbitmq
    why: "plugin.weekly-audit bound to events on sched.weekly.tick"
  - to: jarvis-jobs
    why: "Env.Enqueue puts the audit-weekly-<week> job in the agentjob store"
---

## Purpose

Weekly audit (plg-10, `docs/work-board/plugins-plan.md`) moves the
sched-audit tick logic out of `cmd/sched-audit` into a plugin. On each
`sched.weekly` tick it enqueues **one agentjob** — a brain round
(class `background`, driver `local`, priority 1, source `sched-audit`)
that audits the notes and instruction files the brain relies on and
writes `notes/audits/audit-<date>.md` under the three buckets (Still
needed / Could use changing / Should be removed). It does not call the
model itself: enqueuing a job is the established way to have the brain
do work, and the existing agent-run loop runs the round.

## Interfaces

- Listens on `sched.weekly.tick` (the host binds the durable
  `plugin.weekly-audit` queue to the `events` exchange on that pattern —
  the same routing key `cmd/sched-tick` fires at the weekly boundary).
- Enqueues through `Env.Enqueue` (the one queue, `Store.Ingest`).
- Health: `GET http://plugind:9120/plugins/weekly-audit/health`.
- Emits no events of its own; the audit round's `agent.<job>.*` events
  come from the agent-run loop as usual.

## Configuration

- One setting, declared in the manifest: `anchor` (enum of the seven
  weekday names, default `monday`) — the weekday the audit week starts
  on; the tick that crosses it opens a new audit week. `sched.WeekKey`
  computes the week key from the tick's local time and the anchor.
- `DefaultEnabled` true: it runs as soon as plugind is up (it replaces
  the sched-audit container at the cutover). `Concurrency` 1, `Timeout`
  30 s, attempt budget `queue.MaxAttempts` (3, host-enforced).

## Data

- No store of its own. The only artifact is the audit job in the
  agentjob store, idempotent per week: its id embeds the anchor-day date
  (`audit-weekly-2026-11-09`), so a redelivered tick or a manual fire in
  the same week finds the job already enqueued (`added=false`) and is a
  logged no-op.

## Deploy

- Ships inside the `plugind` image, registered in
  `internal/plugins/registry.go` (`weeklyaudit.New()`); no deploy of its
  own.
- Cutover from `cmd/sched-audit` (plan plg-10, retirement steps — the
  sched-audit container still runs today, so they are pending, not done):
  1. deploy plugind with this plugin enabled and fire a tick
     (`docker compose run --rm sched-tick fire weekly`) — one
     `audit-weekly-<week>` job appears;
  2. `jarvis-mq depth sched.weekly` (drain), `jarvis-mq delete
     sched.weekly`, and drop the queue from `rabbitmq/definitions.json`;
  3. remove `cmd/sched-audit`, its compose service and
     `specs/sched-audit.md` in one PR. Until then both consumers can run:
     the job id is per-week idempotent, so a duplicate tick enqueues
     nothing twice.

## Verify live

```sh
docker compose run --rm sched-tick fire weekly
jarvis-jobs list | grep audit-weekly        # one job for this week
jarvis-jobs show audit-weekly-<week>        # the audit instructions
```

The job then runs as a normal brain round; the report lands at
`notes/audits/audit-<date>.md` and the round Discord-notifies a summary.
A second fire in the same week logs
`weekly-audit: already queued — duplicate tick, skipping` and enqueues
nothing.

## Failure modes

- A malformed tick, a bad anchor or a store failure is returned: the
  host retries within the attempt budget and dead-letters — the tick is
  never silently lost.
- A duplicate tick is not a failure: the idempotent job id makes it a
  no-op (that is the designed behaviour, logged at info).
- The tick crossing while plugind is down waits in the durable
  `plugin.weekly-audit` queue and is delivered on start — the audit is
  late, not lost (unlike a missed boundary, which sched-tick never
  replays).
- As with every plugin, a panic is recovered per delivery and repeated
  failures trip the breaker (health 503).