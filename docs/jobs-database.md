# The jobs database

The job queue's SQL home: one PostgreSQL database, `jarvis`, holding every
job, its event ledger, its run history and the doorbell outbox — the
plan-jobs-db epic's move of the queue off folder walks onto a database
Nathan can query with `psql jarvis`.

This doc is the reference for the data: how to connect, what the tables
hold and which code writes them, the event-kind vocabulary, and the
example queries. The infrastructure spec (container, TLS, secrets,
failure modes) is `specs/postgres.md`; the queue CLI over this database
is `specs/jarvis-jobs.md`; the dashboard pages that read it are
`specs/dashboard.md`.

The schema lives in `internal/jobdb/migrations/` (embedded SQL, applied
by `internal/jobdb.Migrate`); the SQL seam every service shares is
`internal/jobdb`. Services never migrate themselves — they check the
schema version at start (`jobdb.Require`) and send the operator to
`jarvis-jobs db migrate`.

## Connection

- **Server** — container `jarvis-postgres` (`postgres:18.7`), bound to
  the LAN address only: **host `111.1.2.27`, port `5432`**, database
  **`jarvis`**. TLS is required for remote connections (`hostssl` for
  `111.1.2.0/24` and the docker NAT `172.16.0.0/12`; everything else is
  rejected), auth is `scram-sha-256`.
- **TLS** — `verify-full` against the Jarvis LAN CA. The public CA cert
  is `/etc/jarvis/jarvis-ca.crt` (a second copy lives at
  `/home/agent/.local/share/jarvis/tls/jarvis-ca.crt`; the CA key and the
  server leaf stay under `/var/lib/jarvis/`, root- and 999-owned).
- **Client env** — `/etc/profile.d/jarvis-pg.sh` (written by
  `scripts/setup_postgres.sh`) exports the whole client shape:
  `PGHOST=111.1.2.27`, `PGPORT=5432`, `PGSSLMODE=verify-full`,
  `PGSSLROOTCERT=/etc/jarvis/jarvis-ca.crt`.
- **`.pgpass`** (mode 0600, one per user, own-user only):
  - `/home/agent/.pgpass` — lines for **`jarvis_app`** and
    **`jarvis_owner`** (the CLI and every local tool run as this user).
  - `/home/nathan/.pgpass` — line for **`nathan`**.
  Format: `111.1.2.27:5432:jarvis:<user>:<password>`; the passwords come
  from the dashboard Secrets page entries `postgres-app`,
  `postgres-owner`, `postgres-nathan`, `postgres-reader`,
  `postgres-superuser` (values never in the repo).
- **Quick start** — with the env and `.pgpass` in place, plain
  `psql jarvis` connects as the current user's role:
  `psql -U jarvis_app jarvis` (agent) or `sudo -iu nathan psql jarvis`.
  Container-local superuser access (peer auth, no password):
  `docker exec -u postgres jarvis-postgres psql -d jarvis`.

### Service DSNs

| env var | role | used by |
| --- | --- | --- |
| `JARVIS_PG_DSN` | `jarvis_app` | the job store in db/dual mode (`internal/infra.PostgresDSN()` honours it), `cmd/jobsd` |
| `JARVIS_PG_OWNER_DSN` | `jarvis_owner` | `jarvis-jobs db migrate` only — the one DDL path |
| `JARVIS_JOBSDB_DSN` | `jarvis_reader` | the dashboard's five job-store pages (SELECT-only pool, 5 s `statement_timeout`, max 4 conns; unset → the pages render a notice, not an error) |

### Roles

LOGIN roles:

