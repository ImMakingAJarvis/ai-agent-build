---
id: jobsd
name: jobsd (queue daemon)
summary: Relays job_outbox rows into RabbitMQ dispatch doorbells, reaps expired leases, rings passed back-offs, mirrors other nodes' db writes into files, sweeps retention.
group: plumbing
kind: container
status: active
compose: [jobsd]
binaries: [cmd/jobsd]
ports: ["9113 metrics + healthz (compose network)"]
health: http://jobsd:9113/healthz
docs: [docs/event-driven.md]
depends_on:
  - to: postgres
    why: "outbox, leases, mirror"
  - to: rabbitmq
    why: "dispatch doorbells"
---

## Purpose

Card pgq-17 (plan-jobs-db). The daemon side of the Postgres job queue:
the loops the stores' write paths deliberately do not run themselves.

- **Relay** — `job_outbox` rows (inserted by the store's outbox rules,
  woken by the schema's `pg_notify('job_outbox', ...)` trigger) become
  RabbitMQ doorbells on the `dispatch` exchange, routing key
  `<pool>.<affinity>`. One pass = one transaction: select pending rows
  `FOR UPDATE SKIP LOCKED` (id order, batch 100), declare each queue once
  per process, publish each doorbell with confirms and mandatory, mark the
  row published and append its `dispatched` ledger event. A failed publish
  rolls the whole pass back — rows stay pending, the next pass retries
  (at-least-once; the message id `jobq-<outbox_id>` dedupes).
- **Reaper** — every 15s, in db/dbonly modes, the store's `Recover()`
  returns expired-lease in-flight jobs to ready; `jobsd_leases_expired_total`
  counts what went back.
- **Back-off timer** — every 15s, ready jobs whose `not_before` passed in
  `(last tick, now]` get one outbox row each (reason `backoff_over`,
  rule 5); NOT EXISTS keeps a job whose row is already pending from
  ringing twice.
- **Mirror pass** — every 2s in db mode, jobs whose row or coordination
  files changed after the cursor (writes by OTHER nodes) are rewritten
  into this node's file mirror. The cursor is in memory (every node's
  jobsd mirrors its own files; a shared cursor would let one node's
  restart blind another), starts one hour back, and stops `relayLag`
  (15s) behind now so a late-committing transaction is never skipped.
- **Housekeeping** — hourly: published outbox rows and `workers` rows not
  seen for 7 days are deleted.

The process owns no leases and claims no jobs: it is plumbing, every loop
is idempotent, and a restart re-relays pending rows and re-mirrors the
last hour of changes.

## Interfaces

- Metrics and health on `:9113` (`LISTEN_ADDR` overrides): `/metrics`
  (`jobsd_outbox_pending`, `jobsd_outbox_oldest_seconds`,
  `jobsd_doorbells_total{pool}`, `jobsd_leases_expired_total`,
  `jobsd_mirror_errors_total`) and `/healthz` (200 when the pool pings).
- Publishes to the `dispatch` exchange (topic, durable); each routing key
  gets queue `dispatch.<key>` — bounded (x-max-length 100, drop-head,
  x-message-ttl 1h), exempt from invariant 9 (docs/event-driven.md).
  jobsd declares only the routing keys its outbox rows name, so a queue a
  picker listens on (`dispatch.<pool>.any`) can be missing until the first
  row for it — `WaitDoorbell` answers a 404 per queue and keeps listening
  on the rest (pgq-20).
- `LISTEN job_outbox` on one pool connection; every notification pokes a
  relay pass (coalesced; the 2s tick is the fallback).
- Code: `internal/jobdb/relay.go` (Pass, ExpireBackoffs, Housekeep,
  JobsTouchedSince, OutboxStats, ExpiredLeaseCount),
  `internal/queue/dispatch.go` (DeclareDispatch, PublishDoorbell),
  `agentjob.Store.MirrorJob` / `Recover`.

## Configuration

- `RABBITMQ_URL`, `LISTEN_ADDR` (default `:9113`), `JARVIS_CONF`,
  `HOME=/home/agent` (uid 1001 has no passwd entry); `env_file:
  agent.env`. Postgres DSN via `infra.PostgresDSNFor("jobsd")`
  (`JARVIS_PG_DSN` overrides; TLS verify-full against the mounted CA).
- Store mode from the shared settings document (`agentjob.Open`):
  reaper runs in db/dbonly, mirror pass only in db.

## Data

- Reads/writes the `jarvis` Postgres database: `job_outbox` (published_at,
  7-day retention), `job_events` (`dispatched`, actor `jobsd`), `jobs`
  (lease recovery, `not_before`, mirror cursor window), `job_files`
  (mirror), `workers` (7-day retention).
- Writes the file mirror under `~/.local/share/jarvis/jobs/<id>/` (db
  mode only — the same files the store's own writes maintain).
- No state of its own: the mirror cursor is in memory.

## Deploy

    docker compose build jobsd && docker compose up -d jobsd

(No host port map — the check below goes through the compose network,
like switchboard.)

## Verify live

    docker exec jarvis-dashboard curl -s http://jobsd:9113/metrics | grep jobsd_outbox_pending
    docker exec jarvis-dashboard curl -s http://jobsd:9113/healthz
    jarvis-jobs requeue <parked-throwaway>   # within ~2s:
    docker exec -u postgres jarvis-postgres psql -d jarvis -c \
      "SELECT event, actor, detail FROM job_events WHERE event='dispatched' ORDER BY id DESC LIMIT 1"
    rabbitmqctl list_queues name messages | grep dispatch.

## Failure modes

- **Broker down at start** → `queue.NewConn` fails, process exits,
  compose's `restart: unless-stopped` retries; pending outbox rows wait
  (they are the backlog, nothing is lost).
- **Postgres down** → same story; `/healthz` 503s while it runs.
- **`permission denied for table schema_migrations` at startup** → the
  schema predates migration 0002 (the service roles lacked SELECT on the
  version table `jobdb.Require` reads); the process exits and compose
  retries forever until an owner runs `jarvis-jobs db migrate`. Hit live
  on 2026-12-15 (pgq-20 dispatch check).
- **Publish fails mid-pass** → the whole transaction rolls back: rows stay
  pending, no `dispatched` events, the next pass (tick or wake) retries.
  A doorbell already acked by the broker before the failure is
  re-delivered on retry — duplicates are dedupable by message id.
- **Doorbell overflow/TTL** (100 hints, 1h) — by design: the hint is not
  the work, the outbox row and the jobs table are; a dropped doorbell
  costs the picker one poll interval.
- **LISTEN connection drops** (postgres restart) → the notify goroutine
  re-acquires; worst case the 2s tick carries relays until notifications
  flow again.
- **Mirror pass behind** (cursor stuck on a query error) → the cursor
  stays put and the next pass re-reads the window; `jobsd_mirror_errors_total`
  rises. Files converge on the latest committed row either way.