---
id: jobsd
name: jobsd (outbox relay)
summary: Relays PostgreSQL job_outbox rows to dispatch-exchange doorbells and mirrors job documents; the one relay per node.
group: plumbing
kind: container
status: active
compose: [jobsd]
binaries: [cmd/jobsd]
ports: ["9113 metrics/healthz (compose network only)"]
health: http://jobsd:9113/healthz
docs: [docs/event-driven.md]
depends_on:
  - to: postgres
    why: "the job_outbox rows, the v1 schema and the job documents the mirror writes"
  - to: rabbitmq
    why: "the dispatch topic exchange and the per-key doorbell queues"
---

## When it runs

Only while the job store uses the database (`jarvis-jobs db mode` other
than `files`, re-read every 30 s). In files mode, the default, it idles and
touches nothing. It never exits because the database, the schema or the
broker is missing: it logs and retries every 30 s, so it cannot fail a
deploy on a box that does not use it yet.

## Purpose

Plan task jobsd-service. The outbox relay: rows written to `job_outbox`
by the job store (a `pg_notify` trigger fires per row) are turned into
doorbell messages on the `dispatch` topic exchange — the signal that
wakes a pool worker — with at-least-once semantics (a row is marked
published only after the broker accepted its doorbell; a failed publish
rolls the whole pass back). One `jobdb.RelayLoop` runs five mechanisms,
exactly one instance per node (the loop serialises passes and owns the
LISTEN session):

- **outbox relay** — the dispatch pass: pending `job_outbox` rows →
  `queue.PublishDoorbell` → `published_at`, woken immediately by
  `LISTEN job_outbox` with a 2 s tick as backstop, batched at 100 rows.
- **reaper** — deletes sent outbox rows past retention (every 15 s;
  default 72 h, `JARVIS_JOBDB_OUTBOX_RETENTION`).
- **back-off timer** — the `backoff_over` pass: jobs whose `not_before`
  has come due are marked runnable and ring the doorbell (every 15 s).
- **mirror pass** — every 5 s, jobs moved since the shared cursor
  (`relay.mirror_cursor` in store settings) are written back to their files
  through `Store.MirrorJob`, which locks the job, re-reads the row and does
  nothing outside db mode.
- **housekeeping** — the `job_events` prune (hourly; default retention
  30 d, `JARVIS_JOBDB_EVENT_RETENTION`).

## Interfaces

- AMQP: declares the durable `dispatch` topic exchange
  (`queue.EnsureDispatchExchange`) and the per-key drop-head doorbell
  queues (`queue.DeclareDoorbellQueue`, memoised per key per process;
  keys from `JARVIS_JOBSD_DOORBELL_KEYS` up front, any other key on
  first publish). Publishes via `queue.PublishDoorbell` with message id
  `jobq-<outboxID>` so consumers dedupe redeliveries.
- HTTP on `LISTEN_ADDR` (default `:9113`, no published port):
  - `/metrics` — private Prometheus registry: `jobsd_outbox_pending`
    (gauge, polled every 15 s), `jobsd_publish_total{result=ok|error}`
    (counter), `jobsd_mirror_errors_total` (counter),
    `jobsd_relay_pass_duration_seconds` (histogram).
  - `/healthz` — 200 while the process is up, idle or not.
- Every publish and every startup URL is logged through
  `infra.Redact`, so no credential can reach the log.

## Configuration

Env (all optional beyond the compose file):

- `JARVIS_PG_DSN` — PostgreSQL DSN; wins over the infra settings
  (`internal/infra.PostgresDSN`). The DSN password comes from the
  secrets store on the settings path.
- `RABBITMQ_URL` — broker URL; wins over the infra settings.
- `LISTEN_ADDR` — metrics/healthz listener. Default `:9113`.
- `JARVIS_JOBSD_DOORBELL_KEYS` — comma-separated doorbell keys to
  declare at start (`<pool>.<affinity>`).
- Retention knobs (`JARVIS_JOBDB_OUTBOX_RETENTION`,
  `JARVIS_JOBDB_EVENT_RETENTION`) are read by `internal/jobdb`.

## Data

- Reads `job_outbox` (pending rows), `jobs` (mirror source),
  `job_events` (prune); writes `job_outbox.published_at`, store
  settings (mirror cursor) and the mirror files under the data dir.
- Requires schema version 1 (`jobdb.Require`) before relaying.

## Deploy

Compose service `jobsd`, built from `docker/jarvis-go/Dockerfile` with
`BIN: cmd/jobsd`, image `jarvis/jobsd:local`, container
`jarvis-jobsd`. `depends_on` postgres (healthy) and rabbitmq. No
published port — the metrics listener is scrape-only over the compose
network (Prometheus job `jobsd` in
`docker/monitoring/prometheus/prometheus.yml`). Deploy with
`docker compose build jobsd && docker compose up -d jobsd` from the
deploy tree.

## Verify live

The port is **not published** — `curl -s localhost:9113/metrics` from the
host fails, and the runtime image (`debian:trixie-slim`) carries no
wget/curl of its own. Scrape from a container that is on the compose
network and has wget (the prometheus image does):

    docker exec jarvis-prometheus wget -qO- http://jarvis-jobsd:9113/metrics | grep jobsd_
    # jobsd_outbox_pending, jobsd_publish_total{result="ok"|"error"},
    # jobsd_mirror_errors_total, jobsd_relay_pass_duration_seconds_*
    docker exec jarvis-prometheus wget -qO- http://jarvis-jobsd:9113/healthz
    # the relay's own view: publishes ("published doorbell <key> (outbox …)"),
    # passes, errors — URLs redacted through infra.Redact
    docker compose logs jobsd --tail 20

A real doorbell end-to-end: `INSERT` a `job_outbox` row (or move a job to
ready through the store) and watch the log line, the `ok` counter climb
and the pending gauge drop back; the message sits on
`dispatch.<pool>.<affinity>` (`rabbitmqctl list_queues name messages`).

## Failure modes

- **Broker down** — the pass rolls back, so the `job_outbox` rows stay
  pending and are retried; `jobsd_publish_total{result=error}` climbs. At
  start, the connect is retried every 30 s. A broker restart mid-run is
  handled by one re-dial per failed publish.
- **Database down** — at start, retried every 30 s; mid-run, passes fail,
  are logged and retry on the next tick.
- **A publish keeps failing** — the pass rolls back, the rows stay
  pending, `jobsd_publish_total{result=error}` climbs; at-least-once,
  never lost.
- **Mirror write fails** — `jobsd_mirror_errors_total` climbs, the
  mirror pass aborts without advancing the cursor and re-reads the same
  jobs next pass.
- **Schema drift** — `jobdb.Require` fails; logged and retried until the
  owner runs `jarvis-jobs db migrate`.
- **Event prune** needs table ownership; connected as the app role it logs
  a permission error hourly and the ledger is not pruned.