| role | what it may do |
| --- | --- |
| `jarvis_owner` | **migrations only.** The database owner and the only role with DDL rights: applies `migrations/NNNN_*.sql` (each in one transaction with its `schema_migrations` row, the whole run under `pg_advisory_lock(7710001)`). Nothing else connects as it except `jarvis-jobs db migrate`; its own `.pgpass` line exists for that one command. |
| `jarvis_app` | **application reads and writes.** SELECT/INSERT/UPDATE/DELETE on `jobs`, `job_runs`, `job_outbox`, `job_files`, `store_settings`, `workers`; INSERT+SELECT only on `job_events` (the ledger is append-only — a DB trigger refuses UPDATE/DELETE); SELECT on the `jobs_v`/`runs_v` views and on `schema_migrations`. Used by the store's dual write, the CLI's queue commands and the relay. |
| `nathan` | **human read.** Member of the `jarvis_read` group: SELECT on every table and view, including `schema_migrations`. Writes are refused by design — PUBLIC is locked off, `nathan` is not the owner, and no write grant reaches the group (verified live: `create table` as nathan → permission denied). Ad-hoc edits to the queue are done through `jarvis-jobs` (which connects as `jarvis_app`/`jarvis_owner`), not as `nathan`. |
| `jarvis_reader` | **read-only service role.** The dashboard's job-store pool connects as it (`JARVIS_JOBSDB_DSN`): SELECT only, 5 s statement timeout, max 4 conns. Member of `jarvis_read`. |

NOLOGIN groups:

- `jarvis_read` — the SELECT bundle; granted to `nathan` and
  `jarvis_reader`, and to future tables via `ALTER DEFAULT PRIVILEGES
  FOR ROLE jarvis_owner`.
- `jarvis_worker` — a narrower worker grant set (INSERT/SELECT/UPDATE on
  `jobs`, `job_runs`, `job_files`, `store_settings`, `workers`;
  INSERT+SELECT on `job_events` and `job_outbox`), reserved for
  per-worker login roles; no LOGIN member yet.

Grants are explicit table lists (never `ALL TABLES IN SCHEMA public`) so
the throwaway test schemas get the same rights; migration 0002 adds the
SELECT-on-`schema_migrations` grant for `jarvis_read`, `jarvis_app` and
`jarvis_worker` (a permission-denied at startup is fatal for every
db-mode entry point, not an "undefined table" to skip).

## Tables

All in schema `public` of database `jarvis`. `jobs` stores the two
documents a job is (`job.json` → `spec`, `state.json` → `state`) and
derives the queryable columns from them with GENERATED columns — the
code never writes those; `jarvis_ts()` maps empty/zero/garbage
timestamps to NULL so a bad one never blocks a write.

### `jobs`

One row per job — the queue itself.

| column | type | note |
| --- | --- | --- |
| `id` | text PK | the job id; CHECK: non-empty, not `.`/`..`, no `/` |
| `spec` | jsonb | `job.json`, the Go Spec |
| `state` | jsonb | `state.json`, the Go State |
| `pool` | text | `PoolFor(spec)` — the doorbell lane |
| `grp` | text | `Spec.Group()` |
| `affinity` | text | node name or `any`, default `box` |
| `lease_owner` | text | worker id while claimed |
| `lease_until` | timestamptz | lease expiry |
| `version` | bigint | row version, default 1 — the optimistic-concurrency counter |
| `updated_at` | timestamptz | default `now()` |
| `status` | text GENERATED | `state->>'status'` |
| `title` | text GENERATED | `spec->>'title'` |
| `driver` | text GENERATED | `coalesce(spec->>'driver','local')` |
| `class` | text GENERATED | `spec->>'class'` |
| `owner` | text GENERATED | `coalesce(spec->>'owner','nathan')` |
| `epic` | text GENERATED | `spec->>'epic'` |
| `priority` | int GENERATED | `spec->>'priority'` |
| `created_at` | timestamptz GENERATED | `jarvis_ts(spec->>'created_at')` |
| `claimed_at`, `started_at`, `finished_at`, `not_before` | timestamptz GENERATED | from the same keys of `state` |

