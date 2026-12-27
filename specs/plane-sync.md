---
id: plane-sync
name: Plane sync (outward)
summary: Consumes plane.sync — its own durable copy of the loop.events fan-out — and writes the loop's task lifecycle to Plane.
group: plumbing
kind: container
status: active
compose: [plane-sync]
binaries: [cmd/plane-sync]
ports: ["— (no listener)"]
docs: [docs/event-driven.md]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: rabbitmq
    why: "consumes the durable plane.sync queue (bound loop.events.#)"
  - to: plane
    why: "creates the work items and moves their states and comments"
  - to: postgres
    why: "persists the plane sync cursor and item state to the shared Postgres DB"
---

## Purpose

The outward syncer of the M9.2 series (ELR-1): Plane is an event-synced
UI, not the source of truth and not on the hot path. The service
consumes the loop's task-lifecycle loop events on its own durable
`plane.sync` queue (bound `loop.events.#`,
`internal/queue/planesync.go`) — never stealing deliveries from the
loop's own `loop.events` queue — and writes them to Plane:

- `task.submitted` — create the work item (title, summary, parent —
  the payload's `epic` field, else the `PLANE_EPIC_ITEM` default).
  Every item's description ends with the `jarvis-job: <job-id>` marker
  (`queue.JobMarker`), the bridge's second loop-guard signal (pf-5).
  When the payload carries `epic_record: true` (pf-5, the dashboard's
  plan upload) the job is an **epic record**, not a task: the listener
  scaffolds the epic's own Plane project first —
  `planeepic.EnsureProjectFor` with the payload's `project.name`
  (standard states, epic label, every workspace member; the identifier
  is derived and de-collided by `planeepic`, the sender does not choose
  it), then creates the epic item in it with the epic label and records
  the job → item **and** job → project identifier in the map. The
  payload's `state` is ignored for an epic record (its item is
  created in `Planning` — the state a filed plan is worked from). A task whose `parent_job` names another job
  is parented to that job's mirrored item, so a plan's tasks hang under
  their epic record's item.
- `task.ready` — move the item to In Progress. **Not wired**: no
  publisher emits `task.ready` (2026-12-21), so this never fires.
- `task.done` — post the summary as a comment, then move the item to
  Done (Blocked when the payload `status` is `failed`). **Half-wired in
  practice** (verified live 2026-12-22): the failure half lands, the
  success half does not. Of the 428 items in the map, 12 ever took a
  second event and all 12 are `Blocked`; none is `Done`. The 20 most
  recently updated items are all `Backlog`, five of them jobs whose
  queue status is `done` (`fix-0665472f` → AAB-490,
  `review-cc5e058f-c1` → AAB-488, `review-df29df97-c4` → AAB-489,
  `review-9ee11279` → AAB-487, `review-8353e263` → AAB-484). Cause:
  `task.done` has exactly one publisher, `runtime/loop`'s
  `acceptancePass` (runtime/loop/loop.go:846) — a job settled by any
  other path (`internal/errq`, `runtime/loop/tick.go`, the queue's own
  settle) publishes nothing, so its item stays in `Backlog`. The
  listener's own "no Plane item for job; skipping" line has never
  appeared in the container log, so the events never reach the broker
  rather than being dropped on arrival. Tracked as imp-20261221-ee3eaa.
- `user.message` — post the text as a comment.

Every comment it posts carries the `plane-sync: ` prefix and the writes
go out as the bot: together they are the echo guard — plane-bridge
drops the bot's own webhooks and skips its own prefixed comments, so
the sync never feeds back on itself.

It writes only the items it creates: the board refs agents name
(`ELR-69`, …) belong to plane-bridge's outbox syncer. The full split —
and the gaps verified in it on 2026-12-21 — is specs/plane.md,
"Ownership split — who writes Plane".

## Interfaces

- Consumes `plane.sync` (prefetch 1, manual ack; a failed apply is
  nacked with requeue, an undecodable body is rejected without requeue
  and dead-letters with a reason).
- Job-to-item map file `PLANE_SYNC_MAP`
  (default `~/.local/share/jarvis/plane-sync/map.json`): `items`
  (job id → Plane work item id), `applied` (event ids) and, since pf-5,
  `projects` (job id → the project identifier its item lives in — an
  epic record's lifecycle writes have to name that project, not the
  default one). plane-bridge reads the same file read-only for its loop
  guard (`BRIDGE_MIRROR_MAP`).
