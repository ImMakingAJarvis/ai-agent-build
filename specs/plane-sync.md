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
  - to: rabbitmq
    why: "consumes the durable plane.sync queue (bound loop.events.#)"
  - to: plane
    why: "creates the work items and moves their states and comments"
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
- `task.ready` — move the item to In Progress.
- `task.done` — post the summary as a comment, then move the item to
  Done (Blocked when the payload `status` is `failed`).
- `user.message` — post the text as a comment.

Every comment it posts carries the `plane-sync: ` prefix and the writes
go out as the bot: together they are the echo guard — plane-bridge
drops the bot's own webhooks and skips its own prefixed comments, so
the sync never feeds back on itself.

## Interfaces

- Consumes `plane.sync` (prefetch 1, manual ack; a failed apply is
  nacked with requeue, an undecodable body is rejected without requeue
  and dead-letters with a reason).
- Job-to-item map file `PLANE_SYNC_MAP`
  (default `~/.local/share/jarvis/plane-sync/map.json`).
- Writes through the plane v1 API (`CreateWorkItem`, `SetState`,
  `AddComment`); state names are resolved once per project and cached.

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
    # the item appears in $PLANE_PROJECT, moves to In Progress on the
    # next claim, and to Done (or Blocked) with a "plane-sync: "
    # summary comment when the task finishes

## Failure modes

- Plane 429 — the client returns it at once (MaxRateAttempts 1) and
  the syncer's bounded backoff sleeps out the Retry-After (capped);
  after the attempt budget the event is nacked with requeue, so it is
  retried and eventually dead-letters with a reason — never lost.
- Corrupt map file — logged at startup and started empty: the mapping
  is lost (a re-published `task.submitted` makes a visible duplicate
  item), but the listener runs instead of being unable to start.
- Broker down at startup — a retry loop waits (30 s) until the broker
  is up; the durable queue holds the events, so nothing is lost by
  waiting. A mid-run broker death stops the consumer, which
  reconnects and resumes (redeliveries are idempotent per event id).
- Plane down at startup — the project-id resolution retries until
  Plane answers; the queue holds the events meanwhile.

- **Error queue (eq-3).** A delivery rejected without requeue (an undecodable loop event) goes to dead letters and is reported to `internal/errq` (source `plane-sync`, anchor entry keyed by a hash of the body, so a redelivery is one report). Needs the job store and `settings.json` under `~/.local/share/jarvis` (already mounted).