**Written by** `internal/jobdb/jobs.go` (`UpsertJob`,
`InsertJobIfMissing`) ← the agentjob dual-write seam
(`internal/agentjob/dbwrite.go`, cards pgq-9/pgq-13): every file-store
mutation commits through the DB under `FOR UPDATE` and mirrors the row;
`cmd/jarvis-jobs` (add/finish/yield/…) reaches the same seam. The lease
columns are written by the claim path (`internal/agentjob/lease.go`,
pgq-14: advisory-lock transaction, TTL, keeper).

Indexes: `status`; `(pool, affinity)` partial on `ready`; `grp`;
`lease_until` partial where leased; `created_at`; `finished_at`; GIN on
`spec->'tags'`; GIN on `spec->'depends_on'`.

### `job_events`

The append-only event ledger — everything that ever happened to a job.
No FK on `job_id`: the ledger outlives a purged job.

| column | type | note |
| --- | --- | --- |
| `seq` | bigserial PK | the ledger offset — the total order |
| `at` | timestamptz | default `clock_timestamp()` |
| `job_id` | text | no FK, on purpose |
| `event` | text | the kind — the canonical list is below |
| `from_status`, `to_status` | text | the status change, nullable |
| `actor` | text | who wrote it (`agentjob.Actor()`: worker id or `<binary>:<user>@<host>`) |
| `db_user` | text | default `current_user` |
| `detail` | jsonb | the specifics (worker/lane/round, field/from/to, …), default `{}` |

Append-only is enforced twice: a `BEFORE UPDATE OR DELETE` trigger
(`job_events_append_only`) raises, and `jarvis_app`/`jarvis_worker` hold
INSERT+SELECT only.

**Written by** `internal/jobdb/events.go` (`AppendEvent`) ← the one write
seam in `internal/agentjob` (card pgq-7): a mutator names the event it
raises (`Event.Kind`, `Event.Detail`), or `DeriveKind(from, to)` fills it
from the status change.

Indexes: `(job_id, seq)` (the timeline read); `at`; `(event, at)`.

### `job_runs`

The run ledger — one row per attempt at a job, with the duration,
token and cost metrics. Feeds the dashboard's `/history` and `/stats`.

| column | type | note |
| --- | --- | --- |
| `run_id` | bigserial PK | |
| `job_id` | text | |
| `attempt` | int | 1, 2, 3… per job, default 1 |
| `worker`, `node`, `pool`, `driver`, `model` | text | default `''` when unset |
| `source` | text | `round` \| `text` \| `history` |
| `started_at` | timestamptz NOT NULL | `UNIQUE (job_id, started_at)` |
| `finished_at` | timestamptz | NULL while running |
| `outcome` | text | default `running`; then done/failed/… |
| `duration_ms` | bigint | NULL while running |
| `input_tokens`, `output_tokens` | bigint | NULL when uncounted |
| `est_cost_usd`, `cost_usd`, `power_cost_usd` | numeric(12,6) | estimate at start / measured / energy cost |
| `kwh` | double precision | energy |
| `error` | text | failure text |

**Written by** the `RunSink` (`internal/jobdb/runs.go`, jobdb-run-sink)
← the queue-side run mirror (`internal/queue/history.go`,
queue-run-sink), wired into the round runner (`agentjob.runFor`) so
every attempt lands here even when the job row itself moves on.

Indexes: `started_at`; `(model, started_at)`.

### `job_outbox`

The doorbell outbox — transactional-outbox rows for the RabbitMQ wakes.
A row is committed in the same transaction as the state change that
needs a wake (enqueue, requeue, wake-from-waiting), so a doorbell can
never be published for a change that did not commit, and a committed
change always has its doorbell.

| column | type | note |
| --- | --- | --- |
| `id` | bigserial PK | |
| `created_at` | timestamptz | default `now()` |
| `job_id` | text | |
| `routing_key` | text | `'<pool>.<affinity>'` |
| `reason` | text | why the wake exists |
| `published_at` | timestamptz | NULL = pending |

An `AFTER INSERT` trigger (`job_outbox_notify`) fires
`pg_notify('job_outbox', id)` so the relay wakes on the row, not on a
poll.

