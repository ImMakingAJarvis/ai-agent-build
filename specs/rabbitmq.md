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
(loop tasks, ELR-1 M6.4), mailboxes `agent.<name>.inbox`, loop events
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

## Interfaces

- AMQP 5672, management UI/API 15672, Prometheus 15692, MQTT 1883.
- Every queue is listed with owner/purpose in docs/event-driven.md,
  "Queues".

## Configuration

- `rabbitmq/` mounted at `/etc/rabbitmq` (definitions.json, config).
- Default user from compose env (`RABBITMQ_USER`/`RABBITMQ_PASS`).
- **Env files** — consumers get the broker from `RABBITMQ_URL`. Two env
  files are rendered by `scripts/jarvis-rabbit-env` from the `rabbitmq-jarvis`
  secret (the same jarvis-secrets store pgq-2 uses for Postgres):
  - `/home/agent/.config/jarvis/rabbitmq.env` — `RABBITMQ_URL=amqp://jarvis:<pw>@rabbitmq:5672/`
    for docker-compose services via `env_file:`.
  - `/home/agent/.config/jarvis/rabbitmq-host.env` — the same URL with
    `127.0.0.1:5672` instead of `rabbitmq:5672`, for host processes via
    systemd `EnvironmentFile=`.

  Both files are mode 0600. The secret is written only to stdin (never in
  argv or process list). Today, compose still sets `RABBITMQ_URL` inline
  for every service; the env files are the path forward.

- **Cold start** — `rabbitmq/definitions.json` no longer defines the
  `users` or `permissions` blocks (they are empty arrays). The `jarvis`
  broker user is created **only** by `scripts/jarvis-rabbit-env` from the
  secret, when `rabbitmqctl list_users` shows it is absent. The script
  grants configure/write/read `.*` permissions and the `administrator`
  tag (which definitions.json used to grant). If the secret does not
  exist, the script exits 1 with instructions until
  `jarvis-secrets add rabbitmq-jarvis` has been run.

- **TLS listener** — the broker runs a TLS listener on port 5671 for
  off-LAN connections: `listeners.tcp.default = 5672` plus
  `listeners.ssl.default = 5671` in `rabbitmq.conf`. The certificate is
  issued with `jarvis-ca issue rabbitmq IP:111.1.2.27,DNS:rabbitmq
  /var/lib/jarvis/rabbitmq-tls 999:999`, bind-mounted read-only at
  `/etc/rabbitmq/tls`, and readable by the broker uid. Verification is
  `verify = verify_none` and `fail_if_no_peer_cert = false` (server auth
  only, no client certificates). The port is bound to 111.1.2.27 only.

- **Per-node users** — remote capworker nodes use least-privilege users
  named `node-<name>`, created **only** by `scripts/jarvis-node add`.
  Each user gets inbox-scoped permission regexes (the node can write to
  its own inbox and read/write its assigned capability queues, but not
  admin queues or other nodes' inboxes). See `docs/remote-capworker.md`
  for the full permission model.

- **Password rotation and rollback** — a single-window operation:
  1. Audit `rabbitmqctl list_connections user peer_host protocol` for
     external `jarvis` clients (remote nodes, not localhost).
  2. Confirm `resourced /state` shows no open voice call.
  3. Write both env files (`scripts/jarvis-rabbit-env` with the new
     password already in the secret).
  4. `docker exec -i jarvis-rabbitmq rabbitmqctl change_password jarvis`
     with the new password on stdin.
  5. `scripts/jarvis-infra-restart rabbitmq --yes` (or `docker compose
     restart rabbitmq` from the deploy tree).
  6. Restart consumers (compose services pick up the new env file; host
     services reload their `EnvironmentFile=`).
  7. Verify with `jarvis-mq caps` (the health check submits a job and
     waits for a result).

  **Rollback**: `change_password` back to the old secret
  `rabbitmq-jarvis-old` (kept for 7 days after a rotation), revert the
  env files, restart the same list.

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
