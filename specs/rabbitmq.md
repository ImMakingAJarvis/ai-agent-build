---
id: rabbitmq
name: RabbitMQ broker
summary: AMQP broker for every queue (worker, location, cap.*, flow.*, mailboxes, cadence, dispatch doorbells, events, dead letters) plus MQTT for Home Assistant.
group: plumbing
kind: container
status: active
compose: [rabbitmq]
ports: ["5672 AMQP, 15672 mgmt, 15692 metrics (127.0.0.1)", "1883 MQTT (all interfaces, authenticated)", "5671 AMQPS (111.1.2.27 only)"]
health: tcp://rabbitmq:5672
docs: [docs/event-driven.md, docs/scheduled-work.md]
depends_on: []
---

## Purpose

**The broker going forward** — the RabbitMQ→Kafka migration was halted
2026-12-12 and Kafka was retired 2026-12-15 (Nathan's decision on
Discord); RabbitMQ is permanent unless he says otherwise. Seeing inside the queues (his condition for keeping it):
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
consumer), `question.merges` (durable, dead-lettered; bound to `events` on
`github.pull_request`, consumed by the switchboard: a merge wakes the job
that asked for it), cadence queues `sched.<cadence>`, the
`tasks` and `events` topic exchanges, and the `jarvis.dlx` → `dead`
dead-letter path. The MQTT plugin on 1883 carries the Home Assistant
sensors.

**The dispatch exchange and the doorbell queues** (plan task
queue-dispatch, `internal/queue/dispatch.go`): the durable topic
exchange `dispatch` carries one doorbell per pending job-store event —
published by jobsd (`specs/jobsd.md`) from `job_outbox` rows, routing
key `<pool>.<affinity>` (`queue.DoorbellKey`). Every key has its own
queue `dispatch.<key>` (e.g. `dispatch.default.box`,
`dispatch.default.photo`), durable, declared with

- `x-max-length: 100`,
- `x-overflow: drop-head` — the oldest doorbell is shed when the cap is
  hit, and
- `x-message-ttl: 3600000` (1 h) — an unconsumed doorbell expires on
  its own.

That is the point of the arguments: a doorbell is a *wake-up signal*, not
the work itself (the job lives in the database), so a backlog nobody is
draining can never grow without bound and a stale signal dies instead of
waking a worker an hour late. Messages carry the AMQP message id
`jobq-<outboxID>` so consumers dedupe redeliveries. Queues are declared
on demand by whoever publishes or waits (jobsd up front for
`JARVIS_JOBSD_DOORBELL_KEYS`, lazily per key on first publish) — they
are not in `definitions.json`. Full flow: docs/event-driven.md, "The job
doorbell".

The `taskreplies.*` naming: one per loop task, created on demand by
`EnsureTaskReplyQueue` (durable, with the standard dead-letter args),
never bound to the `tasks` exchange — the capability worker publishes
the Result to it by name through the request's `reply_to` property.
They are intentionally absent from `definitions.json`: there is one per
task, in the hundreds — definitions.json carries the shared queues.

The `plugin.*` naming (plg cards, `docs/work-board/plugins-plan.md`): one
durable queue per registered plugin (`internal/queue/pluginq.go`),
created on demand by `EnsurePluginQueue` — declared at runtime by the
plugin host (`cmd/plugind`, `internal/plugin/host`) with the standard
dead-letter arguments (`jarvis.dlx` → `dead`) — and bound to the `events`
exchange on every routing-key pattern the plugin's manifest `Listens`
declares (`plugin.<id>.<pattern>`), so a slow plugin backs up only its
own queue. The patterns are re-synced on every start: the host hands back
the set it bound last time — remembered in
`<dataDir>/plugins/<id>.bindings.json`, because AMQP cannot list
bindings — and `EnsurePluginQueue` binds the new ones, unbinds the
dropped ones and returns them. The queues carry events, never work; they
are absent from `definitions.json` like the `taskreplies.*` ones.
Deliveries go through `ConsumePlugin` (its own prefetch) and share the
loop-events delivery budget — `applyRetryBudget` in `pluginq.go` is the
one retry/dead-letter helper, called by both `ConsumePlugin` and
`ConsumeLoopEvents`: under `MaxAttempts` a failed delivery is republished
on the key it arrived on with `x-attempts` bumped, at `MaxAttempts` it is
rejected without requeue and dead-letters. `PublishEventConfirmed` is the
confirmed (broker-acked) sibling of `EventPublisher.Publish` for the
publishers that must not lose an event — board posts, agent events,
github-bridge.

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

- AMQP 5672 (127.0.0.1), management UI/API 15672, Prometheus 15692,
  MQTT 1883 (all interfaces, for the HA box), AMQPS 5671 bound to
  `111.1.2.27` only — never a bare `5671:5671`, which would expose it on
  every interface including the WAN-facing ones.