**Written by** `internal/jobdb/outbox.go` (`AddOutbox`) ← the agentjob
write seam. **Relayed by** `internal/jobdb/relay.go` (`Relay.Pass`
publishes pending rows — SKIP LOCKED — and `MarkOutboxPublished` stamps
them; `Housekeep` reaps), run by `cmd/jobsd` (the outbox relay service,
metrics on :9113).

Index: `id` partial where `published_at IS NULL`.

### `job_files`

Job sidecar files as rows — the file mirror of a job directory, so a
db-mode reader never needs the folder.

| column | type | note |
| --- | --- | --- |
| `job_id` | text | PK part 1 |
| `name` | text | PK part 2: `continuation.md`, `continuation.json`, `results.json`, `wake.json`, … |
| `body` | bytea | the file's bytes |
| `updated_at` | timestamptz | default `now()` |

**Written by** `internal/jobdb/files.go` (`PutFile`) ← the file mirror
(`internal/agentjob/mirror.go`, pgq-13): the job-directory writes copy
their sidecars here in dual/db mode.

### `store_settings`

The key-value settings the file store kept as files.

| column | type | note |
| --- | --- | --- |
| `name` | text PK | |
| `value` | text | the same text the file held |
| `updated_at` | timestamptz | default `now()` |

**Written by** `internal/jobdb/settings.go` (`PutSetting`) ← the backend
mode switch (`internal/agentjob/backend.go` + `settings.go`, pgq-9):
`jarvis-jobs db mode files|dual|db` writes
`<dataDir>/settings/jobs_backend.json` and mirrors it here in dual mode;
`JARVIS_JOBS_BACKEND` overrides both.

### `workers`

Registered workers — who is alive, on which node and pool, and which job
it holds. Feeds the dashboard's `/nodes`.

| column | type | note |
| --- | --- | --- |
| `worker_id` | text PK | `'<node>/<lane-or-pool>/<n>'` |
| `node` | text | node name |
| `pool` | text | the pool the worker serves |
| `info` | jsonb | version, pid, model, vram — default `{}` |
| `started_at` | timestamptz | when the worker registered |
| `last_seen` | timestamptz | the heartbeat |
| `job_id` | text | the job the worker holds, nullable |

**Written by** `internal/jobdb/workers.go` (`UpsertWorker`,
`ListWorkers`, agentjob-workers-upsert) ← the worker registration
heartbeat (agent-run / loopd worker pools); `jobsd`'s `Housekeep` reaps
stale rows.

### Views and the version table

- `jobs_v` — the flat human projection of `jobs`: id, status, title,
  driver, class, priority, owner, epic, pool, affinity, the timestamps,
  plus `state` fields (`duration`, `model`, `ran_with`, `pr_url`,
  `summary`, `error`) and `spec->'depends_on'`/`spec->'tags'`. This is
  the view to hand-write queries against.
- `runs_v` — `job_runs` joined to its job (title, owner, epic) with the
  computed `wall` time.
- `schema_migrations` — the version table, written only by
  `jobdb.Migrate` as `jarvis_owner`; every db-mode entry point reads it
  through `jobdb.Require`. SELECT is granted to `jarvis_read`,
  `jarvis_app` and `jarvis_worker` (migration 0002).

## Event kinds

The canonical vocabulary, copied verbatim from
`internal/agentjob/event.go` — every value the `job_events.event` column
takes. A mutator names the event it raises; `Detail` carries the
specifics (field/from/to for a spec change, the worker/lane/round for a
claim).

