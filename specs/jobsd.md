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
depends_on:
  - to: postgres
    why: "the job_outbox rows, the v1 schema and the job documents the mirror writes"
  - to: rabbitmq
    why: "the dispatch topic exchange and the per-key doorbell queues"
---

## Purpose

Plan task jobsd-service. The outbox relay: rows written to `job_outbox`
by the job store (a `pg_notify` trigger fires per row) are turned into
doorbell messages on the `dispatch` topic exchange — the signal that
wakes a pool worker — with at-least-once semantics (a row is marked
published only after the broker accepted its doorbell; a failed publish
rolls the whole pass back). It also runs the relay housekeeping from
`internal/jobdb`: expiry reaping, `backoff_over` transitions, the job
document mirror and the event prune. Exactly one instance per node runs
(`jobdb.RelayLoop` serialises passes and needs the LISTEN session).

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
  - `/healthz` — 200 while the pool answers a ping, 503 otherwise.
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
- `JARVIS_JOB_MIRROR_DIR` — where the jobdb file mirror writes
  (read by `internal/jobdb`, default the live file store's directory;
  the `/home/agent/.local/share/jarvis` mount keeps it there).
- Retention knobs (`JARVIS_JOBDB_OUTBOX_RETENTION`,
  `JARVIS_JOBDB_EVENT_RETENTION`) are read by `internal/jobdb`.

## Data

- Reads `job_outbox` (pending rows), `jobs` (mirror source),
  `job_events` (prune); writes `job_outbox.published_at`, store
  settings (mirror cursor) and the mirror files under the data dir.
- Requires schema version 1 at start (`jobdb.Require`); exits non-zero
  on any mismatch rather than relaying against an old schema.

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

From inside the box (the service is not published, so use the compose
network or the container):

    docker exec jarvis-jobsd wget -qO- http://localhost:9113/healthz
    docker exec jarvis-jobsd wget -qO- http://localhost:9113/metrics \
      | grep -c "jobsd_outbox_pending\|jobsd_publish_total\|jobsd_mirror_errors_total\|jobsd_relay_pass_duration_seconds"
    # a real doorbell: insert an outbox row and watch the log + counter
    docker logs jarvis-jobsd --tail 20

Exit behaviour: with the database or broker unreachable at start the
process exits non-zero (compose `restart: always` brings it back).

## Failure modes

- **Postgres down at start** — `jobdb.Open` pings within 10 s and
  exits; compose restarts. Postgres down mid-run — passes fail, are
  logged, and retry on the next tick; the relay does not exit.
- **Broker down at start** — `queue.NewConnOpts` dials eagerly and the
  process exits. Broker restart mid-run — the publisher re-dials once
  per failed publish (`Conn.Reconnect`); durable queues survive, so no
  re-declaration is needed.
- **A publish keeps failing** — the pass rolls back, the rows stay
  pending, `jobsd_publish_total{result=error}` climbs; at-least-once,
  never lost.
- **Mirror write fails** — `jobsd_mirror_errors_total` climbs, the
  mirror pass aborts without advancing the cursor and re-reads the same
  jobs next pass.
- **Schema drift** — `jobdb.Require` fails at start, non-zero exit,
  restart loop until the schema is migrated.