- Every queue is listed with owner/purpose in docs/event-driven.md,
  "Queues".

## Configuration

- `rabbitmq/` mounted at `/etc/rabbitmq` (definitions.json, config).
- `consumer_timeout` is 4 hours (default 30 minutes): a task card holds
  its delivery unacked for up to three 45-minute attempts. A change here
  needs a broker restart.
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
- The compose interpolation variable itself: `scripts/jarvis-rabbit-env`
  also writes `/home/agent/.config/jarvis/rabbitmq-pass.env` (0600,
  `RABBITMQ_PASS=…`). Two consumers run compose outside a login shell
  and read it: `jarvis-stack.service` (`EnvironmentFile=-…`) and
  `jarvis-deploy-apply` (`ensureRabbitmqPass`, specs/jarvis-deploy-apply.md
  — systemd-run inherits no environment). The same run merges the
  variable into the deploy tree's `.env` (`JARVIS_DEPLOY_TREE`, default
  `/home/agent/deploy/ai-agent-build/.env`, 0600, other keys preserved),
  which is how a plain `docker compose …` there — or an older
  deploy-apply binary — interpolates too.
- Tests: `bash scripts/jarvis-rabbit-env_test.sh` (fake broker, throwaway
  secret store — it never touches the live one or the real deploy tree).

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
  the one the mount bullet above issues, bind-mounted read-only at
  `/etc/rabbitmq/tls`, and readable by the broker uid. Verification is
  `verify = verify_none` and `fail_if_no_peer_cert = false` (server auth
  only, no client certificates). The port is bound to 111.1.2.27 only.