```go
const (
	// Arrival and re-work.
	EventIngested    = "ingested"     // job landed in the store
	EventRefreshed   = "refreshed"    // finished job re-triggered with new instructions
	EventEdited      = "edited"       // title/instructions rewritten
	EventSpecChanged = "spec_changed" // one spec field rewritten (field/from/to)

	// The run.
	EventClaimed  = "claimed"  // a worker took it
	EventStarted  = "started"  // the round is running
	EventYielded  = "yielded"  // the round parked itself on results
	EventWaiting  = "waiting"  // parked on something (yield or error queue)
	EventResult   = "result"   // a result arrived for a WaitOn corr
	EventWoken    = "woken"    // a waiting job went back to ready
	EventUnparked = "unparked" // error-queue wake without results

	// The ending.
	EventFinished = "finished" // done
	EventFailed   = "failed"
	EventSkipped  = "skipped"
	EventRequeued = "requeued" // back to ready after a run

	// The owner's hand on the queue.
	EventHeld      = "held"
	EventReleased  = "released"
	EventPaused    = "paused"
	EventStopped   = "stopped"
	EventRestarted = "restarted"

	// Dependencies.
	EventDepBlocked      = "dep_blocked"
	EventDepUnblocked    = "dep_unblocked"
	EventNightlyEnqueued = "nightly_enqueued"

	// Recovery and health.
	EventBackoff        = "backoff"         // resource skip, wait doubled
	EventBackoffCleared = "backoff_cleared" // resources came back
	EventCheckpoint     = "checkpoint"      // a resumable point was written
	EventRecovered      = "recovered"       // owner process gone, job re-queued

	// Faults (raised by the reader of a write, not by the writer).
	EventLeaseExpired = "lease_expired"
	EventLegacyLease  = "legacy_lease"
	EventStaleWrite   = "stale_write"
	EventDispatched   = "dispatched"

	// Housekeeping.
	EventBackfilled  = "backfilled"
	EventPurged      = "purged"
	EventNodeDrained = "node_drained"
)
```

A status change with no named event still raises one, via
`DeriveKind(from, to)`: `ready`→`requeued`, `done`→`finished`,
`failed`→`failed`, `skipped`→`skipped`, `running`→`started`,
`waiting`→`waiting`, `parked`→`stopped`, `paused`→`paused`; no status
change, no event.

## Example queries

The seven queries the dashboard's five job-store pages run, copied
verbatim from `internal/jobdb/queries/examples/` (the panels embed the
same SQL from `internal/jobdb/queries/` and show it in a `<details>`
toggle above each panel; the examples are EXPLAIN-tested against a
throwaway schema by `scripts/test-pg`). Each one is runnable as-is in
`psql jarvis` — replace the `$n` parameters with literals.

### `ledger.sql` — what just happened across the whole queue?

`$1` = how many events (the `/ledger` page clamps it to 1..200,
default 50). Newest first.

```sql
-- ledger.sql — the dashboard's recent-activity panel.
--
-- Parameters:
--   $1 int — how many events to return (the LIMIT).
--
-- Columns, in order:
--   seq         bigint  the ledger offset (job_events PK)
--   at          timestamptz when the event was recorded
--   job_id      text  the job the event belongs to
--   event       text  event kind (ingested, claimed, finished, ...)
--   from_status text  job status before the event (nullable)
--   to_status   text  job status after the event (nullable)
--   actor       text  who wrote the event
--   title       text  job title (nullable — job_events has no FK, the
--                     ledger outlives a purged job)
--   job_status  text  the job's current status (nullable)
--   pool        text  the job's pool (nullable)
--
-- Newest first: seq is a bigserial, so ORDER BY seq DESC is the ledger
-- order and uses job_events_at / the PK.

SELECT e.seq,
       e.at,
       e.job_id,
       e.event,
       e.from_status,
       e.to_status,
       e.actor,
       j.title,
       j.status AS job_status,
       j.pool
FROM job_events e
LEFT JOIN jobs j ON j.id = e.job_id
ORDER BY e.seq DESC
LIMIT $1;
```

### `job_timeline.sql` — the full event chain of one job, oldest first.

`$1` = the job id (`/jobs/<id>/timeline`).

