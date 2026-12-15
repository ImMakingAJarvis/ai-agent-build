---
id: rabbitmq
name: RabbitMQ broker
summary: AMQP broker for every queue (worker, location, cap.*, flow.*, mailboxes, cadence, events, dead letters) plus MQTT for Home Assistant.
group: plumbing
kind: container
status: active
compose: [rabbitmq]
ports: ["5672 AMQP, 15672 mgmt, 15692 metrics (127.0.0.1)", "1883 MQTT (LAN)", "5671 AMQPS (111.1.2.27 only)"]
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

The `plugin.*` naming: one durable queue per plugin
(`internal/queue/pluginq.go`), created on demand by `EnsurePluginQueue`
with the standard dead-letter args and bound to the `events` exchange on
every routing-key pattern the plugin's manifest declares
(`plugin.<id>.<pattern>`), so a slow plugin backs up only its own queue.
The patterns are re-synced on every start: the host hands back the set it
bound last time and `EnsurePluginQueue` binds the new ones, unbinds the
dropped ones and returns them. Deliveries go through `ConsumePlugin`
(its own prefetch) and share the loop-events delivery budget —
`applyRetryBudget` in `pluginq.go` is the one retry/dead-letter helper,
called by both `ConsumePlugin` and `ConsumeLoopEvents`: under
`MaxAttempts` a failed delivery is republished on the key it arrived on
with `x-attempts` bumped, at `MaxAttempts` it is rejected without requeue
and dead-letters. `PublishEventConfirmed` is the confirmed (broker-acked)
sibling of `EventPublisher.Publish` for the publishers that must not lose
an event — board posts, agent events, github-bridge.

## Interfaces

- AMQP 5672 (127.0.0.1), management UI/API 15672, Prometheus 15692,
  MQTT 1883 (all interfaces, for the HA box), AMQPS 5671 bound to
  `111.1.2.27` only — never a bare `5671:5671`, which would expose it on
  every interface including the WAN-facing ones.
- Every queue is listed with owner/purpose in docs/event-driven.md,
  "Queues".

## Configuration

- `rabbitmq/` mounted at `/etc/rabbitmq` (definitions.json, config).
- `/var/lib/jarvis/rabbitmq-tls` mounted at `/etc/rabbitmq/tls:ro` —
  the TLS material for 5671, read-only (the container must not write
  into the CA-managed directory). Issued with:

      jarvis-ca issue rabbitmq IP:111.1.2.27,DNS:rabbitmq \
          /var/lib/jarvis/rabbitmq-tls 999:999

- Default user from compose env (`RABBITMQ_USER`/`RABBITMQ_PASS`);
  `RABBITMQ_PASS` has **no inline default** — `docker compose config`
  fails with `:?` if it is unset, so a box that has not been provisioned
  says so instead of booting a broker with a known password.
- Client credentials are **never inline in the compose file**. Every
  consumer reads `RABBITMQ_URL` from `env_file:
  /home/agent/.config/jarvis/rabbitmq.env` (0600, pointing at
  `rabbitmq:5672`); host processes read
  `/home/agent/.config/jarvis/rabbitmq-host.env` (same URL on
  `127.0.0.1:5672`). Both are written by `scripts/jarvis-rabbit-env`
  from the `rabbitmq-jarvis` secret. The compose edit that moved the 23
  consumers onto the env file left the broker's own 5672 behaviour
  untouched.
- The same script also writes `/home/agent/.config/jarvis/rabbitmq-pass.env`
  (0600, `RABBITMQ_PASS=<password>` only) — the bare value compose
  interpolates with `:?` for the broker's own `RABBITMQ_DEFAULT_PASS`.
  It is read via `EnvironmentFile=` by `jarvis-stack.service`, and loaded
  into the environment by `jarvis-deploy-apply`, which runs through a bare
  `systemd-run` unit and would otherwise have no `RABBITMQ_PASS` at all
  (2026-12-15: every image build failed with "required variable
  RABBITMQ_PASS is missing a value").
- Tests: `bash scripts/jarvis-rabbit-env_test.sh` (fake broker, throwaway
  secret store — it never touches the live one).

## Data

- Named volume `rabbitmq_data`.

## Deploy

    docker compose up -d rabbitmq

Definitions change → restart the broker; consumers re-declare with the
same arguments (a different argument set fails with PRECONDITION_FAILED).

Before the first `up`: `/home/agent/.config/jarvis/rabbitmq.env` and
`rabbitmq-host.env` must exist (they are `env_file:` inputs — compose
refuses to start the whole project when one is missing) and
`RABBITMQ_PASS` must be reachable — `scripts/jarvis-rabbit-env` writes it
as `rabbitmq-pass.env` next to them, `jarvis-stack.service` reads that
file via `EnvironmentFile=` and `jarvis-deploy-apply` loads it itself.
`scripts/jarvis-rabbit-env` writes all three from the `rabbitmq-jarvis`
secret and creates the broker user on a cold volume.

## Verify live

    docker exec jarvis-rabbitmq rabbitmq-diagnostics -q ping
    curl -s -u <user>:<pass> 127.0.0.1:15672/api/queues | head -c 300
    docker exec jarvis-rabbitmq rabbitmqctl -q list_permissions -p /
    # the LAN-only TLS listener, from this box:
    openssl s_client -connect 111.1.2.27:5671 -servername rabbitmq </dev/null 2>&1 | head -3
    # no consumer may carry an inline broker URL:
    ! grep -q 'jarvis-local' docker-compose.yml

## Failure modes

- `docker compose up` refuses the whole project when
  `/home/agent/.config/jarvis/rabbitmq.env` is absent — by design (a
  consumer starting without `RABBITMQ_URL` would silently fall back to
  `localhost`), but it means provisioning the env files precedes any
  deploy of a compose file that names them.

- A 0-byte MQTT retained dets file made every boot fail (3,300+
  restarts, 2026-11-04) — the watchdog escalates this; a human deletes it.
- `x-priority` instead of `x-max-priority` made every queue plain FIFO
  (fixed 2026-11-02, PR #134).
- Publish racing a bind is dropped as NO_ROUTE (2026-11-09) — wait for
  consumers or publish mandatory.
- A reply to a non-`flow.*` queue name is confirmed and then dropped.