- **MQTT auth posture (verified live 2026-12-21)** — the `rabbitmq_mqtt`
  plugin (3.13.7) authenticates through the same internal backend as
  AMQP; there is no anonymous path. Probes from this box
  (`scripts/mqtt_probe.py`, against both `127.0.0.1:1883` and the LAN
  address `111.1.2.27:1883`): no credentials → CONNACK rc=4 (refused);
  `guest`/`guest` → rc=4 — the `guest` user does not exist at all
  (compose sets `RABBITMQ_DEFAULT_USER`, and provisioning never creates
  guest); `jarvis` credentials → accepted, with all eleven
  `jarvis/sensor/*` topics plus `jarvis/availability` arriving live.
  Port 1883 is published on **all interfaces** with no host firewall rule
  in front of it (Docker's iptables accept it), so authentication is the
  only gate — and it holds. Anonymous writes are therefore impossible,
  and binding MQTT to localhost would buy nothing while the HA box on the
  LAN must subscribe; if the LAN exposure ever becomes unwanted, the fix
  is a firewall allow for the HA box's IP, not the bind.
  Auditor's note: on 3.13.7 MQTT connections do **not** appear in
  `rabbitmqctl list_connections` (verified 2026-12-21: an open,
  authenticated MQTT connection was absent from the listing) — never
  conclude "no MQTT clients" from that command.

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

The compose service carries a healthcheck (`rabbitmq-diagnostics -q
ping`, 5s interval, 30s start period) since 2026-12-17, so dependents
can gate on `service_healthy` — loopd does, after a stack restart left
it dialing a broker that was still booting.

Provisioning is one command, `scripts/jarvis-rabbit-env`: it reads the
`rabbitmq-jarvis` secret and writes `rabbitmq.env`,
`rabbitmq-host.env` and `rabbitmq-pass.env` (all 0600), merges
`RABBITMQ_PASS` into the deploy tree's `.env`, and creates the broker
user on a cold volume. Before the first `up` all three must exist —
the two URL files are `env_file:` inputs (compose refuses to start the
whole project when one is missing) and compose cannot even parse the
file without `RABBITMQ_PASS`. Re-running is idempotent; an existing
broker user keeps its password (rotating it is a separate, deliberate
job: change the secret, `rabbitmqctl change_password`, recreate every
consumer and restart the host services).

## Verify live

    docker exec jarvis-rabbitmq rabbitmq-diagnostics -q ping
    curl -s -u <user>:<pass> 127.0.0.1:15672/api/queues | head -c 300
    docker exec jarvis-rabbitmq rabbitmqctl -q list_permissions -p /
    # the LAN-only TLS listener, from this box:
    openssl s_client -connect 111.1.2.27:5671 -servername rabbitmq </dev/null 2>&1 | head -3
    # the MQTT auth posture (each exits 0 when the expectation holds:
    # anon/guest refused, auth accepted with topics flowing):
    python3 scripts/mqtt_probe.py anon 111.1.2.27
    python3 scripts/mqtt_probe.py guest 111.1.2.27
    python3 scripts/mqtt_probe.py auth 111.1.2.27
    # no consumer may carry an inline broker URL:
    ! grep -q 'jarvis-local' docker-compose.yml

## Failure modes

- `docker compose up` refuses the whole project when
  `/home/agent/.config/jarvis/rabbitmq.env` is absent — by design (a
  consumer starting without `RABBITMQ_URL` would silently fall back to
  `localhost`), but it means provisioning the env files precedes any
  deploy of a compose file that names them.

- The same class of failure hit unattended deploys on 2026-12-15: the
  compose edit that made `RABBITMQ_PASS` mandatory (e3327bf) was merged
  before the box was provisioned, and `jarvis-deploy-apply` — started
  through systemd-run with no environment — failed every image target
  of deploy 357c56d..dc1b45b at interpolation. Fixed by
  `ensureRabbitmqPass` + the unit's `EnvironmentFile` + the deploy
  tree `.env` merge, all from `scripts/jarvis-rabbit-env`; a re-clone
  of the deploy tree or an unprovisioned box still fails loudly until
  the script runs.

- **A host service with no `EnvironmentFile` for `rabbitmq-host.env` gets
  no broker.** The three URL files are only useful if each consumer is
  pointed at one; nothing enforces that, so a host unit that reaches the
  bus through `internal/queue` fails at its first call with
  `RABBITMQ_URL is not set` instead of at deploy time. `agent-run` was
  missing it until 2026-12-21 (job cap-workers-idle-lease: a photo job
  dispatched as code died in `jarvis-photo` at `connect to broker`, and
  every round's `jarvis-mq`/`jarvis-photo`/`jarvis-jobs` broker call with
  it) — it now carries `systemd/agent-run.service.d/rabbitmq-env.conf`.
  When adding a host unit that touches the bus, give it the same drop-in.
  `github-bridge` still has the older shape: an inline
  `Environment=RABBITMQ_URL=…` drop-in holding a hardcoded password,
  which this spec forbids and which `systemctl show github-bridge
  -p EnvironmentFiles` shows is not even loaded.

- A 0-byte MQTT retained dets file made every boot fail (3,300+
  restarts, 2026-11-04) — the watchdog escalates this; a human deletes it.
- `internal/queue/remote_user_live_test.go` provisions against the
  **live** broker on this box (through `rabbitmq/remote-user.sh`); a run
  killed before its `defer deleteRemoteUser` leaves a `remote-permtest-*`
  user behind. ~50 had accumulated by 2026-12-21 (crypto/rand passwords,
  unguessable; permissions scoped to their own cap queue plus configure/
  write on the shared `tasks`/`events` exchanges) — clutter and standing
  attack surface; cleanup and a crash-safe test are proposed via
  `jarvis-improve`. Retained MQTT discovery configs
  (`homeassistant/sensor/*/config`) likewise do not survive a broker
  restart — see `specs/ha.md` and `ha/README.md`.
- `x-priority` instead of `x-max-priority` made every queue plain FIFO
  (fixed 2026-11-02, PR #134).
- Publish racing a bind is dropped as NO_ROUTE (2026-11-09) — wait for
  consumers or publish mandatory.
- A reply to a non-`flow.*` queue name is confirmed and then dropped.
- `rabbitmqctl add_user` takes only `<username> [<password>]` — a tag
  passed as a third argument fails with "too many arguments", and the
  usage error echoes every argument including the password. The script
  creates the user via the stdin-password path with two arguments only
  and sets tags in a separate `set_user_tags` call (fixed 2026-12-15
  after a live failure on jarvis-rabbitmq; the user had to be created
  by hand).

- **A broker restart mid-flight is survivable for most consumers, with
  one measured exception (2026-12-21, 14:58:50Z).** jarvis-rabbitmq was
  restarted by hand (dockerd logged `hasBeenManuallyStopped=true
  restartCount=0`, exit 0, no OOM). Recovery measured from the logs:
  switchboard reconnected and resumed listener queues in 5 s, task-runner
  re-subscribed in 10 s, plane-bridge reported "publishers live again"
  in 13 s. Two costs showed up: one job's wake deadline expired inside
  the window (`gate-1797865067-s4 timed out waiting`), and loopd's claim
  gate never reconnected at all — see `specs/loopd.md`, "The 5 s retry
  does NOT re-dial". After any broker restart, check
  `rabbitmqctl list_consumers` for `dispatch.loop.*` and for the wake
  deadlines of jobs that were `waiting`.
- **Restart the broker before its consumers, not after.** In the same
  event jarvis-switchboard was stopped at 14:58:18Z and started at
  14:58:48Z — 30 s *before* the broker came back at 14:58:50Z — so it
  spent its first seconds on `broker unreachable, retrying next pass`,
  including one `lookup rabbitmq on 127.0.0.11:53: server misbehaving`
  while docker's embedded DNS was rebuilding the container's network.
  `scripts/jarvis-infra-restart` orders dependents after their endpoint
  for exactly this reason; a hand `docker restart` does not.