```sql
-- job_timeline.sql — every event for one job, oldest first: the
-- detail page's timeline.
--
-- Parameters:
--   $1 text — the job id.
--
-- Columns, in order:
--   seq         bigint  ledger offset
--   at          timestamptz when the event was recorded
--   event       text  event kind
--   from_status text  job status before the event (nullable)
--   to_status   text  job status after the event (nullable)
--   actor       text  who wrote the event
--   detail      jsonb event payload (worker, lane, round, field/from/to)
--
-- Ordered by seq, which is assigned at insert time under the same
-- clock_timestamp as `at` — it is the total order of the ledger and
-- exactly what the index job_events_job (job_id, seq) serves.

SELECT seq, at, event, from_status, to_status, actor, detail
FROM job_events
WHERE job_id = $1
ORDER BY seq;
```

### `history.sql` — every attempt at one job: outcome, duration, cost.

`$1` = the job id (`/history?job=<id>`). Oldest attempt first.

```sql
-- history.sql — every attempt at one job: the detail page's run
-- history (attempt numbering, outcome, duration, cost).
--
-- Parameters:
--   $1 text — the job id.
--
-- Columns, in order:
--   run_id         bigint  job_runs PK
--   job_id         text  the job
--   attempt        int  1, 2, 3 ... per job (job_runs UNIQUE(job_id, attempt))
--   worker         text  worker id that ran it ('' when unset)
--   node           text  node name ('' when unset)
--   pool           text  pool it ran in ('' when unset)
--   driver         text  driver it ran with ('' when unset)
--   model          text  model id ('' when unset)
--   source         text  round | text | history
--   started_at     timestamptz
--   finished_at    timestamptz  NULL while running
--   outcome        text  running | done | failed | ...
--   duration_ms    bigint  NULL while running
--   input_tokens   bigint  NULL when uncounted
--   output_tokens  bigint  NULL when uncounted
--   est_cost_usd   numeric(12,6)  estimate at start (nullable)
--   cost_usd       numeric(12,6)  measured cost (nullable)
--   kwh            double precision  energy (nullable)
--   power_cost_usd numeric(12,6)  energy cost (nullable)
--   error          text  failure text (nullable)
--
-- Oldest attempt first, so the panel reads top-down like the job.

SELECT run_id, job_id, attempt, worker, node, pool, driver, model,
       source, started_at, finished_at, outcome, duration_ms,
       input_tokens, output_tokens, est_cost_usd, cost_usd, kwh,
       power_cost_usd, error
FROM job_runs
WHERE job_id = $1
ORDER BY attempt, started_at;
```

### `nodes.sql` — which workers are alive, and which job does each hold?

`$1` = the freshness interval (`/nodes?alive=`, default `90 seconds`).
A worker whose `last_seen` is older counts as not alive; `lease_active`
is the held lease that has not expired — the reaper takes those back.

```sql
-- nodes.sql — the workers panel: every registered worker, how fresh
-- its heartbeat is, and the lease state of the job it holds.
--
-- Parameters:
--   $1 interval — the freshness threshold; a worker whose last_seen is
--                 older than now() - $1 counts as not alive.
--
-- Columns, in order:
--   worker_id    text  '<node>/<lane-or-pool>/<n>' (workers PK)
--   node         text  node name
--   pool         text  pool the worker serves
--   started_at   timestamptz when the worker registered
--   last_seen    timestamptz last heartbeat
--   alive        bool  last_seen >= now() - $1
--   job_id       text  the job the worker holds (nullable)
--   lease_owner  text  jobs.lease_owner of that job (nullable)
--   lease_until  timestamptz lease expiry of that job (nullable)
--   lease_active bool  the lease is held and not yet expired
--
-- One row per worker: the join is on workers.job_id (the job the
-- worker itself records), so a worker never fans out. lease_active is
-- false when the worker holds no job or its lease has expired — the
-- reaper takes those back.

SELECT w.worker_id,
       w.node,
       w.pool,
       w.started_at,
       w.last_seen,
       (w.last_seen >= now() - $1::interval) AS alive,
       w.job_id,
       j.lease_owner,
       j.lease_until,
       (j.lease_owner IS NOT NULL
        AND j.lease_until IS NOT NULL
        AND j.lease_until > now()) AS lease_active
FROM workers w
LEFT JOIN jobs j ON j.id = w.job_id
ORDER BY w.worker_id;
```

