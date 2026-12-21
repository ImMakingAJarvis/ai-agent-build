---
id: plugind
name: plugind
summary: The shared plugin host — one process that runs every plugin on its own queue.
group: plumbing
kind: container
status: optional
compose: [plugind]
units: []
binaries: [cmd/plugind]
ports: ["9120 (compose network only, never published)"]
health: http://plugind:9120/healthz
docs: []
depends_on:
  - to: rabbitmq
    why: "one queue plugin.<id> per plugin, bound to the events exchange"
  - to: redis
    why: "the board reads and claims a plugin's Env.Redis uses"
  - to: postgres
    why: "job store (dual/db mode)"
restart_on: [config/models.yaml]
---

## Purpose

plugind is the runtime every plugin shares (plg-5,
`docs/work-board/plugins-plan.md`). Each plugin is a Go package under
`internal/plugins/<name>/` with a `Manifest` — what it listens to, its
settings fields, its concurrency and timeout — and `cmd/plugind` hosts all
of them in one process: it reconciles each plugin's queue bindings, consumes
`plugin.<id>`, applies the on/off switch and the timeout, keeps a circuit
breaker per plugin, and hands the delivery to `Handle` with a production
`Env` (publish, enqueue, wake, board comment, Discord DM, Redis).

One process rather than one service per plugin because the durable
`plugin.<id>` queues hold events through the few seconds a restart takes, and
because a plugin is a few hundred lines — not a deployment.

The registry (`internal/plugins.All()`) shipped empty (plg-5) and now
holds the first plugins — echo, weekly-audit, review-settle and
message-board (plg-6, plg-10, plg-11, plg-15) — each with its own spec,
`specs/plugin-<id>.md`. The service still ships and answers its HTTP
surface even with an empty registry.

## Interfaces

- `GET /healthz` — 200 `ok`. The broker connection is up before the HTTP
  server starts, so a 200 means the host is running.
- `GET /plugins` — a JSON array of the host's status rows: the manifest
  (id, name, summary, listen patterns, declared settings), the live switch
  state, the resolved values and the delivery counters. No secrets, and the
  port is not published to the LAN.
- `GET /plugins/<id>/health` — 200 while the plugin runs or is disabled,
  503 while its breaker is open, 404 for an unknown id. This is what a
  plugin's own compose health check points at.
- `GET /metrics` — `jarvis_plugin_deliveries_total{plugin,result}`
  (result = ok | failed | skipped) and `jarvis_plugin_tripped{plugin}`.
  `result="dead"` is deliberately absent: the host only sees first attempts
  (the broker burns the attempt budget and dead-letters), so the plugin's
  dead queue is the source of truth for that count.
- Consumes `plugin.<id>` (bound to `events` on the manifest's patterns);
  publishes onto `events` through a broker-confirmed publisher.

## Configuration

- `RABBITMQ_URL` — the broker; compose sets it to the rabbitmq service.
- `JARVIS_DATA_DIR` — the job store and the bindings files
  (`<dir>/plugins/<id>.bindings.json`). Default the agent data dir.
- `JARVIS_SETTINGS_FILE` — settings.json, the switches and the plugin values.
  Default `<JARVIS_DATA_DIR>/settings.json`. The host reloads it between
  deliveries, so a settings change needs no restart.
- `PLUGIND_MODELS_FILE` — the model registry model-typed settings validate
  against. Default `/home/agent/deploy/ai-agent-build/config/models.yaml`,
  the deploy tree's copy mounted read-only — never the working checkout,
  which is on whatever branch the box happens to have.
- `PLUGIND_ADDR` — the HTTP listen address. Default `:9120`.
- `PLUGIND_DISABLE` — comma-separated plugin ids that never run, even when
  the switch says on.

## Data

- Reads `<data>/settings.json` and `config/models.yaml`; writes nothing
  except the per-plugin bindings files under `<data>/plugins/` (AMQP cannot
  list bindings, so the file is the memory of what was bound last).
- Owns no database. Everything a plugin persists is its own.

## Deploy

    docker compose build plugind && docker compose up -d plugind

`docker restart` keeps the old image; the build above does not. The
container is CPU-only: no plugin runs a model, so the block must never gain
an nvidia runtime or device requests.

A plugin's stored values are validated at startup (`plugin.ValidateValues`,
which routes model fields through `settings.CheckRole`); a plugin whose
values are unusable is logged and started disabled rather than failing every
delivery it receives.

## Verify live

    sudo docker run --rm --network ai-agent-build_default curlimages/curl:latest \
        -s http://plugind:9120/healthz
    sudo docker run --rm --network ai-agent-build_default curlimages/curl:latest \
        -s http://plugind:9120/plugins

Both must run from a container on the compose network: the port is never
published, so the host cannot reach it (`curl http://111.1.2.27:9120`
times out — that is the point). The image ships without an HTTP client, so
`docker exec jarvis-plugind wget` does not work either.

`/plugins` prints `[]` while the registry is empty and one row per plugin
afterwards; `/plugins/<id>/health` 503s while that plugin's breaker is open.

## Failure modes

- One plugin's leak restarts every plugin (shared host, by design). The
  breaker and the per-delivery timeout are what keep one bad plugin from
  taking the process with it; a panic is recovered per delivery.
- A broker that is down at start delays the whole service: `connectWithRetry`
  backs off to 30 s and the HTTP server does not come up, so a health probe
  sees the container restarting rather than a healthy host with no queues.
- A missing settings.json is not an error — every plugin runs on its
  manifest defaults. An unreadable one is logged and treated the same way,
  which is louder than it should be: check the logs, not just the switch.
- Bindings are reconciled from the bindings file, not from the broker: delete
  `<data>/plugins/<id>.bindings.json` and a plugin whose manifest dropped a
  pattern re-binds cleanly on the next start.
- Not deployed yet: the host runtime and the production `Env` this builds
  on are PRs #575 and #583, unmerged at the time of writing. The service was
  run live on the compose network with the empty registry (2026-12-14) —
  it connects to rabbitmq and redis, serves all four routes, and prints no
  plugin rows — so what is unproven is the delivery path, which needs a
  plugin (plg-6) to exercise.