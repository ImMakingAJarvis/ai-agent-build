# The jobs database

The agent job queue lives in PostgreSQL (compose service `jarvis-postgres`,
container on this box, listening on `111.1.2.27:5432` with TLS
verify-full). Everything the queue does — the job documents, the event
ledger, the run history — is in there; the dashboard's
[/stats](http://111.1.2.27:8080/stats) page reads it through the read-only
role. This doc is how to connect, what is in it, the example queries, and
how to back it up and restore it.

The schema and the Go that reads it live in `internal/jobdb`
(migrations in `internal/jobdb/migrations/`, the store in
`internal/agentjob`), on the `plan-jobs-db` stack of PRs — see
`docs/work-board/jobs-db-plan.md` for the design.

## Connecting

On this box, as `nathan` or `agent`, just:

```
psql jarvis
```

`/etc/profile.d/jarvis-pg.sh` (written by `scripts/setup_postgres.sh`,
pgq-2) points the libpq defaults at the server:

```sh
export PGHOST=111.1.2.27
export PGPORT=5432
export PGSSLMODE=verify-full
export PGSSLROOTCERT=/etc/jarvis/jarvis-ca.crt
```

so `psql jarvis` needs no flags. The login role is your own
(`nathan` or `jarvis_reader`); the password comes from the secrets store
(`~/.local/share/jarvis/secrets/`, names `postgres-nathan`,
`postgres-reader`) via `PGPASSFILE` or a prompt — never on a command line.
Inside the container the server also answers on its docker network, but
everything here is meant to be reached from the host over TLS.

Roles:

| role | login | what it is for |
|---|---|---|
| `nathan` | yes | the owner; member of `jarvis_read` |
| `jarvis_app` | yes | the services (agent-run, dashboard, jarvis-jobs) |
| `jarvis_reader` | yes | read-only reporting (dashboard /stats) |
| `jarvis_owner` | yes | migrations and DDL only |
| `jarvis_read`, `jarvis_worker` | no | groups: SELECT-only / queue-write |

**When Postgres moves** (new host, new port), three things must follow:

1. `scripts/setup_postgres.sh` with `PG_LAN_IP` / `PG_PORT` overrides —
   it rewrites `/etc/profile.d/jarvis-pg.sh` and the server config;
   `scripts/jarvis-infra-restart postgres --yes` re-applies the same
   without reinstalling.
2. The settings the services read — the dashboard `/api/infra` page or
   `<dataDir>/settings.json` (`infra.postgres.host/port`), or a
   per-process `JARVIS_PG_DSN` override (it wins outright; see
   `internal/infra`).
3. The CA, if it changed: `JARVIS_CA_FILE` or
   `<dataDir>/tls/jarvis-ca.crt`, default `/etc/jarvis/jarvis-ca.crt`.

Then re-run the acceptance check below — every example query should run
against the new endpoint.

## Tables and views

Migrations are numbered SQL files in `internal/jobdb/migrations/`, applied
by the services on start; `schema_migrations` records what ran (SELECT is
granted to the read roles so you can check the version).

| table | what it holds |
|---|---|
| `jobs` | the queue: `id`, the job's `spec`/`state` documents (jsonb), `pool`, `grp`, `affinity`, lease columns, `version` (optimistic concurrency), and GENERATED columns derived from the documents — `status`, `title`, `driver`, `class`, `owner`, `epic`, `priority`, `created_at`, `claimed_at`, `started_at`, `finished_at`, `not_before`. Query the generated columns, not the jsonb. |
| `job_events` | the append-only ledger: `seq` (bigserial), `at`, `job_id`, `event`, `from_status`, `to_status`, `actor`, `db_user`, `detail` jsonb. A trigger refuses UPDATE/DELETE. No FK to `jobs` — the ledger outlives a purge. |
| `job_runs` | one row per round a job ran: `job_id`, `attempt`, `worker`, `node`, `pool`, `driver`, `model`, `source`, `started_at`, `finished_at`, `outcome`, `duration_ms`, `input_tokens`, `output_tokens`, `est_cost_usd`, `cost_usd`, `kwh`, `power_cost_usd`, `error`. This is what /stats aggregates. |
| `job_outbox` | effects waiting to be delivered (queue writes that must not be lost). |
| `job_files` | small per-job files (continuation notes, results) as bytea. |
| `store_settings` | key/value store settings the Go layer mirrors. |
| `workers` | worker/node rows: node, pool, version/pid/model/vram info, last seen. |

Views:

| view | what it is |
|---|---|
| `jobs_v` | `jobs` with the jsonb exploded into plain columns for ad-hoc querying. |
| `runs_v` | `job_runs` joined to `jobs` for title/owner/epic, plus `wall = finished_at - started_at`. |

Statuses: `ready`, `claimed`, `running`, `paused`, `done`, `failed`,
`skipped`, `parked`, `waiting`.

## Event kinds

The ledger's vocabulary (`internal/agentjob/event.go`):

- lifecycle: `ingested`, `refreshed`, `edited`, `spec_changed`, `claimed`,
  `started`, `finished`, `failed`, `skipped`, `requeued`
- parking: `yielded`, `waiting`, `result`, `woken`, `unparked`, `paused`,
  `held`, `released`, `stopped`, `restarted`
- dependencies and resources: `dep_blocked`, `dep_unblocked`,
  `nightly_enqueued`, `backoff`, `backoff_cleared`
- recovery and hygiene: `checkpoint`, `recovered`, `lease_expired`,
  `legacy_lease`, `stale_write`, `dispatched`
- maintenance: `backfilled`, `purged`, `node_drained`

(`job_outbox` also carries reasons that are not ledger events, e.g.
`slot_freed` when a run releases its worker slot.)

## Example queries

These are the files in `internal/jobdb/queries/examples/`, included
verbatim — a test (`TestDocsIncludeExamplesVerbatim`) fails if this doc
drifts from them, and every one of them runs against the test database in
`go test ./internal/jobdb/queries/` (via `scripts/test-pg`). Run them on
the box with:

```sh
for f in internal/jobdb/queries/examples/*.sql; do psql jarvis -f "$f" >/dev/null || echo "FAIL $f"; done
```

### What is waiting to run, by pool

```sql
-- what is waiting to run, by pool
SELECT pool, affinity, count(*) FROM jobs
WHERE status = 'ready' GROUP BY 1, 2 ORDER BY 3 DESC;
```

### Everything that happened to one job

```sql
-- everything that happened to one job (swap in the id you care about)
SELECT seq, at, event, from_status, to_status, actor, detail
FROM job_events WHERE job_id = 'pq-4' ORDER BY seq;
```

### Today's failures

```sql
-- today's failures
SELECT id, title, driver, finished_at, left(state->>'error', 120) AS error
FROM jobs WHERE status = 'failed' AND finished_at >= date_trunc('day', now())
ORDER BY finished_at DESC;
```

### Cost and time per model per day

```sql
-- cost and time per model per day, last 30 days
SELECT date_trunc('day', started_at) AS day, model, count(*) AS runs,
       sum(finished_at - started_at) AS wall, sum(cost_usd) AS cost_usd,
       sum(input_tokens) AS tok_in, sum(output_tokens) AS tok_out, sum(kwh) AS kwh
FROM job_runs WHERE started_at > now() - interval '30 days'
GROUP BY 1, 2 ORDER BY 1 DESC, cost_usd DESC NULLS LAST;
```

### Median round time per driver

```sql
-- median round time per driver, last 7 days
SELECT driver, count(*) AS runs,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY finished_at - started_at) AS median
FROM job_runs WHERE finished_at IS NOT NULL AND started_at > now() - interval '7 days'
GROUP BY 1 ORDER BY 2 DESC;
```

### Who is running what, and how long their lease has left

```sql
-- who is running what, and how long their lease has left
SELECT id, title, lease_owner, lease_until - now() AS lease_left FROM jobs
WHERE status IN ('claimed', 'running', 'paused') ORDER BY lease_until;
```

### Jobs per owner this week

```sql
-- jobs per owner this week (since Monday 00:00, viewer-local week start)
SELECT owner, count(*) AS jobs,
       count(*) FILTER (WHERE status = 'done') AS done,
       count(*) FILTER (WHERE status = 'failed') AS failed,
       count(*) FILTER (WHERE status IN ('ready', 'waiting', 'parked')) AS open
FROM jobs
WHERE created_at >= date_trunc('week', now())
GROUP BY 1 ORDER BY 2 DESC;
```

### The ledger for the last hour

```sql
-- the ledger for the last hour, newest first
SELECT seq, at, job_id, event, from_status, to_status, actor,
       left(detail::text, 80) AS detail
FROM job_events
WHERE at > now() - interval '1 hour'
ORDER BY seq DESC;
```

### Dispatch latency: ready → claimed

```sql
-- dispatch latency (pgq-20): ready -> claimed per job, last day.
-- The median should be under 5 s for cloud jobs when a worker was idle.
SELECT e.job_id, c.at - e.at AS ready_to_claim FROM job_events e
JOIN LATERAL (SELECT at FROM job_events c WHERE c.job_id = e.job_id
  AND c.event = 'claimed' AND c.seq > e.seq ORDER BY c.seq LIMIT 1) c ON true
WHERE e.to_status = 'ready' AND e.at > now() - interval '1 day';
```

## The /stats page

The dashboard's [stats page](http://111.1.2.27:8080/stats) runs four
aggregate queries (`internal/jobdb/queries/stats_*.sql`, embedded in the
dashboard binary): runs per model per day and per driver per day (30 days —
runs, total and median wall time, tokens in/out, cost, kWh, power cost),
failures per day, and the top 10 first lines of failed jobs' errors over 7
days. Each panel shows the SQL that produced it. The page connects as
`jarvis_reader` (`infra.PostgresReaderDSN`, secret `postgres-reader`) —
read-only by construction; with Postgres unreachable it still renders,
showing each panel's error and SQL.

## Backup and restore

**On main today: there are no backups yet.** The database is a single
bind-mounted data dir in the `jarvis-postgres` container; `specs/postgres.md`
says so. The backup machinery arrives with pgq-5 (PR #564):

- `scripts/jarvis-pg-backup`, run nightly by `jarvis-pg-backup.timer`
  (03:30), takes `pg_dump -Fc` of `jarvis`.
- Dumps go to the NAS mount `/mnt/jarvis/backups/jarvis-db` when it is
  mounted, else `/var/lib/jarvis/backups/jarvis-db`; the file is
  `jarvis-<UTC stamp>.dump`, written as `.part` and verified with
  `pg_restore -l` before being promoted.
- Retention: dumps older than 13 days are pruned; local dumps newer than
  14 days are copied to the NAS. `last.json` records the most recent run;
  a failure pings Discord.

**The restore drill** (works today, against any dump):

```sh
# 1. list what is in the dump (also the verification step)
pg_restore -l /mnt/jarvis/backups/jarvis-db/jarvis-<stamp>.dump | head

# 2. restore it into a scratch database — never over the live one
createdb jarvis_restore_test
pg_restore -d jarvis_restore_test /mnt/jarvis/backups/jarvis-db/jarvis-<stamp>.dump

# 3. run the example queries against the restored copy
psql jarvis_restore_test -f internal/jobdb/queries/examples/ledger_last_hour.sql

# 4. drop the scratch database
dropdb jarvis_restore_test
```

A restore that cannot run the examples is not a backup.