### `stats_by_state.sql` — how many jobs sit in each status?

`$1`, `$2` = the window over `created_at` (`/stats?window=1h|6h|24h|7d|30d`,
default 24h; start inclusive, end exclusive). One row per status that
has at least one job.

```sql
-- stats_by_state.sql — the stats page: how many jobs sit in each
-- status, for jobs created inside a time window.
--
-- Parameters:
--   $1 timestamptz — window start (inclusive)
--   $2 timestamptz — window end (exclusive)
--
-- Columns, in order:
--   status text  the job's current status (ready, running, done, ...)
--   jobs   bigint how many jobs are in that status
--
-- One row per status that has at least one job; statuses with none are
-- absent (the dashboard renders the known set itself). Jobs with a NULL
-- created_at (bad or missing timestamp) fall outside any window and are
-- not counted.

SELECT j.status AS status,
       count(*) AS jobs
FROM jobs j
WHERE j.created_at >= $1
  AND j.created_at <  $2
GROUP BY j.status
ORDER BY jobs DESC, status;
```

### `stats_by_pool.sql` — how many jobs belong to each pool?

Same window rule as `stats_by_state.sql`; one row per pool with jobs.

```sql
-- stats_by_pool.sql — the stats page: how many jobs belong to each
-- pool, for jobs created inside a time window.
--
-- Parameters:
--   $1 timestamptz — window start (inclusive)
--   $2 timestamptz — window end (exclusive)
--
-- Columns, in order:
--   pool text  the job's pool (PoolFor(spec))
--   jobs bigint how many jobs are in that pool
--
-- One row per pool that has at least one job. Same created_at window
-- rule as stats_by_state.sql.

SELECT j.pool AS pool,
       count(*) AS jobs
FROM jobs j
WHERE j.created_at >= $1
  AND j.created_at <  $2
GROUP BY j.pool
ORDER BY jobs DESC, pool;
```

### `stats_duration.sql` — the duration and cost shape of finished runs.

`$1`, `$2` = the window over `finished_at`. p50/p95 wall time and
measured cost plus the window total; NULLs are skipped by the
percentiles, the count and sum still cover the window. Exactly one row.

```sql
-- stats_duration.sql — the stats page: run duration and cost shape
-- (p50 / p95) for finished runs inside a time window.
--
-- Parameters:
--   $1 timestamptz — window start over finished_at (inclusive)
--   $2 timestamptz — window end (exclusive)
--
-- Columns, in order:
--   runs            bigint  finished runs in the window
--   p50_duration_ms double precision  median wall time (ms), NULL if none
--   p95_duration_ms double precision  95th-percentile wall time (ms)
--   p50_cost_usd    numeric  median measured cost, NULL if none
--   p95_cost_usd    numeric  95th-percentile measured cost
--   total_cost_usd  numeric  sum of measured cost over the window
--
-- Only runs with a finished_at inside the window count; runs still
-- running, and runs whose duration_ms or cost_usd is NULL, are skipped
-- by percentile_cont (the count and the sum still cover the window).
-- The result is always exactly one row.

SELECT count(*)                                   AS runs,
       percentile_cont(0.5)  WITHIN GROUP (ORDER BY duration_ms)
                                                 AS p50_duration_ms,
       percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms)
                                                 AS p95_duration_ms,
       percentile_cont(0.5)  WITHIN GROUP (ORDER BY cost_usd)
                                                 AS p50_cost_usd,
       percentile_cont(0.95) WITHIN GROUP (ORDER BY cost_usd)
                                                 AS p95_cost_usd,
       coalesce(sum(cost_usd), 0)                AS total_cost_usd
FROM job_runs
WHERE finished_at >= $1
  AND finished_at <  $2;
```