- Writes through the plane v1 API (`CreateWorkItem`, `SetState`,
  `AddComment`); state names are resolved once per project and cached.
- No listener, no probe: the spec names no `health:` target, so the
  service is absent from `/api/map/health` and its node on `/map`
  renders "no health probe in its spec" (verified 2026-12-22 against
  http://111.1.2.27:8080/map). Liveness is only visible as the
  `plane.sync` queue's consumer count in RabbitMQ.
- Logs: the create is the only success line (`planesync: created Plane
  item`). A comment or a state move writes nothing to the log, so a
  dead lifecycle path is invisible in `docker logs jarvis-plane-sync` —
  which is how the `task.done` gap above went unnoticed.

## Configuration

- `PLANE_URL`, `PLANE_API_KEY` — required (the bot key); from
  `agent.env`.
- `PLANE_WORKSPACE` — default `jarvis`.
- `PLANE_PROJECT` — project id or identifier the items are created in
  (default `AAB`), resolved to its id at startup.
- `PLANE_EPIC_ITEM` — optional default parent work item.
- `RABBITMQ_URL` — the broker (compose sets the in-network URL).
- `PLANE_SYNC_MAP` — map file path (default
  `~/.local/share/jarvis/plane-sync/map.json`).

## Data

- `map.json` — `{"items": {<job id>: <Plane work item id>},
  "applied": {<job id>: [<applied event ids>]}}`. `items` is written
  before the `task.submitted` delivery is acked (a crash cannot lose
  the mapping); `applied` is the per-event-id idempotency record, so a
  redelivered event makes no second comment or state move.

## Deploy

    docker compose --profile loop build plane-sync
    docker compose --profile loop up -d plane-sync

It is profile `loop` (it runs with the event loop, not the default
stack). The queue is durable, so events published before the service
first starts are consumed on the first connect.

## Verify live

Create a throwaway task through the loopd API and watch the Plane item
appear and move:

    TOK=$(cat /home/agent/.local/share/jarvis/secrets/loopd-token)
    curl -s -X POST -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
      -d '{"title":"plane-sync verify","prompt":"reply with ok and stop"}' \
      http://127.0.0.1:9110/v1/tasks
    # the item appears in $PLANE_PROJECT within a second or two

Only the **create** is verifiable this way today (last verified
2026-12-22: AAB-490 for `fix-0665472f`, log line
`planesync: created Plane item`). Do not wait for the moves: In
Progress cannot happen (`task.ready` has no publisher) and Done cannot
happen on the success path (`task.done` reaches the broker only from
`acceptancePass`) — see the `task.done` bullet above and
imp-20261221-ee3eaa. The item will sit in `Backlog`. Check the
consumer instead of the card:

    docker exec jarvis-rabbitmq rabbitmqctl list_queues name messages consumers \
      | grep plane.sync          # want: plane.sync  0  1
    jarvis-board item <item-uuid>   # the mirrored card and its state

## Failure modes

- Plane 429 — the client returns it at once (MaxRateAttempts 1) and
  the syncer's bounded backoff sleeps out the Retry-After (capped);
  after the attempt budget the event is nacked with requeue, so it is
  retried and eventually dead-letters with a reason — never lost.
- Corrupt map file — logged at startup and started empty: the mapping
  is lost (a re-published `task.submitted` makes a visible duplicate
  item), but the listener runs instead of being unable to start. The
  `jarvis-job:` description marker still keeps the bridge's loop guard
  from turning such an item back into a job (pf-5).
- Epic project scaffold fails (Plane 4xx/429 on the project create) —
  the epic record's `task.submitted` is nacked with requeue and retried;
  the job store still holds the record, so nothing is lost, only the
  mirror lags. Members are added best-effort: a failure there is logged
  and the item is still created.
- Broker down at startup — a retry loop waits (30 s) until the broker
  is up; the durable queue holds the events, so nothing is lost by
  waiting. A mid-run broker death stops the consumer, which
  reconnects and resumes (redeliveries are idempotent per event id).
- Plane down at startup — the project-id resolution retries until
  Plane answers; the queue holds the events meanwhile.

- **Error queue (eq-3).** A delivery rejected without requeue (an undecodable loop event) goes to dead letters and is reported to `internal/errq` (source `plane-sync`, anchor entry keyed by a hash of the body, so a redelivery is one report). Needs the job store and `settings.json` under `~/.local/share/jarvis` (already mounted).
