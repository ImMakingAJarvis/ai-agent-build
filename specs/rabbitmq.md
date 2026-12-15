---
id: rabbitmq
name: RabbitMQ broker
summary: AMQP broker for every queue (worker, location, cap.*, flow.*, mailboxes, cadence, events, dead letters) plus MQTT for Home Assistant.
group: plumbing
kind: container
status: active
compose: [rabbitmq]
ports: ["5672 AMQP, 15672 mgmt, 15692 metrics (127.0.0.1)", "1883 MQTT (LAN)"]
health: tcp://rabbitmq:5672
docs: [docs/event-driven.md, docs/scheduled-work.md]
depends_on: []
---

## Purpose

**The broker going forward** — the RabbitMQ→Kafka migration was halted
2026-12-12 (Nathan's decision); RabbitMQ is permanent unless he says
otherwise. Seeing inside the queues (his condition for keeping it):
the dashboard at :8080 shows every queue's depth and pending messages
with dead-letter requeue (`/api/queues`, the queue page), over a
persistent broker connection that reconnects after a dead link, and the
management API/UI on 127.0.0.1:15672 is the raw path.

The message broker. Worker queues `voice`/`fix`/`image`/`coding`/
`background` (priority via `x-max-priority`), location queues
`jobs.gpu|cpu|igpu`, capability queues `cap.<cap>`, reply queues
`flow.<id>`, per-task capability reply queues `taskreplies.<job-id>`
(loop tasks, ELR-1 M6.4), plugin queues `plugin.<id>` (one per registered
plugin), mailboxes `agent.<name>.inbox`, loop events
`loop.events` (runtime events for jobs with driver loop — tool
finished, user message, approval decided, cancel; a consumer acks only
after the effect is on disk), the plane-sync listener's own durable
copy of that fan-out `plane.sync` (bound `loop.events.#`, dead-lettered
like `loop.events`), the inward `plane.inbound` (durable, dead-lettered;
bound to the `events` exchange on `plane.#` — planetask events from
plane-bridge and the plan pipeline, consumed by loopd's planein
consumer), cadence queues `sched.<cadence>`, the
`tasks` and `events` topic exchanges, and the `jarvis.dlx` → `dead`
dead-letter path. The MQTT plugin on 1883 carries the Home Assistant
sensors.

The `taskreplies.*` naming: one per loop task, created on demand by
`EnsureTaskReplyQueue` (durable, with the standard dead-letter args),
never bound to the `tasks` exchange — the capability worker publishes
the Result to it by name through the request's `reply_to` property.
They are intentionally absent from `definitions.json`: there is one per
task, in the hundreds — definitions.json carries the shared queues.

The `plugin.<id>` queues (plg cards, `docs/work-board/plugins-plan.md`):
one durable queue per registered plugin, declared at runtime by the plugin
host (`cmd/plugind`, `internal/plugin/host`) with the standard dead-letter
arguments (`jarvis.dlx` → `dead`), bound to the `events` exchange once for
each pattern in the plugin's manifest `Listens`. On every start the host
re-syncs the bindings — it binds the new patterns and unbinds the ones
that left the manifest, remembering the previous set in
`<dataDir>/plugins/<id>.bindings.json` (AMQP cannot list bindings). The
queues carry events, never work; they are absent from `definitions.json`
like the `taskreplies.*` ones.

The `events` exchange carries three routing-key families beyond the
lifecycle keys (`job.*`, `agent.*`, `window.*`, `lease.*`, `worker.*`,
`sched.*`, `stream.*`): `github.<event>` — two segments, no subject, the
full webhook body, published by github-bridge (`specs/github-bridge.md`);
`plugin.<plugin-id>.<pattern>` — a plugin's own events (e.g.
`plugin.echo.ping`); and `board.<channel>.<action>` — message-board
activity (posts, questions, answers, results, claims, releases; the
board's read model lives in Redis, see docs/event-driven.md "Message
board"). `queue.ParseEventRoutingKey` enforces the segment counts.

## Interfaces

- AMQP 5672, management UI/API 15672, Prometheus 15692, MQTT 1883.
- Every queue is listed with owner/purpose in docs/event-driven.md,
  "Queues".

## Configuration

- `rabbitmq/` mounted at `/etc/rabbitmq` (definitions.json, config).
- Default user from compose env (`RABBITMQ_USER`/`RABBITMQ_PASS`).
- Consumers get the broker from `RABBITMQ_URL`; today it is set inline in
  compose for every service. `scripts/jarvis-rabbit-env` writes the two
  files meant to replace that, from the `rabbitmq-jarvis` secret in the
  jarvis secret store (`jarvis-secrets`, the same store pgq-2 uses):
  `~/.config/jarvis/rabbitmq.env` (`…@rabbitmq:5672/`, for compose
  `env_file:`) and `~/.config/jarvis/rabbitmq-host.env`
  (`…@127.0.0.1:5672/`, for systemd `EnvironmentFile=`), both 0600. On a
  cold broker it also creates the `jarvis` user with the
  configure/write/read `.*` permissions and the `administrator` tag that
  definitions.json used to grant. The secret does not exist on the box
  yet, so the script exits 1 with instructions until
  `jarvis-secrets add rabbitmq-jarvis` has been run; nothing consumes the
  two env files yet either.
- Tests: `bash scripts/jarvis-rabbit-env_test.sh` (fake broker, throwaway
  secret store — it never touches the live one).

## Data

- Named volume `rabbitmq_data`.

## Deploy

    docker compose up -d rabbitmq

Definitions change → restart the broker; consumers re-declare with the
same arguments (a different argument set fails with PRECONDITION_FAILED).

## Verify live

    docker exec jarvis-rabbitmq rabbitmq-diagnostics -q ping
    curl -s -u <user>:<pass> 127.0.0.1:15672/api/queues | head -c 300
    docker exec jarvis-rabbitmq rabbitmqctl -q list_permissions -p /

## Failure modes

- A 0-byte MQTT retained dets file made every boot fail (3,300+
  restarts, 2026-11-04) — the watchdog escalates this; a human deletes it.
- `x-priority` instead of `x-max-priority` made every queue plain FIFO
  (fixed 2026-11-02, PR #134).
- Publish racing a bind is dropped as NO_ROUTE (2026-11-09) — wait for
  consumers or publish mandatory.
- A reply to a non-`flow.*` queue name is confirmed and then dropped.
