# Jobs in PostgreSQL, dispatched by RabbitMQ

Epic **JDB** (Plane `JDB-1`). Nathan, voice, 2026-12-13:

> "work should be happening from RabbitMQ ... we need another database
> because RabbitMQ sucks for fetching things from it ... It should be a
> database that you can see all the jobs that are in there ... a link
> RabbitMQ and Postgres ... so we can keep the ledger. This is why I want
> to go to Kafka-ish, so we have a ledger of stuff. But it was getting kind
> of a nightmare. RabbitMQ is still better for this stuff anyway. The only
> thing is it's hard to have insight into it."

Framing (Nathan, same day): Jarvis is an operating system around the AI.
There is one job queue, and a worker system that turns any VRAM on the
network — the 4090 box, the iGPU, the M1 Max, more later — into slots.
Bots take jobs from the queue and run them in whatever slot fits. **This
plan builds that queue.**

Checked against origin/main `d905535` and the live box on 2026-12-13.
It replaces `docs/jobs/j1-jobs-database.md` (2026-10-21, never built).

## In one paragraph

PostgreSQL on the box holds every job (`jobs`) and an append-only ledger
of everything that happens to a job (`job_events`). Every change to a job
is one database transaction that also writes its ledger row. When the
change makes the job runnable, the same transaction writes an outbox row.
A small relay (`jobsd`) turns outbox rows into RabbitMQ messages on
per-pool dispatch queues. Workers anywhere on the LAN wait on those
queues and ack each message as soon as it arrives. A worker then claims
the best job for its slot in Postgres and holds a lease on it that it
keeps renewing. If a worker vanishes, its lease runs out and the job
goes back to the queue. RabbitMQ never holds a job, so neither the
30-minute ack timeout nor a broker restart can lose a job or run it
twice. Postgres never waits on RabbitMQ: if the broker is down, dispatch
slows to a 30-second poll and keeps going. Nathan reads all of it with
`psql jarvis`, and on dashboard pages that show their SQL.

## Today (checked 2026-12-13)

- **Store.** `internal/agentjob` keeps one folder per job under
  `~/.local/share/jarvis/jobs/<id>/`: `job.json` (Spec), `state.json`
  (State) and loose files. There are 1,688 folders taking 18 GB, almost
  all of it `transcript.txt` (18.2 GB). All the job.json and state.json
  files together come to 4.4 MB. Run history is kept separately in
  `jobs.jsonl` (51 MB, `internal/queue/history.go`). Queue at round
  start: done 1341, failed 96, parked 106, ready 8, waiting 6, running 1.
- **Claims are single-host.** `Store.Claim` flocks `jobs/<id>/lock` and
  records the PID. A claim counts as dead when `kill(pid,0)` fails; for
  loop claims, when nobody holds `loop.lock`. Neither can see a process
  on another machine, and both already misfire across container PID
  namespaces:
  - `RecoverLoopClaims` exists because of ~70 repeat rounds on
    2026-11-29/30.
  - `LocalRunning` inside loopd checks host PIDs it cannot see
    (inferred).
  - There is no lease and no heartbeat.
- **Unlocked read-modify-writes.** Most mutations read the file and
  write it back without a lock: `SetStatus`, `Yield`, `Wake`, `finish`,
  the job.json setters and `SweepDeps`. All writers also share one
  `<file>.tmp` name.
- **The silent second store.** `DataDir()` is `$JARVIS_DATA_DIR` or
  `$HOME/.local/share/jarvis`, and `Open` runs `MkdirAll(dir/jobs)`. So
  any other user (nathan, root, a sudo that resets HOME) silently gets a
  new empty store, and `add` writes into it. That is how six plan jobs
  were lost today.
- **Who uses the store.**
  - Host: `jarvis-jobs` (under agent-run and agent-cloud), task-runner,
    resourced (stats `state.json` mtimes), jarvis-photo, jarvis-mq,
    jarvis-reply, superagent, loopctl, jarvis-improve,
    jarvis-deploy-apply, jarvis-migrate.
  - Containers, each mounting the whole data dir as uid 1001: dashboard,
    chat (which also globs `jobs/*/state.json` itself), ha, worker,
    switchboard, loopd, plane-sync, review-sweep, sched-audit. voice
    mounts `jobs/` read-only.
  - Readers outside Go that open the files directly: `memory_service.py`,
    `voice_service.py`, `improve_topup.py`, `think_topup.py`,
    `think_digest.py`, `jarvis-worktree-prune`, `engine_cutover`,
    `engine_ctx_bump`, `bench_runtime.sh`, and the two e2e scripts
    (which `rm -rf` job folders).
- **Dispatch is polling.**
  - agent-run calls `next`; in full auto it sleeps 60 s when there is
    nothing to do.
  - agent-cloud's N workers call `next -lane cloud` every 30 s.
  - loopd calls `NextLoop` on every idle scheduler pass (floor 200 ms).
  - Every poll lists every job folder.
- **RabbitMQ** (`jarvis-rabbitmq`) carries events, mailboxes, `cap.*`,
  `flow.*` and wakes, but not the job list.
  - AMQP 5672 is bound to 127.0.0.1; MQTT 1883 is on the LAN.
  - There is one broker user, `jarvis`. It is an administrator, and its
    password is in the repo (`docker-compose.yml`,
    `internal/queue/connection.go`, `rabbitmq/definitions.json`).
  - No `consumer_timeout` is set, so RabbitMQ's 30-minute default
    applies. That timeout is the reason jobs left RabbitMQ in J0.
- **Shared settings.** `internal/settings` is one file,
  `<dataDir>/settings.json`, edited on the dashboard's `/settings` page
  (pf-1/pf-2). It has no endpoint settings; compose passes
  `RABBITMQ_URL` to services inline.
- **Secrets.** `internal/secrets` stores one file per secret under
  `~/.local/share/jarvis/secrets/` (0600). The CLI is `jarvis-secrets`.
- **No Postgres anywhere:** no compose service, no Go driver, no `psql`
  on the host.
- **Kafka.** Nathan halted the migration on 2026-12-12. `kafka`,
  `kafka-init`, `kafka-exporter` and `kshadow` still run as an inert
  shadow, and nothing on the live path reads Kafka.
- **NAS** (111.1.2.222, SMB share `Jarviss`, credentials in
  `/etc/jarvis-nas.credentials`). `/mnt/jarvis` exists but nothing is
  mounted there, and nothing is backed up.
- **Plans this builds on.**
  - pq-1 (N cloud workers) and pq-2 (epic round-robin, back-off) are
    built.
  - lw-4 (local worker count with brain-slot leases) is not built.
  - resourced leases VRAM and RAM per device, but no agent job asks it
    for a slot.

## Decided (Nathan, 2026-12-13)

- Postgres and RabbitMQ run on the AI box (111.1.2.27, amd64, 10 GbE), not
  on the NAS. Postgres is a new compose service next to `jarvis-rabbitmq`.
- **Where they run is a setting.** The setting holds host, port, TLS
  on/off, user and the secret's *name*. It is shown on `/settings` and
  read by every service and node. Moving Postgres or RabbitMQ means
  changing the setting and restarting; pgq-3 says what restarts.
- The NAS is the off-box backup target. A nightly `pg_dump` goes to the
  NAS when it is mounted, else to local disk. Dumps are kept 14 days, and
  there is a restore drill.

- **Transcripts are debug logs, not job data** (Nathan, 2026-12-13,
  after the duplicate-opus-job incident). What a job leaves behind is
  what an engineer leaves: the code (with comments where a decision is
  not obvious), the commit message and PR description, and a board
  comment when a future reader needs it. The job row keeps instructions,
  plan, summary, PR link, cost, status history and attachments. The raw
  round stream is kept *apart* from the job store as a compressed debug
  log under a retention rule, linked from the job (one click on the job
  page), never read to run a job. What is worth keeping is picked by the
  model that did the work: each round ends by writing a short
  `job-notes.md`, attached to the job. No backfill of old transcripts.
  See card pgq-28.

## Design

### 1. Postgres is the source of truth and the ledger

| table | holds | written |
|---|---|---|
| `jobs` | one row per job: `spec` (= job.json) and `state` (= state.json) as jsonb, plus pool, group, affinity, lease, version | every store write |
| `job_events` | the ledger: one row per change — seq, time, job, event, from/to status, actor, db user, detail | in the same transaction as the change |
| `job_runs` | one row per attempt: worker, node, pool, driver, model, start/end, outcome, tokens, cost, kWh | at run start and end; backfilled from `jobs.jsonl` |
| `job_outbox` | doorbells waiting to be published | in the same transaction as the change; jobsd marks them sent |
| `job_files` | the small files a resumed round needs on any node: `continuation.md`, `continuation.json`, `results.json`, `wake.json` | the store |
| `store_settings` | the store's own settings: `cloud_workers`, `per_epic_parallel`, `served`, `band_order`, `default_affinity`, `job_lease_seconds` | the store |
| `workers` | every worker slot seen: id, node, pool, version, last seen, current job | worker heartbeats |

**Why each row stores the whole document.** Spec has 30 fields and
State has 35, and both grow every few weeks. A column per field would
need a migration for every new field. Worse, a field a migration forgot
would be silently dropped, which is the classic dual-store bug.

Instead:
- `spec` and `state` hold exactly the JSON the Go structs write. A test
  checks that a job round-trips without loss.
- The columns people query (`status`, `title`, `driver`, `owner`,
  `priority`, `created_at`, `finished_at` …) are **generated by
  Postgres** from those documents.

So the code writes documents and people query columns, and the two can
never disagree. The view `jobs_v` spreads out the rest (summary, pr_url,
error, model, tags, depends_on).

**Events.** Every store write names its event (`claimed`, `yielded`,
`woken` …). A write that does not, such as a plain `SetStatus`, gets an
event derived from the status change: →ready is `requeued`, →done is
`finished`, and so on (full list in pgq-7).
- `actor` is the worker id (`box/cloud/2`, `m1/brain/1`) or
  `<binary>:<user>@<host>`.
- `db_user` is filled by Postgres (`current_user`), so the ledger also
  records which credential made each change.
- Heartbeats are not events; they only move `lease_until`.
- A trigger refuses any UPDATE or DELETE on `job_events`.

This is the Kafka-like ledger Nathan asked for. Unlike Kafka, it is
written in the same transaction as the change it records, it joins to
the job row, and it can be queried with SQL.

### 2. RabbitMQ rings the doorbell; Postgres hands out the job

A dispatch message is a **doorbell, not the job**: "pool `brain` has new
runnable work (job X became ready)". A worker that gets one acks it at
once, then asks Postgres for the best job for its slot.

Why a doorbell and not the job itself:
- **The picker's rules need the whole queue.** pq-2's rules are epic
  round-robin, the per-epic cap, band → priority → age, back-off and
  owner pins. On top come the brain, runtime and game holds and engine
  health. All of it is Go code. A FIFO or priority queue cannot express
  it; the existing Go picker running over Postgres can.
- **Nothing can be lost or run twice through RabbitMQ.** A lost doorbell
  costs at most one poll interval, and a duplicate finds nothing to
  claim. The 30-minute ack timeout never applies, because nothing stays
  unacked.
- **RabbitMQ is still how work moves.** Workers sleep on the dispatch
  queue and wake within milliseconds instead of polling. Every doorbell
  is in the ledger as a `dispatched` event carrying its outbox id. That
  is the RabbitMQ↔Postgres link Nathan asked for.

**Transactional outbox.** The write that makes a job runnable inserts a
`job_outbox` row in the same transaction. Rules (pgq-9):
1. Status becomes `ready` from anything else: a doorbell for the job.
   This covers ingest, requeue, wake, release, unpark, dep-unblock,
   nightly enqueue, lease expiry and restart.
2. A ready job's `not_before` is cleared: a doorbell.
3. A job becomes `done`: a doorbell for each ready job that lists it in
   `depends_on`.
4. A job leaves claimed/running/paused: one doorbell for each (pool,
   affinity) that has ready jobs in the same group, because its per-epic
   slot is now free.
5. jobsd's timer finds a ready job whose `not_before` has passed: a
   doorbell (jobsd, pgq-17).

jobsd relays the outbox:
1. It waits on `LISTEN job_outbox`, with a 2 s poll as a fallback.
2. It selects pending rows: `SELECT … WHERE published_at IS NULL ORDER
   BY id FOR UPDATE SKIP LOCKED LIMIT 100`.
3. It publishes each one with publisher confirms.
4. It sets `published_at`, inserts a `dispatched` event, and commits.

A crash between publish and commit re-sends the doorbell. That
duplicate is harmless.

**Topology.**
- One direct exchange, `dispatch`.
- One queue per pool and affinity, `dispatch.<pool>.<affinity>`, bound
  with key `<pool>.<affinity>` (e.g. `dispatch.brain.box`,
  `dispatch.cloud.box`, later `dispatch.brain.any`).
- Queue settings: durable, `x-max-length 100` with `x-overflow
  drop-head`, `x-message-ttl 3600000`, no dead-lettering.
- A doorbell is a hint and the job is safe in Postgres. So these queues
  are the one documented exception to "nothing disappears silently"
  (invariant 9 in `docs/event-driven.md`).
- Every side declares the queues on demand with one shared args
  constant. `definitions.json` is not touched, so the broker does not
  need a restart.

**The worker loop.** A worker on node N that serves pool P runs:

```
loop:
  (box brain pool, once lw-4 lands: hold a resourced brain-slot lease)
  job = pick + claim in Postgres for (P, N)
  if none: wait up to 30 s for one doorbell on dispatch.P.any or
           dispatch.P.N, ack it at once, loop
  run the round; the store renews the job lease every 30 s
  finish (fenced by the lease)
```

For the bash loops this is one new flag. `jarvis-jobs next -wait 60s`
returns as soon as a job is runnable, or exits 1 after 60 s, just like
`next` today. If RabbitMQ is down, `-wait` polls Postgres every 30 s
instead: slower, but not stopped.

**The claim.**
1. Take a transaction-scoped advisory lock.
2. Run the existing Go picker over a light list of jobs (without their
   `instructions`).
3. Re-check the chosen job's group cap.
4. Claim it: `UPDATE jobs SET state=…, lease_owner=$worker,
   lease_until=now()+ttl, version=version+1 WHERE id=$id AND
   status='ready' AND version=$seen`.

Claims happen a few times a minute, so serialising them costs nothing,
and it makes the per-epic cap exact across nodes. J1 planned `SELECT …
FOR UPDATE SKIP LOCKED` instead. That pattern fits a queue where "first
row in ORDER BY wins", but our order is computed in Go. So we read under
one lock and claim with a conditional UPDATE, which also stays as a
second guard.

**Leases replace PID and `loop.lock` liveness.**
- **Taking the lease.** A claim sets `lease_owner` (the worker id) and
  `lease_until = now() + job_lease_seconds` (default 180).
- **Renewing it.** The claiming process renews the lease every 30 s for
  as long as it lives. There is one renewal goroutine per Store, so the
  Runner, loopd and task-runner all get it for free.
- **Expiry.** A lease expires when `lease_until < now()`, but only once
  Postgres has itself been up for longer than one TTL. So a database
  restart never requeues live rounds.
- **Reaping.** jobsd reaps every 15 s, and so does `next`, the way it
  runs `Recover` today. A reaped job goes back to ready with a
  `lease_expired` event, and that rings the doorbell.
- **Fencing.** A process that held the lease but no longer owns it has
  its writes refused, and the ledger gets a `stale_write` event. A
  laptop that wakes after its job moved on cannot overwrite the new run.
- **When a renewal misses.** If another worker owns the job now, or the
  job is `ready` again, the worker kills its round. If the job left the
  claimed states through a normal write (yield, finish, stop), the
  worker just stops renewing.
- **No orphans.** The driver child runs with `Pdeathsig`, so a dead
  runner never leaves a live round behind. pq-5 found orphaned `claude`
  children being re-claimed.

**A node vanishes mid-job.**
- The lease runs out within 3 minutes of the last heartbeat.
- The job is ready again, with a `lease_expired` event naming the owner
  and the last lease time. A doorbell goes out, and another slot takes
  the job.
- If the job had yielded before, the new round resumes from its
  continuation (now in `job_files`, so any node can read it). Work the
  lost node never pushed is lost, as when a round crashes today.
- The node's AMQP connection drops. At most one doorbell was in flight,
  and it was already acked.
- The node's `workers.last_seen` goes stale, and the Nodes page shows it
  offline.
- When the node comes back, its runner's first renewal misses. It kills
  the stale round, and any final write it attempts is refused.
- `jarvis-jobs drain-node <node>` requeues a node's jobs at once. This
  is the Mac's "leaving now" command.

**Postgres down.** Nothing can be claimed or finished, but rounds that
are running carry on. The runner retries its final write for 15 minutes,
then spools it to disk, and the next `next` replays it (pgq-15). One
source of truth costs exactly this. The recovery path is the nightly
dump and the restore drill.

### 3. Pools, slots and nodes

A **pool** is what a job needs; a **slot** is a worker that provides it.
`PoolFor(spec)`:

| job | pool | served today by |
|---|---|---|
| driver `local` (or empty), `superagent` | `brain` | agent-run local lane (box) |
| driver `igpu` | `igpu` | agent-run local lane (box) |
| driver `sonnet`, `opus`, `fable` | `cloud` | agent-cloud workers 1..N (box) |
| driver `loop` | `loop` | loopd (box) |
| tag `photo` (any driver) | `photo` | the photo window (jarvis-photo) |
| any other driver `X` | `X` | whoever serves pool X: a new kind of slot needs no queue code |

**Affinity** says which node may run a job.
- A tag `node:<name>` pins the job to that node; a tag `anywhere` frees
  it.
- Otherwise the store setting `default_affinity` decides, and it is
  **`box` until the M1 plan proves a remote runner**. Most jobs today
  touch the box: docker, systemd, the deploy tree.
- A worker on node N claims jobs whose affinity is `any` or `N`.

How it fits what exists:
- **pq-1 (built).** Each cloud worker becomes a consumer of
  `dispatch.cloud.*` (`box/cloud/<n>`), and its claim moves from the
  per-job flock to Postgres. Each worker still gets its own worktree,
  NoBrakes marker and signal dir.
- **pq-2 (built).** The picker is the same code, now reading Postgres.
  `served` and `per_epic_parallel` move into `store_settings`. The claim
  lock makes the per-epic cap exact across workers and nodes.
- **lw-4 (not built).** `local_workers` is the number of `brain`
  workers on the box, and each takes a resourced brain-slot lease
  before it claims.
  - These are two different leases. The **job lease** (Postgres) says
    who runs this job. The **slot lease** (resourced) says which VRAM
    the worker uses.
  - lw-4 must spell its command `workers --lane local`, because pq-1
    already owns `workers [N]` for the cloud lane.
- **resourced** stays each node's arbiter of VRAM, the swap window, and
  the game and voice holds. It never holds jobs. Its window controller
  reads ready photo jobs through the store (pgq-8 replaces its
  `state.json` stat).
- **"VRAM anywhere as slots".** A machine joins by running workers for
  the pools it can serve, and by registering its VRAM with resourced.
  The queue, the claim and the ledger do not change.
  - The M1 Max's brain copies become `brain` workers `m1/brain/<n>`.
  - They need the endpoints (pgq-3) and a node credential (pgq-27).
  - They need leases and `drain-node` for sleep and leaving (pgq-14).
  - They need a job-level `anywhere` tag, or `default_affinity any`,
    for the jobs they may take.
  - That plan is being written in parallel (job m1-plan-1).
- **loopd** stays box-only, because its loop files live on the box. It
  claims when a `dispatch.loop.*` doorbell rings instead of on every
  idle pass (pgq-19).

### 4. Remote access and credentials

- **Postgres** is published on `111.1.2.27:5432` only.
  - TLS is on (`hostssl`, clients use `sslmode=verify-full`). The server
    cert comes from a small Jarvis CA (`scripts/jarvis-ca`,
    `/var/lib/jarvis/tls/`).
  - `pg_hba` admits only the LAN /24 and the docker bridges, with
    scram-sha-256.
  - Box services use the same address and TLS as the Mac. With one
    endpoint for everyone, moving it really is a setting change.
- **RabbitMQ.** Port 5672 stays on loopback and the compose network.
  Nodes use AMQPS on `111.1.2.27:5671` with the same CA (pgq-27).
  - The broker's admin password leaves the repo first (pgq-26).
    Otherwise anyone who has read the repo could log in as administrator
    once the broker is on the LAN.
- **Postgres roles.**
  - `jarvis_owner` owns the schema and runs migrations.
  - `jarvis_app` is for box services and the agent's CLI: all job DML,
    but insert-only on `job_events`.
  - `jarvis_worker` is a group for nodes: claim, heartbeat, finish, add
    sub-jobs, write events.
  - `node_<name>` is one login per node, a member of `jarvis_worker`.
  - `jarvis_read` is a SELECT-only group that also covers future tables.
    Its members are `nathan` and `jarvis_reader` (the dashboard's
    insight pages and the Python readers).
- **Broker users.** Each node gets one `node-<name>` user from
  `rabbitmq/remote-user.sh`. Its rights cover `dispatch.*`, its own
  `cap.*` queues and its mailbox.
- **Secrets.** Credentials live in the secrets store (`postgres-<role>`,
  `rabbitmq-<user>`). They are never in the repo, never in an env file
  in the repo, and never on argv: scripts pass passwords on stdin. The
  settings hold only the secret's name.
  - A node keeps a copy of its credentials in its own secrets store.
  - `scripts/jarvis-node add <name>` makes both credentials and says how
    to install them. `revoke` turns both off (`ALTER ROLE … NOLOGIN`,
    `rabbitmqctl delete_user`).
- **Nathan** runs `psql jarvis` as himself: role `nathan`, read-only,
  password in `~nathan/.pgpass` (0600). `PGHOST`, `PGSSLMODE` and
  `PGSSLROOTCERT` come from `/etc/profile.d/jarvis-pg.sh`.

### 5. Where each piece of store state lives after JDB

| state | after JDB | why |
|---|---|---|
| job.json, state.json | `jobs` | the truth, shared by every node |
| status history | `job_events` | the ledger |
| jobs.jsonl run records | `job_runs` (jobs.jsonl is still written; retiring it is not in this plan) | cost and time per run |
| continuation.md/.json, results.json, wake.json | `job_files` | a round resumed on another node needs them |
| settings/cloud_workers, per_epic_parallel, served.json, band_order.json | `store_settings` | the picker on any node needs them |
| `settings/jobs_backend.json` | file | read before the database is open |
| output.txt, plan.md | `job_files` | small, and part of what the job leaves behind (Nathan: every document a job needs is attached to it) |
| job-notes.md (new) | `job_files` | the round's own short notes: decisions, discoveries, what is left (pgq-28) |
| transcript.txt | compressed debug log outside the store, path in `jobs.transcript_ref`, 30-day retention (pgq-28) | debug only; never read to run a job |
| power.json, messages.jsonl, events.jsonl, ops/, approvals/ | files in `jobs/<id>/` on the box | loopd's own files; shipping a remote runner's transcript to the box is the M1 plan's |
| errq/, photos/, inbox/, suspended-models/, runtime.hold, loop.lock, brain-hold | files on the box | box-local coordination, unchanged |

### 6. Migration with no downtime

One store setting, `jobs_backend`, is read when a store opens. It lives
in `<dataDir>/settings/jobs_backend.json`; the env var
`JARVIS_JOBS_BACKEND` overrides it for tests.

| mode | reads | writes | claims |
|---|---|---|---|
| `files` (today) | files | files | flock + PID |
| `dual` | files | files, then Postgres (a Postgres error is logged, never returned) | flock + PID |
| `db` | Postgres | Postgres, then a file mirror (re-read under the job's flock; jobsd also mirrors changes made by other nodes) | Postgres + lease |
| `dbonly` | Postgres | Postgres; job.json/state.json frozen read-only | Postgres + lease |

Steps:
1. Refactor so every write goes through one seam (pgq-7/8). Behaviour
   does not change.
2. Turn on dual write, backfill idempotently, and run `db verify` until
   it is clean for 24 h (pgq-12).
3. Switch reads and claims to Postgres. Claims already in flight get a
   12 h legacy lease (pgq-16).
4. Stop the file writes once nothing reads the files (pgq-22).

Each live step can be undone with one command:
- `db → dual`: the files are current through the mirror.
- `dbonly → db`: `jarvis-jobs db export` first rewrites every file from
  Postgres.

Rounds are never killed. A round started under the old mode finishes
through a fresh `jarvis-jobs` process, which reads the new mode.

**`jarvis-jobs` keeps its exact CLI**: every subcommand, flag, output
line and exit code stays. These are added:
- `next -wait D` and `next -pool P`
- `list -json` and `show -json`
- `db status|mode|migrate|backfill|verify|export|replay|claim-as|default-affinity`
- `nodes`, `drain-node`, `purge`, `version`, `init`

### 7. Insight

- **`psql jarvis`** for Nathan, with the views `jobs_v` and `runs_v`.
  `docs/jobs-database.md` (pgq-24) holds the example queries. Each query
  is a file in `internal/jobdb/queries/` that a test runs, so the docs
  cannot go stale.
- **Dashboard pages** read Postgres as `jarvis_reader`. Every panel has a
  "SQL" toggle that shows its query, ready to paste into psql.
  - **Ledger**: a live tail of `job_events`, filterable by job, event
    and actor.
  - **Job timeline**: one job's events and runs.
  - **History**: finished jobs, filterable by owner, driver, epic, status
    and date.
  - **Stats**: per model and driver per day — runs, wall time, median
    time, tokens, cost, kWh; plus failures per day with the top errors.
  - **Nodes**: each worker's pool, current job and last seen.
  - On the existing queue page: dispatch queue depths and outbox lag.
  - Times are rendered with moment in the viewer's time zone.
- **Metrics.** jobsd's `/metrics` (outbox pending and oldest age,
  doorbells sent, claims per pool, leases held and expired, stale
  writes) is scraped by Prometheus for Grafana.

Example queries (they go into `docs/jobs-database.md` as they are):

```sql
-- what is waiting to run, by pool
SELECT pool, affinity, count(*) FROM jobs
WHERE status = 'ready' GROUP BY 1, 2 ORDER BY 3 DESC;

-- everything that happened to one job
SELECT seq, at, event, from_status, to_status, actor, detail
FROM job_events WHERE job_id = 'pq-4' ORDER BY seq;

-- today's failures
SELECT id, title, driver, finished_at, left(state->>'error', 120) AS error
FROM jobs WHERE status = 'failed' AND finished_at >= date_trunc('day', now())
ORDER BY finished_at DESC;

-- cost and time per model per day, last 30 days
SELECT date_trunc('day', started_at) AS day, model, count(*) AS runs,
       sum(finished_at - started_at) AS wall, sum(cost_usd) AS cost_usd,
       sum(input_tokens) AS tok_in, sum(output_tokens) AS tok_out, sum(kwh) AS kwh
FROM job_runs WHERE started_at > now() - interval '30 days'
GROUP BY 1, 2 ORDER BY 1 DESC, cost_usd DESC NULLS LAST;

-- median round time per driver, last 7 days
SELECT driver, count(*) AS runs,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY finished_at - started_at) AS median
FROM job_runs WHERE finished_at IS NOT NULL AND started_at > now() - interval '7 days'
GROUP BY 1 ORDER BY 2 DESC;

-- who is running what, and how long their lease has left
SELECT id, title, lease_owner, lease_until - now() AS lease_left FROM jobs
WHERE status IN ('claimed', 'running', 'paused') ORDER BY lease_until;
```

### 8. Kafka and kshadow: retire them

**Recommendation:** retire `kafka`, `kafka-init`, `kafka-exporter` and
`kshadow` (pgq-25). That card asks Nathan first, because the Kafka
banner requires his explicit decision. Why retire them rather than feed
Kafka from `job_events`:
- **`job_events` is the ledger Nathan wanted from Kafka.** It is written
  in the same transaction as the change, joins to the job row, and is
  queried with SQL. Kafka's mirror records AMQP messages, not job state.
  To say "what happened to job X" it would have to re-derive that.
- **Feeding Kafka from `job_events` would make a second copy of the
  ledger that nobody reads.** Nothing on the live path reads Kafka, and
  the migration is halted.
- **Keeping it costs real upkeep.** A JVM broker, a mirror, an exporter,
  two specs, a dashboard page and a parity gate all exist to maintain a
  shadow that nothing acts on.

The Kafka data volume is kept for 30 days after the containers go, then
deleted by hand.

### 9. Backups

**Nightly backup.** `scripts/jarvis-pg-backup` runs on a timer at 03:30.
1. It runs `pg_dump -Fc` inside the container.
2. The dump goes to `/mnt/jarvis/backups/jarvis-db/` when the NAS is
   mounted (automount, pgq-4), else to
   `/var/lib/jarvis/backups/jarvis-db/`. When the NAS is back, local
   dumps are copied to it.
3. A dump counts only after `pg_restore -l` lists it cleanly.
4. Both places keep 14 days.
5. A failure goes to Discord.

**Restore drill.** `scripts/jarvis-pg-restore-drill` runs on a monthly
timer, and on demand.
1. It restores the newest dump into `jarvis_restore_drill`.
2. It compares the tables and row counts with live.
3. It drops the drill database.
4. It reports PASS or FAIL to Discord.

**Size.** The job rows are about 5 MB, so a dump stays small for a long
time: transcripts are not in the database.

### 10. Settings: where Postgres and RabbitMQ run

`internal/settings` gets an `Infra` block (pgq-3), shown on `/settings`.
It holds, for each of Postgres and RabbitMQ: host, port, TLS on/off,
database or vhost, user, and the name of the password secret.
- `internal/infra` builds the DSN or URL from it. The env vars
  `JARVIS_PG_DSN` and `RABBITMQ_URL` still win, for tests and
  emergencies.
- Box services read `<dataDir>/settings.json`.
- Nodes read `GET /api/infra` on the dashboard (it carries no secret
  values) and keep a local copy for when the dashboard is down.

**What restarts when the setting changes:**
- Every service whose spec `depends_on: postgres` (or `rabbitmq`).
  `scripts/jarvis-infra-restart postgres|rabbitmq` reads that list from
  the specs and restarts them. agent-run goes through
  `agent-run-restart`, so no round is cut.
- Every node's runner.
- For Postgres, also `/etc/profile.d/jarvis-pg.sh`.

Until pgq-26 lands, the existing RabbitMQ clients still take
`RABBITMQ_URL` from compose. Until then, moving the broker also needs
that compose edit.

## Schema (migration 0001)

`internal/jobdb/migrations/0001_jobs.sql` is applied as `jarvis_owner`
by `jarvis-jobs db migrate`; the roles already exist
(`scripts/setup_postgres.sh`). Tables are not schema-qualified, so the
tests can apply the same file into a throwaway schema.

```sql
-- Generated columns need an IMMUTABLE function. The store writes RFC3339
-- with a zone, so the cast does not depend on the session TimeZone.
-- Empty, Go's zero time, or garbage -> NULL (a bad timestamp must never
-- block a write).
CREATE FUNCTION jarvis_ts(t text) RETURNS timestamptz
LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
  IF t IS NULL OR t = '' OR t LIKE '0001-01-01%' THEN RETURN NULL; END IF;
  RETURN t::timestamptz;
EXCEPTION WHEN others THEN RETURN NULL;
END $$;

CREATE TABLE jobs (
  id          text PRIMARY KEY
              CHECK (id <> '' AND id NOT IN ('.', '..') AND strpos(id, '/') = 0),
  spec        jsonb NOT NULL,                 -- job.json, the Go Spec
  state       jsonb NOT NULL,                 -- state.json, the Go State
  pool        text  NOT NULL,                 -- PoolFor(spec)
  grp         text  NOT NULL,                 -- Spec.Group() (pq-2)
  affinity    text  NOT NULL DEFAULT 'box',   -- node name or 'any'
  lease_owner text,                           -- worker id while claimed
  lease_until timestamptz,
  version     bigint NOT NULL DEFAULT 1,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  -- derived from the documents; never written by the code
  status      text GENERATED ALWAYS AS (state->>'status') STORED,
  title       text GENERATED ALWAYS AS (spec->>'title') STORED,
  driver      text GENERATED ALWAYS AS (coalesce(nullif(spec->>'driver', ''), 'local')) STORED,
  class       text GENERATED ALWAYS AS (spec->>'class') STORED,
  owner       text GENERATED ALWAYS AS (coalesce(nullif(spec->>'owner', ''), 'nathan')) STORED,
  epic        text GENERATED ALWAYS AS (spec->>'epic') STORED,
  priority    int  GENERATED ALWAYS AS (((spec->>'priority')::numeric)::int) STORED,
  created_at  timestamptz GENERATED ALWAYS AS (jarvis_ts(spec->>'created_at')) STORED,
  claimed_at  timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'claimed_at')) STORED,
  started_at  timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'started_at')) STORED,
  finished_at timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'finished_at')) STORED,
  not_before  timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'not_before')) STORED
);
CREATE INDEX jobs_status     ON jobs (status);
CREATE INDEX jobs_pool_ready ON jobs (pool, affinity) WHERE status = 'ready';
CREATE INDEX jobs_grp        ON jobs (grp);
CREATE INDEX jobs_lease      ON jobs (lease_until) WHERE lease_owner IS NOT NULL;
CREATE INDEX jobs_created    ON jobs (created_at);
CREATE INDEX jobs_finished   ON jobs (finished_at);
CREATE INDEX jobs_tags       ON jobs USING gin ((spec->'tags'));
CREATE INDEX jobs_deps       ON jobs USING gin ((spec->'depends_on'));

CREATE TABLE job_events (
  seq         bigserial PRIMARY KEY,           -- the ledger offset
  at          timestamptz NOT NULL DEFAULT clock_timestamp(),
  job_id      text NOT NULL,                   -- no FK: the ledger outlives a purge
  event       text NOT NULL,
  from_status text,
  to_status   text,
  actor       text NOT NULL,
  db_user     text NOT NULL DEFAULT current_user,
  detail      jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX job_events_job ON job_events (job_id, seq);
CREATE INDEX job_events_at  ON job_events (at);
CREATE INDEX job_events_ev  ON job_events (event, at);
CREATE FUNCTION job_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'job_events is append-only'; END $$;
CREATE TRIGGER job_events_append_only BEFORE UPDATE OR DELETE ON job_events
  FOR EACH ROW EXECUTE FUNCTION job_events_append_only();

CREATE TABLE job_runs (
  run_id         bigserial PRIMARY KEY,
  job_id         text NOT NULL,
  attempt        int  NOT NULL DEFAULT 1,
  worker         text NOT NULL DEFAULT '',
  node           text NOT NULL DEFAULT '',
  pool           text NOT NULL DEFAULT '',
  driver         text NOT NULL DEFAULT '',
  model          text NOT NULL DEFAULT '',
  source         text NOT NULL,                -- round | text | history
  started_at     timestamptz NOT NULL,
  finished_at    timestamptz,
  outcome        text NOT NULL DEFAULT 'running',
  duration_ms    bigint,
  input_tokens   bigint,
  output_tokens  bigint,
  est_cost_usd   numeric(12,6),
  cost_usd       numeric(12,6),
  kwh            double precision,
  power_cost_usd numeric(12,6),
  error          text,
  UNIQUE (job_id, started_at)
);
CREATE INDEX job_runs_started ON job_runs (started_at);
CREATE INDEX job_runs_model   ON job_runs (model, started_at);

CREATE TABLE job_outbox (
  id           bigserial PRIMARY KEY,
  created_at   timestamptz NOT NULL DEFAULT now(),
  job_id       text NOT NULL,
  routing_key  text NOT NULL,                  -- '<pool>.<affinity>'
  reason       text NOT NULL,
  published_at timestamptz
);
CREATE INDEX job_outbox_pending ON job_outbox (id) WHERE published_at IS NULL;
CREATE FUNCTION job_outbox_notify() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_notify('job_outbox', NEW.id::text); RETURN NEW; END $$;
CREATE TRIGGER job_outbox_notify AFTER INSERT ON job_outbox
  FOR EACH ROW EXECUTE FUNCTION job_outbox_notify();

CREATE TABLE job_files (
  job_id     text NOT NULL,
  name       text NOT NULL,                    -- continuation.md|continuation.json|results.json|wake.json
  body       bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (job_id, name)
);

CREATE TABLE store_settings (
  name       text PRIMARY KEY,
  value      text NOT NULL,                    -- the same text the file held
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE workers (
  worker_id  text PRIMARY KEY,                 -- '<node>/<lane-or-pool>/<n>'
  node       text NOT NULL,
  pool       text NOT NULL,
  info       jsonb NOT NULL DEFAULT '{}'::jsonb,   -- version, pid, model, vram
  started_at timestamptz NOT NULL DEFAULT now(),
  last_seen  timestamptz NOT NULL DEFAULT now(),
  job_id     text
);

CREATE VIEW jobs_v AS
SELECT id, status, title, driver, class, priority, owner, epic, pool, affinity,
       created_at, claimed_at, started_at, finished_at,
       state->>'duration' AS duration, state->>'model' AS model,
       state->>'ran_with' AS ran_with, state->>'pr_url' AS pr_url,
       state->>'summary' AS summary, state->>'error' AS error,
       spec->'depends_on' AS depends_on, spec->'tags' AS tags,
       lease_owner, lease_until, updated_at
FROM jobs;

CREATE VIEW runs_v AS
SELECT r.*, r.finished_at - r.started_at AS wall, j.title, j.owner, j.epic
FROM job_runs r LEFT JOIN jobs j ON j.id = r.job_id;

-- Rights. Explicit table lists (not "ALL TABLES IN SCHEMA public") so the
-- test schema gets the same grants.
GRANT SELECT ON jobs, job_events, job_runs, job_outbox, job_files,
                store_settings, workers, jobs_v, runs_v TO jarvis_read;
GRANT SELECT, INSERT, UPDATE, DELETE ON jobs, job_runs, job_outbox, job_files,
                store_settings, workers TO jarvis_app;
GRANT SELECT, INSERT ON job_events TO jarvis_app;
GRANT SELECT ON jobs_v, runs_v TO jarvis_app;
GRANT SELECT, INSERT, UPDATE ON jobs, job_runs, job_files, store_settings,
                workers TO jarvis_worker;
GRANT SELECT, INSERT ON job_events, job_outbox TO jarvis_worker;
GRANT USAGE ON SEQUENCE job_events_seq_seq, job_runs_run_id_seq,
                job_outbox_id_seq TO jarvis_app, jarvis_worker;
ALTER DEFAULT PRIVILEGES FOR ROLE jarvis_owner IN SCHEMA public
  GRANT SELECT ON TABLES TO jarvis_read;
```

## Cards

Drivers follow the house rule: every card runs on the local model unless
it benchmarks, restarts or swaps the brain, or migrates the live store.
Those run on Sonnet, with the reason in the card heading and a rollback
step.

Card ids are plan ids (`pgq-N`), not Plane refs. The epic item is
`JDB-1`: post board comments there (`jarvis-board comment JDB-1 …`),
never with `pgq-N` as the ref.

| id | driver | depends | title |
|---|---|---|---|
| pgq-1 | local | – | no silent second store: CLIs refuse to create an empty store |
| pgq-2 | local | – | Postgres compose service, Jarvis CA + TLS, roles, `psql jarvis` for Nathan |
| pgq-3 | local | – | infra endpoints in shared settings, `internal/infra`, `/api/infra`, restart list |
| pgq-4 | local | – | NAS automount at /mnt/jarvis for backups |
| pgq-5 | local | pgq-2,pgq-4 | nightly pg_dump (NAS else local, 14 days) + restore drill |
| pgq-6 | local | pgq-2,pgq-3 | `internal/jobdb`: pgx, migrations, schema 0001, test harness, `db migrate|status` |
| pgq-7 | local | – | store seam 1: every write through `update`/`create` with an event (store, group, wait, errwait, nightly) |
| pgq-8 | local | pgq-7 | store seam 2: runner, loop, coordination files, store settings, outside Go readers |
| pgq-9 | local | pgq-6,pgq-8 | Postgres write path + `dual` mode: events, outbox rules, files, settings |
| pgq-10 | local | pgq-9 | `db backfill` / `verify` / `export` (+ jobs.jsonl → job_runs) |
| pgq-11 | local | pgq-9 | runs ledger: History also writes `job_runs` |
| pgq-12 | sonnet | pgq-5,pgq-10,pgq-11 | LIVE: dual write on, backfill, 24 h clean verify |
| pgq-13 | local | pgq-9 | Postgres read path + file mirror; `version`, `show -json`, `list -json` |
| pgq-14 | local | pgq-13 | claims under one lock, job leases, reaper, fencing, `drain-node` |
| pgq-15 | local | pgq-14 | Postgres outages: retry, spool, replay; loud errors |
| pgq-16 | sonnet | pgq-12,pgq-14,pgq-15 | LIVE: Postgres becomes the truth (`db` mode) |
| pgq-17 | local | pgq-14 | `jobsd`: outbox relay to RabbitMQ, reaper, back-off timer, mirror pass, metrics |
| pgq-18 | local | pgq-17 | workers wait on doorbells: pools, affinity, `next -wait`, agent-run/agent-cloud, `nodes` |
| pgq-19 | local | pgq-17 | loopd claims on doorbells, not every idle pass |
| pgq-20 | local | pgq-16,pgq-18,pgq-19 | LIVE check of dispatch: latency, broker down, lease expiry |
| pgq-21 | local | pgq-13 | move the remaining direct file readers (Python, bash, e2e) |
| pgq-22 | sonnet | pgq-16,pgq-21 | LIVE: stop the file writes (`dbonly`), freeze the folders |
| pgq-23 | local | pgq-6,pgq-11 | dashboard: ledger, job timeline, history, nodes (SQL on every panel) |
| pgq-24 | local | pgq-23 | stats page + `docs/jobs-database.md` with tested example queries |
| pgq-25 | local | pgq-12 | retire Kafka, kafka-exporter and kshadow (asks Nathan first) |
| pgq-26 | sonnet | pgq-3 | broker admin password out of the repo |
| pgq-27 | local | pgq-26,pgq-14 | nodes on the LAN: AMQPS 5671, per-node credentials, revoke |

**Milestones.**
- pgq-1…5: Postgres is up, backed up, and visible on `/settings`.
- pgq-12: every change since then is in the ledger.
- pgq-16: Postgres is the truth.
- pgq-20: RabbitMQ dispatches.
- pgq-22: the files are retired.
- pgq-27: a second machine can join.

pgq-1, 2, 3, 4 and 7 have no dependencies and can run in parallel.

Rules for every card:
- Read the spec of each service you touch first (`specs/`), and update
  it in the same PR.
- `go build ./... && go vet ./... && go test ./...` passes; `bash -n` on
  every script you touch; `docker compose config -q` after any compose
  edit.
- One PR per card, with `## Impact checked` (`jarvis-impact --base
  origin/main`).
- A card is not done until its check has run where the code runs.
  Deploy from main as the spec's Deploy section says.
- Never print or commit a password. Passwords go through the secrets
  store and stdin, never argv.
- Tests that need Postgres use `internal/jobdb/jobdbtest` (pgq-6). They
  skip when `JARVIS_TEST_PG_DSN` is unset; on the box, `scripts/test-pg`
  runs them.

---

### pgq-1 — no silent second store (driver: local)

Files: `internal/agentjob/store.go`, `internal/agentjob/datadir_test.go`,
`cmd/jarvis-jobs/main.go` (+ test), `cmd/jarvis-migrate/main.go`,
`specs/jarvis-jobs.md`.

- **`OpenExisting`.** Add `var ErrNoStore` and `func OpenExisting(dir
  string) (*Store, error)`.
  - When `<dir>/jobs` does not exist, it returns an error wrapping
    `ErrNoStore`: `no job store at <dir>/jobs — the job store belongs to
    the agent user: run "sudo -u agent jarvis-jobs …" or set
    JARVIS_DATA_DIR`.
  - It never creates the directory. `Open` is unchanged, because tests
    and the first install use it.
- **`jarvis-jobs` and `jarvis-migrate`** open with `OpenExisting` and
  exit 2 with that message. Only the new `jarvis-jobs init` calls `Open`.
- **Open the store lazily.** In `cmd/jarvis-jobs/main.go:121` the store
  is opened before dispatch. Open it only in subcommands that use it, so
  `fullauto`, `automode`, `keepgoing`, `message` and `running` keep
  working for any user.
- **Stray stores.** Find any stray stores already on the box: `sudo
  find /home /root -maxdepth 6 -path '*/.local/share/jarvis/jobs' -type
  d`, excluding `/home/agent`. For each one, list its job ids in the PR
  and in a `jarvis-discord notify`: they may be the six lost plan jobs.
  Do not delete or import them; Nathan decides.
- **Tests.**
  - `OpenExisting(t.TempDir())` returns `ErrNoStore` and creates nothing.
  - After `Open`, `OpenExisting` succeeds.
  - `jarvis-jobs list` with `JARVIS_DATA_DIR` pointing at an empty dir
    exits 2 and prints the message.
  - `jarvis-jobs fullauto` there does not fail on the store.
- **Spec.** Add a failure mode to `specs/jarvis-jobs.md` (2026-12-13,
  six plan jobs lost).

Check:
1. `go test ./internal/agentjob/ ./cmd/jarvis-jobs/`.
2. Deploy, then `sudo -u nathan jarvis-jobs list; echo $?` prints the
   message and `2`.
3. `ls -d ~nathan/.local/share/jarvis/jobs` shows no new folder.

### pgq-2 — Postgres service, CA, roles, `psql jarvis` (driver: local)

Files:
- `docker-compose.yml` (service `postgres`)
- `postgres/postgresql.conf`, `postgres/pg_hba.conf`
- `scripts/jarvis-ca`, `scripts/setup_postgres.sh`
- `specs/postgres.md` (new)

**Compose service `postgres`:**
- Image: the newest `postgres:18.<minor>` tag, pinned exactly, with the
  tag recorded in the spec. Check `docker image inspect` for `PGDATA`
  and `Volumes` before the first start: the 18 images keep data under
  `/var/lib/postgresql/18/docker`, so mount the parent.
- `container_name: jarvis-postgres`, `restart: unless-stopped`,
  `shm_size: 256mb`.
- `ports: ["111.1.2.27:5432:5432"]`: the LAN address only.
- Volumes:
  - `/var/lib/jarvis/postgres:/var/lib/postgresql`
  - `./postgres/postgresql.conf:/etc/postgresql/postgresql.conf:ro`
  - `./postgres/pg_hba.conf:/etc/postgresql/pg_hba.conf:ro`
  - `/var/lib/jarvis/postgres-tls:/etc/postgresql/tls:ro`
  - `/home/agent/.local/share/jarvis/secrets/postgres-superuser:/run/secrets/pg-superuser:ro`
- `environment: {POSTGRES_PASSWORD_FILE: /run/secrets/pg-superuser}`.
- `command: ["postgres", "-c", "config_file=/etc/postgresql/postgresql.conf",
  "-c", "hba_file=/etc/postgresql/pg_hba.conf"]`.
- `healthcheck: pg_isready -U postgres` every 10 s.

**`postgresql.conf`:**
```
listen_addresses = '*'
max_connections = 200
shared_buffers = 1GB
password_encryption = scram-sha-256
ssl = on
ssl_cert_file = '/etc/postgresql/tls/server.crt'
ssl_key_file = '/etc/postgresql/tls/server.key'
log_min_duration_statement = 500
timezone = 'UTC'
```

**`pg_hba.conf`:**
```
local   all     postgres                    peer
local   all     all                         scram-sha-256
hostssl jarvis  all  111.1.2.0/24           scram-sha-256
hostssl jarvis  all  172.16.0.0/12          scram-sha-256
host    all     all  0.0.0.0/0              reject
```
The `172.16.0.0/12` line is for the docker bridges: containers reach the
LAN address through docker's NAT.

**`scripts/jarvis-ca`** (bash, run as root, idempotent):
- `jarvis-ca init` makes `/var/lib/jarvis/tls/jarvis-ca.{key,crt}`
  (EC P-256, 10 years, `CN=Jarvis LAN CA`; key root 0600) unless they
  exist.
- `jarvis-ca issue <name> <SAN,...> <outdir> [owner]` writes
  `<outdir>/server.{key,crt}` (825 days) signed by the CA, key 0600,
  chowned to `owner`.
- It copies the CA cert (public) to `/etc/jarvis/jarvis-ca.crt` and to
  `/home/agent/.local/share/jarvis/tls/jarvis-ca.crt`, both 0644. The
  second path is the one containers see through the data-dir mount.

**`scripts/setup_postgres.sh`** (bash, `sudo`, idempotent, every step
skipped when already done):
1. `apt-get install -y postgresql-client` when `psql` is missing.
2. `jarvis-ca init`, then `jarvis-ca issue postgres
   IP:111.1.2.27,DNS:postgres,DNS:jarvis-postgres
   /var/lib/jarvis/postgres-tls 999:999`. 999 is the image's postgres
   uid: check it with `docker run --rm <image> id postgres`.
3. Make secrets as the agent user, each only when missing. Generate the
   value with `openssl rand -base64 33 | tr -d '/+=\n' | head -c 32` and
   pipe it into `jarvis-secrets add <name>`. The names:
   `postgres-superuser`, `postgres-owner`, `postgres-app`,
   `postgres-nathan`, `postgres-reader`.
4. `docker compose up -d postgres`, run from
   `/home/agent/deploy/ai-agent-build`. Wait until `docker exec
   jarvis-postgres pg_isready` succeeds.
5. Create the roles with SQL piped on **stdin** to `docker exec -i -u
   postgres jarvis-postgres psql -v ON_ERROR_STOP=1`. Passwords are
   quoted with `quote_literal` inside the SQL and never appear on argv.
   - LOGIN roles: `jarvis_owner`, `jarvis_app`, `nathan`,
     `jarvis_reader`.
   - NOLOGIN groups: `jarvis_read`, `jarvis_worker`.
   - `GRANT jarvis_read TO nathan, jarvis_reader`.
   - Each LOGIN role gets `ALTER ROLE … PASSWORD` from its secret.
6. Set up the database:
   - `CREATE DATABASE jarvis OWNER jarvis_owner` if missing.
   - `REVOKE ALL ON DATABASE jarvis FROM PUBLIC`.
   - `GRANT CONNECT ON DATABASE jarvis TO jarvis_app, jarvis_worker,
     jarvis_read`.
   - In `jarvis`: `ALTER SCHEMA public OWNER TO jarvis_owner; REVOKE
     CREATE ON SCHEMA public FROM PUBLIC`.
7. Write `.pgpass` files (0600, each owned by its user):
   - `~nathan/.pgpass`: `111.1.2.27:5432:jarvis:nathan:<pw>`.
   - `~agent/.pgpass`: one line each for `jarvis_app` and
     `jarvis_owner`.
8. `/etc/profile.d/jarvis-pg.sh` (0644): `export PGHOST=111.1.2.27
   PGPORT=5432 PGSSLMODE=verify-full
   PGSSLROOTCERT=/etc/jarvis/jarvis-ca.crt`. When pgq-3 has landed, take
   the values from `internal/infra` (`--profile-only` re-writes just this
   file).

**`specs/postgres.md`:**
- Front matter: group `plumbing`, kind `container`, `compose:
  [postgres]`, binaries `scripts/setup_postgres.sh` and
  `scripts/jarvis-ca`, ports `["5432 (LAN 111.1.2.27, TLS)"]`, health
  `tcp://postgres:5432`.
- All seven sections. Cover the roles, the secret names, the data path
  `/var/lib/jarvis/postgres` and the TLS paths.
- Failure modes: if the box's LAN IP changes, the port bind fails and
  the container restarts in a loop.
- The backup units are added by pgq-5.

Check:
1. `docker compose config -q`, `bash -n` on both scripts, `go test
   ./specs/`.
2. On the box, as nathan: `sudo -iu nathan psql jarvis -c 'select
   current_user'` prints `nathan`.
3. `sudo -iu nathan psql jarvis -c 'create table x(i int)'` fails with
   permission denied.
4. As agent: `psql -U jarvis_app jarvis -c 'select 1'`.
5. `openssl s_client -starttls postgres -connect 111.1.2.27:5432
   -CAfile /etc/jarvis/jarvis-ca.crt </dev/null | grep 'Verify return
   code: 0'`.
6. From a container: `docker exec jarvis-dashboard bash -c 'exec
   3<>/dev/tcp/111.1.2.27/5432 && echo ok'`.

### pgq-3 — infra endpoints in shared settings (driver: local)

Files:
- `internal/settings/settings.go` (+ test)
- `internal/infra/infra.go` (new, + test)
- `internal/dashboard` (settings template section, `/api/infra`, restart
  list)
- `scripts/jarvis-infra-restart`
- `specs/dashboard.md`

**Settings block.** Add `Infra Infra \`json:"infra"\`` to `Settings`:

```go
type Endpoint struct {
    Host           string `json:"host"`
    Port           int    `json:"port"`
    TLS            bool   `json:"tls"`
    Database       string `json:"database,omitempty"` // postgres
    VHost          string `json:"vhost,omitempty"`    // rabbitmq
    User           string `json:"user"`
    PasswordSecret string `json:"password_secret"`    // a secrets-store NAME
}
type Infra struct {
    Postgres Endpoint `json:"postgres"`
    RabbitMQ Endpoint `json:"rabbitmq"`
}
```

Defaults:
- Postgres: `{111.1.2.27, 5432, tls true, jarvis, jarvis_app,
  postgres-app}`.
- RabbitMQ: `{"" (unset), 5672, tls false, vhost "/", jarvis,
  rabbitmq-jarvis}`. An empty RabbitMQ host means "not set; callers keep
  `RABBITMQ_URL` or their own default" until pgq-27 fills it.

`Validate`: Postgres host is not empty, ports are 1..65535, and secret
names pass `secrets.ValidateName`.

**`internal/infra`:**
- `Load() (settings.Infra, error)` resolves in this order:
  1. `JARVIS_SETTINGS_FILE`
  2. `<DataDir>/settings.json`
  3. `JARVIS_SETTINGS_URL` + `/api/infra`. On success, cache the answer
     in `~/.cache/jarvis/infra.json`; when the fetch fails, use that
     cache.
  4. The defaults.
- `PostgresDSN() (string, error)`:
  - `JARVIS_PG_DSN` wins.
  - Otherwise build `postgres://<user>:<urlencoded pw>@<host>:<port>/<db>?application_name=<binary>`
    plus `&sslmode=verify-full&sslrootcert=<ca>` (TLS) or
    `&sslmode=disable`.
  - The password comes from the secrets store by name. Node-local env
    overrides: `JARVIS_PG_USER`, `JARVIS_PG_PASSWORD_SECRET`. The CA is
    `JARVIS_CA_FILE`, else `<DataDir>/tls/jarvis-ca.crt`.
- `RabbitURL() (string, error)`: `RABBITMQ_URL` wins; else, when the
  host is set, `amqp[s]://user:pw@host:port/vhost` (overrides
  `JARVIS_MQ_USER`, `JARVIS_MQ_PASSWORD_SECRET`); else `""`.
- `Redact(url)` replaces the password with `***`. Use it in every log
  line that names a DSN or URL.

**Dashboard.**
- An "Infrastructure" section on `/settings` with the twelve fields.
  Under it: "Takes effect after a restart of: …", built from the
  embedded specs: every spec with a `depends_on` entry `to: postgres`
  (resp. `rabbitmq`), with its compose services and units.
- `GET /api/infra` returns the `Infra` block. It is public on the LAN
  like `/health`; it holds secret names, never values.

**`scripts/jarvis-infra-restart postgres|rabbitmq [--yes]`:**
- It reads `specs/*.md` front matter with awk: specs whose `depends_on`
  has `- to: <name>`, then their `compose: [...]` and `units: [...]`. It
  prints the list.
- With `--yes`:
  - `docker compose -p ai-agent-build -f
    /home/agent/deploy/ai-agent-build/docker-compose.yml up -d
    --force-recreate <services>`.
  - `sudo systemctl restart <units>`, with two exceptions.
    `agent-run.service` goes through `agent-run-restart` (deferred, no
    round cut). `agent-cloud.service` restarts only when `jarvis-jobs
    list running` shows no cloud-lane job; otherwise it prints "restart
    agent-cloud after its rounds".
  - It prints "on every node: restart its runner". For postgres it also
    re-runs `setup_postgres.sh --profile-only`.

**Tests:**
- Defaults pass `Validate`; a bad port or bad secret name fails.
- `PostgresDSN` with a temp secrets dir, TLS on and off.
- `JARVIS_PG_DSN` wins.
- `/api/infra` JSON has no field holding a secret value.
- `Redact`.

Check:
1. `go test ./internal/settings/ ./internal/infra/ ./internal/dashboard/`.
2. `bash -n scripts/jarvis-infra-restart`; `scripts/jarvis-infra-restart
   postgres` prints its list without `--yes`.
3. After deploy: `curl -s http://111.1.2.27:8080/api/infra`, and the
   section shows on `/settings`.

### pgq-4 — NAS automount for backups (driver: local)

Files: `systemd/mnt-jarvis.mount`, `systemd/mnt-jarvis.automount`,
`scripts/install_nas_mount.sh`, `specs/nas.md`.

- **`mnt-jarvis.mount`:**
  - `What=//111.1.2.222/Jarviss`, `Where=/mnt/jarvis`, `Type=cifs`.
  - `Options=credentials=/etc/jarvis-nas.credentials,uid=1001,gid=1001,file_mode=0640,dir_mode=0750,vers=3.0,soft,nofail,_netdev`.
  - `TimeoutSec=30`.
- **`mnt-jarvis.automount`:** `Where=/mnt/jarvis`,
  `TimeoutIdleSec=600`, `WantedBy=multi-user.target`.
- The `soft`, timeout and automount settings are there because a hung
  network mount once stalled the box (`notes/ideas/cpu-load-audit.md`).
  A NAS that is off must fail fast, never hang.
- **`install_nas_mount.sh`:**
  1. `apt-get install -y cifs-utils` when missing.
  2. Copy both units to `/etc/systemd/system/`.
  3. `systemctl daemon-reload && systemctl enable --now
     mnt-jarvis.automount`.
  4. `mkdir -p /mnt/jarvis/backups/jarvis-db`.
- **`specs/nas.md`:** add `units: [mnt-jarvis.mount,
  mnt-jarvis.automount]`, the mount in Configuration, a Verify live
  section, and a failure mode ("NAS off: backup falls back to local").
  If the specs test rejects `units` on `kind: external`, make the
  automount a small spec of its own (`nas-mount`, kind `host-service`).

Check:
1. `go test ./specs/`, `bash -n scripts/install_nas_mount.sh`.
2. After install: `timeout 40 ls /mnt/jarvis >/dev/null && findmnt
   /mnt/jarvis` shows `cifs`.
3. As agent: `touch /mnt/jarvis/backups/.w && rm
   /mnt/jarvis/backups/.w`.

### pgq-5 — nightly pg_dump and the restore drill (driver: local)

Files:
- `scripts/jarvis-pg-backup`, `scripts/jarvis-pg-restore-drill`,
  `scripts/install_pg_backup.sh`
- `systemd/jarvis-pg-backup.service`, `systemd/jarvis-pg-backup.timer`
- `systemd/jarvis-pg-restore-drill.service`,
  `systemd/jarvis-pg-restore-drill.timer`
- `specs/postgres.md` (units, binaries, Data, Verify live)

**`jarvis-pg-backup`** (bash, `set -euo pipefail`, runs as agent, which
has docker access):
1. Pick the target:
   - `nas=/mnt/jarvis/backups/jarvis-db`, `local=/var/lib/jarvis/backups/jarvis-db`.
   - The target is `$nas` when `timeout 15 mkdir -p "$nas" && timeout 15
     test -w "$nas"` succeeds; otherwise `$local`.
2. Dump: `f=$target/jarvis-$(date -u +%Y%m%dT%H%MZ).dump`, then `docker
   exec -u postgres jarvis-postgres pg_dump -Fc jarvis > "$f.part"`.
3. Check: `docker exec -i -u postgres jarvis-postgres pg_restore -l <
   "$f.part" >/dev/null`, then `mv "$f.part" "$f"`.
4. When the target is the NAS, also `cp -n` any local dumps younger
   than 14 days to the NAS.
5. Prune: `find "$nas" "$local" -name 'jarvis-*.dump' -mtime +13 -delete`
   (each dir only when reachable).
6. Write `/var/lib/jarvis/backups/jarvis-db/last.json` with `{at,
   target, file, bytes, ok}`.
7. On any failure: `jarvis-discord notify "pg backup failed: <step>"`
   and exit 1.

**`jarvis-pg-restore-drill [dump]`:**
1. The default dump is the newest in the NAS or local dir.
2. `dropdb --if-exists jarvis_restore_drill; createdb
   jarvis_restore_drill`, then `pg_restore -d jarvis_restore_drill
   --no-owner --exit-on-error < dump`. Run all of it as `docker exec -i
   -u postgres`.
3. Compare the user-table names with live; they must be equal. Print
   each table's row count, drill vs live.
4. FAIL if the restore failed, the tables differ, or the drill `jobs`
   count is below 90 % of live.
5. `dropdb`. Print PASS/FAIL; send a Discord notify on FAIL; exit 0 on
   PASS, 1 on FAIL.

**Timers:**
- Backup: `OnCalendar=*-*-* 03:30`, `Persistent=true`.
- Drill: `OnCalendar=monthly`, `Persistent=true`.
- Both services: `User=agent`, `Type=oneshot`.

`install_pg_backup.sh` copies the units, runs daemon-reload, and enables
both timers.

Check:
1. `bash -n` on all three scripts, `go test ./specs/`.
2. On the box: run `jarvis-pg-backup` by hand; a dump appears in the NAS
   dir.
3. `jarvis-pg-restore-drill` prints PASS.
4. `systemctl list-timers | grep jarvis-pg` shows both timers.

### pgq-6 — `internal/jobdb`, migrations, schema (driver: local)

Files:
- `go.mod`/`go.sum` (`github.com/jackc/pgx/v5`)
- `internal/jobdb/db.go`, `migrate.go`, `migrations/0001_jobs.sql`
  (exactly the Schema section above), `jobdbtest/jobdbtest.go`, tests
- `cmd/jarvis-jobs/db.go` (new)
- `scripts/test-pg`
- `specs/jarvis-jobs.md` (add `depends_on: postgres`)

**`internal/jobdb`:**
- `Open(ctx, dsn) (*pgxpool.Pool, error)`.
- `Migrate(ctx, pool) error`:
  1. `CREATE TABLE IF NOT EXISTS schema_migrations(version int PRIMARY
     KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT
     now())`.
  2. `pg_advisory_lock(7710001)`.
  3. For each embedded `migrations/NNNN_*.sql` in order whose version is
     missing: run it in one transaction together with its
     `schema_migrations` insert.
  4. Unlock.
- `Version(ctx, pool) (int, error)`.
- `Require(ctx, pool, v)` returns a clear error ("schema N, need v: run
  jarvis-jobs db migrate"). Services call it at start and never migrate
  themselves.

**`jarvis-jobs db migrate`** connects as the owner: `PostgresDSN` with
the user replaced by `jarvis_owner` and the secret by `postgres-owner`.

**`jarvis-jobs db status`** prints: the server version, the schema
version, the row count per table, the `jobs_backend` mode, the number of
pending outbox rows, and the last 5 lines of `jobdb-errors.log`. Later
cards add lines.

**`jobdbtest.New(t)`:**
1. Skips unless `JARVIS_TEST_PG_DSN` is set.
2. Creates schema `t_<8 hex>` and returns a pool whose `search_path` is
   that schema.
3. Runs `Migrate` and drops the schema in `t.Cleanup`.

**`scripts/test-pg`:** creates database `jarvis_test` (owner
`jarvis_owner`) if missing, then runs
`JARVIS_TEST_PG_DSN=<owner DSN to jarvis_test> go test
./internal/jobdb/... ./internal/agentjob/... ./cmd/jarvis-jobs/... "$@"`.

**Tests:**
- A fresh schema migrates to version 1, and a second run is a no-op.
- UPDATE and DELETE on `job_events` raise an error.
- Generated columns, from a real job.json and state.json pair
  (testdata):
  - `status`, `priority` and `created_at` are filled.
  - A zero time (`0001-01-01T00:00:00Z`) and the string `"garbage"` give
    NULL.
- Rights: `has_table_privilege('jarvis_read','jobs','INSERT')` is false
  and `has_table_privilege('jarvis_app','job_events','UPDATE')` is
  false.

Check:
1. `go build ./... && go vet ./... && go test ./...` (the database tests
   skip).
2. On the box: `scripts/test-pg` passes.
3. `jarvis-jobs db migrate && jarvis-jobs db status` shows schema 1 on
   the live server. The live database is new and empty, so this does not
   touch the live store.

### pgq-7 — store seam 1: one write path with events (driver: local)

Files: `internal/agentjob/event.go` (new), `internal/agentjob/seam.go`
(new), `store.go`, `group.go`, `wait.go`, `errwait.go`, `nightly.go`,
plus tests.

**`event.go`.** Define `type Event struct { Kind string; Detail
map[string]any }` and the constants:
- `ingested`, `refreshed`, `edited`, `spec_changed`
- `claimed`, `started`, `yielded`, `waiting`, `result`, `woken`,
  `unparked`
- `finished`, `failed`, `skipped`, `requeued`
- `held`, `released`, `paused`, `stopped`, `restarted`
- `dep_blocked`, `dep_unblocked`, `nightly_enqueued`
- `backoff`, `backoff_cleared`, `checkpoint`, `recovered`
- `lease_expired`, `legacy_lease`, `stale_write`, `dispatched`
- `backfilled`, `purged`, `node_drained`

Two functions go with them:
- `DeriveKind(from, to string) string`, used when `Kind` is empty:
  - `ready` → `requeued`
  - `done` → `finished`
  - `failed` → `failed`
  - `skipped` → `skipped`
  - `running` → `started`
  - `waiting` → `waiting`
  - `parked` → `stopped`
  - `paused` → `paused`
  - no status change → no event
- `Actor()`: `JARVIS_WORKER_ID`, else `<binary>:<user>@<host>`.

**`seam.go`:**
- `func (s *Store) create(sp Spec, st State, ev Event) (bool, error)`.
- `func (s *Store) update(id string, ev Event, fn func(*Job) error)
  (Job, error)`. It:
  1. takes the per-job flock (`jobs/<id>/lock`);
  2. calls `Get`, then `fn`;
  3. writes job.json only when the marshalled Spec changed, and
     state.json only when the State changed;
  4. unlocks.
- `fn` may return `errNoChange` to write nothing.
- `fn` must not call any Store method that takes the same lock; add a
  comment saying so. In this card the events are carried but not stored.
- Make `writeJSON` use a unique temp name (`os.CreateTemp` in the same
  dir), so two writers never share `<file>.tmp`.

**Convert these mutators to `create`/`update`, each with its event:**
- `store.go`:
  - `Ingest` → `ingested`; `Refresh` → `refreshed`; `Edit` → `edited`.
  - `SetOrder`, `AddTag`, `SetDriver`, `SetWorkspace`, `SetRouting`,
    `SetPins` → `spec_changed`, detail `{field, from, to}`.
  - `recover` → `recovered`; `SweepDeps` → `dep_blocked` /
    `dep_unblocked`.
  - `Claim` keeps its logic inside `fn`; drop its own lock code, because
    `update` locks → `claimed`, detail `{worker, lane, round}`.
  - `SetStatus` → `update(Event{})` + `SweepDeps`.
  - `Hold`, `Release`, `Pause`, `Stop`, `Restart`.
- `wait.go`: `Yield`, `Wake`. `RecordResult` writes `results.json` and
  is moved by pgq-8.
- `errwait.go`: `ParkWaiting`, `Unpark`. `nightly.go`: `Enqueue`.
- `group.go`: `MarkBackoff`, `ClearBackoff`, `ClearBackoffs`.

**Grep rule.** Afterwards, `grep -n 'setState(\|writeJSON(filepath.Join(s.JobDir'
internal/agentjob/*.go` hits only `seam.go`, plus the files pgq-8
converts (`run.go`, `checkpoint.go`, `loopclaim.go`).

**Tests:**
- The existing suites pass unchanged.
- New: 2 goroutines × 100 `AddTag` calls with distinct tags on one job →
  all 200 tags present. This proves the lost-update race is gone.
- A `DeriveKind` table test.

Check: `go test ./internal/agentjob/ ./cmd/jarvis-jobs/`, plus the grep.

### pgq-8 — store seam 2: runner, loop, files, settings, outside readers (driver: local)

Files:
- `internal/agentjob/run.go`, `checkpoint.go`, `loopclaim.go`,
  `continuation.go`, `settings.go`, `group.go`, `order.go`,
  `localrunning.go`
- `cmd/jarvis-jobs/yield.go`, `cmd/jarvis-chat/fallback.go`,
  `cmd/resourced/window.go`
- tests; specs `jarvis-jobs`, `chat`, `resourced`

**Runner and loop writes:**
- `run.go`: the Runner's writes go through `update`.
  - Start → `started`, detail `{model, lane, worker, round}`.
  - `finish` → `finished` or `failed`, detail `{pr_url, summary ≤ 500
    chars, error ≤ 2000, exit}`. Keep finish's rule "keep a status the
    watcher already changed" inside `fn`.
- `checkpoint.go`: `Checkpoint` and `RecoverLoop` go through `update`.
  The event is `checkpoint` only when the status changes; with no event
  and no status change, nothing goes to the ledger.
- `loopclaim.go`: `ClaimLoop` goes through `update` → `claimed`, detail
  `{worker: "box/loop/1"}`.

**Coordination files.** `var dbFiles = []string{"continuation.md",
"continuation.json", "results.json", "wake.json"}`. Every read and write
of these names goes through `s.WriteFile` and `s.ReadFile`:
- `continuation.go`: `WriteContinuation` and its readers.
- `run.go`: `recordSessionID` keeps its lock, then calls `WriteFile`.
- `wait.go`: `RecordResult`, `Wake`, `ReadWake`.
- `cmd/jarvis-jobs/yield.go:117` (continuation.md).

`WriteFile` becomes atomic: a unique temp file, then rename.

**Store settings** go through one seam: `s.getSetting(name)`,
`s.putSetting(name, value)`, and `s.updateSetting(name, fn)` (under the
flock `settings/.lock`). Use it for `cloud_workers` (settings.go),
`served.json` (`markServed`'s read-modify-write), `per_epic_parallel`
(group.go) and `band_order.json` (order.go). The on-disk layout stays the
same.

**Outside readers:**
- `cmd/jarvis-chat/fallback.go:86-105` calls `Store.List()` instead of
  globbing `jobs/*/state.json`.
- `cmd/resourced/window.go:340` calls a new `Store.ReadySince(id)
  (time.Time, error)`. In files mode it returns the state.json mtime, as
  today.

**Tests:**
- The existing suites pass.
- A continuation round-trips through WriteFile/ReadFile.
- 50 concurrent `markServed` calls on distinct groups → all 50 present.

Check: `go test ./...`. `grep -rn '"continuation.md"\|"results.json"\|"wake.json"\|"continuation.json"'
--include=*.go . | grep -v _test` shows only `dbFiles` and callers of
`WriteFile`/`ReadFile`.

### pgq-9 — Postgres write path and `dual` mode (driver: local)

Files:
- `internal/jobdb/jobs.go`, `events.go`, `outbox.go`, `files.go`,
  `settings.go`
- `internal/agentjob/backend.go`, `dbwrite.go`, `pool.go`
- `cmd/jarvis-jobs/db.go`
- tests
- specs: `jarvis-jobs`, plus every store user's spec gets `depends_on:
  postgres` with why "job store (dual/db mode)": dashboard, chat, ha,
  worker, switchboard, loopd, plane-sync, review-sweep, sched-audit,
  task-runner, resourced, agent-run. This list is what
  `jarvis-infra-restart postgres` restarts.

**`internal/jobdb`** (row level; it must not import agentjob):
- `JobRow{ID, Spec, State []byte, Pool, Grp, Affinity string}`.
- `UpsertJob(ctx, tx, JobRow)`: `INSERT … ON CONFLICT (id) DO UPDATE
  SET spec, state, pool, grp, affinity, version = jobs.version + 1,
  updated_at = now()`.
- `InsertJobIfMissing(ctx, tx, JobRow) (bool, error)`: `ON CONFLICT DO
  NOTHING`.
- `AppendEvent(ctx, tx, EventRow)`, `AddOutbox(ctx, tx, jobID, key,
  reason)`, `PutFile`/`GetFile`, `PutSetting`/`GetSetting`.

**`internal/agentjob/pool.go`:**
- `PoolFor(Spec) string`, following the table in Design §3.
- `AffinityFor(Spec, def string) string`: tag `node:<n>` → `n`; tag
  `anywhere` → `any`; else `def`.
- `def` is the store setting `default_affinity`, default `box`.

**`backend.go` — the mode.**
- `<dir>/settings/jobs_backend.json`, e.g. `{"mode":"dual"}`;
  `JARVIS_JOBS_BACKEND` overrides it; the default is `files`.
- For any other mode, the Store connects lazily on its first write via
  `infra.PostgresDSN()` and calls `jobdb.Require(…, 1)`.

**Dual write.** In `create`/`update`, after the file write and still
under the job flock, open one DB transaction that does three things:
1. Upsert the row.
2. Append the event, if there is one: actor `Actor()`, detail capped at
   8 KB.
3. Add outbox rows by the rules in Design §2:
   1. → `ready` from another status.
   2. `not_before` cleared on a ready job.
   3. → `done`: `SELECT id FROM jobs WHERE status='ready' AND
      spec->'depends_on' ? $id`.
   4. Leaving claimed/running/paused: `SELECT DISTINCT pool, affinity
      FROM jobs WHERE status='ready' AND grp=$grp`.

   The routing key is `<pool>.<affinity>`.

`WriteFile` of a `dbFiles` name also calls `PutFile`, and the settings
seam also calls `PutSetting`. Any DB error appends
`<RFC3339>\t<id>\t<op>\t<error>` to `<dir>/jobdb-errors.log` and is
never returned to the caller.

**`jarvis-jobs db mode [files|dual]`** prints the mode, or sets it and
prints "now run: scripts/jarvis-infra-restart postgres". `db` and
`dbonly` answer "not available before pgq-13/pgq-22".

**Tests** (against the test DB):
- In dual mode, ingest → claim → finish leaves a DB row byte-equal to the
  file documents, and events `ingested, claimed, started, finished` in
  order.
- An ingested ready job → one outbox row `brain.box`.
- A job turning done → one outbox row for its dependent.
- With a bad DSN, the file write still succeeds and one line is added to
  the error log.

Check: `go test ./...`; `scripts/test-pg`.

### pgq-10 — backfill, verify, export (driver: local)

Files: `internal/agentjob/backfill.go` (+ test, fixtures under
`internal/agentjob/testdata/backfill/`), `cmd/jarvis-jobs/db.go`.

**`db backfill [-dry-run]`:**
1. For each `jobs/<id>/` that has a job.json: `Get` (which normalizes
   `owner`), then `InsertJobIfMissing`. It never overwrites a row: a
   dual write is always newer.
2. When the row was inserted, also write:
   - synthetic events (actor `backfill`, detail `{"synthetic":true}`)
     taken from the timestamps the job has: `ingested`@created_at,
     `claimed`@claimed_at, `started`@started_at, and
     `finished|failed|skipped`@finished_at;
   - one `backfilled`@now;
   - the job's `dbFiles` into `job_files`.
3. Every `settings/*.json` and `band_order.json` goes into
   `store_settings` when missing.
4. `jobs.jsonl` goes into `job_runs`, with source `history` and `ON
   CONFLICT (job_id, started_at) DO NOTHING`. Pairing: a `running`
   record opens a run; the next record with the same id and a terminal
   status closes it; a run left unpaired gets outcome `unknown`.
5. Print the counts: jobs inserted/existing/bad, runs inserted/existing.

**`db verify [-fix] [-limit N]`:**
- For every job dir and every row, normalize both sides (unmarshal into
  Spec/State, marshal again) and compare.
- Print `missing|differs|extra <id> <fields>`; exit 1 if anything
  differs.
- `-fix`: in `dual` mode, upsert from the files; in `db`, rewrite the
  files from the DB.

**`db export [-dir D]`:** writes job.json, state.json and the `dbFiles`
from every row into the store, or into D. This is the rollback path out
of `dbonly`.

**Tests:**
- Backfilling a fixture copy twice: the second run inserts 0, and
  verify exits 0.
- Change one field in a fixture's state.json: verify exits 1 and names
  the field.
- A `jobs.jsonl` fixture with two rounds for one id gives two runs.

Check:
1. `go test ./...`; `scripts/test-pg`.
2. Dry run against a JSON-only copy of the live store:
   `rsync -a --include='*/' --include='job.json' --include='state.json'
   --include='*.json' --exclude='*' ~/.local/share/jarvis/jobs/
   /tmp/jdb-copy/jobs/`, then
   `JARVIS_DATA_DIR=/tmp/jdb-copy JARVIS_JOBS_BACKEND=dual
   JARVIS_PG_DSN=<jarvis_test DSN> jarvis-jobs db backfill`.
3. The inserted count equals `ls /tmp/jdb-copy/jobs | wc -l` minus the
   folders without a job.json.

### pgq-11 — runs ledger: History writes `job_runs` (driver: local)

Files: `internal/queue/history.go` (+ test), `internal/jobdb/runs.go`,
`internal/agentjob/run.go` (`runnerFor`), `cmd/worker/main.go`, specs
`jarvis-jobs`, `worker`.

- **The sink.** Add `type RunSink interface { Start(JobRecord);
  Finish(JobRecord) }` and `History.SetRunSink`. `Start`, `Complete`,
  `Fail` and `Denied` call the sink after the jsonl write. Sink errors
  are logged and never returned.
- **`jobdb.NewRunSink(pool)`.**
  - `Start` inserts a `job_runs` row with `attempt` = 1 + the existing
    count for the job. `worker` and `node` come from `JARVIS_WORKER_ID`
    and `JARVIS_NODE` (default `box`); `pool` from the record's queue or
    driver; `source` is `round` for agent rounds, `text` for the
    worker's text jobs.
  - `Finish` updates the row by `(job_id, started_at)`: finished_at,
    outcome (the record's status word), duration_ms, tokens, costs, kwh,
    and error (≤ 2000 chars).
- Wire the sink wherever a History is made and the store's mode is not
  `files`.

Check: `go test ./internal/queue/ ./internal/jobdb/`. With the test DB,
`Start` then `Complete` gives one row with a duration and the cost.

### pgq-12 — LIVE: dual write on (driver: sonnet — it migrates the live store)

Preconditions: pgq-5, pgq-6, pgq-9, pgq-10 and pgq-11 are merged. The
backup timer has produced at least one dump. `jarvis-jobs db status`
shows schema 1.

1. **Deploy from up-to-date `origin/main`.** Build and install every
   host binary that opens the store: `jarvis-deploy-apply`, or each
   spec's Deploy line (jarvis-jobs, task-runner, resourced,
   jarvis-photo, jarvis-mq, jarvis-reply, superagent, loopctl,
   jarvis-improve, jarvis-migrate). Rebuild the store-user containers:
   `docker compose build <svc> && docker compose up -d <svc>` for
   dashboard, chat, ha, worker, switchboard, loopd, plane-sync,
   review-sweep, sched-audit.
2. `jarvis-jobs db mode dual`, then `scripts/jarvis-infra-restart
   postgres --yes`. agent-run restarts deferred, after its round.
3. `jarvis-jobs db backfill`. The inserted count must equal the number
   of job folders with a job.json.
4. `jarvis-jobs db verify` exits 0. If not, run `db verify -fix`,
   re-verify, and write the cause in the PR.
5. Yield 24 h (`jarvis-jobs yield $JARVIS_JOB_ID --wait-until 24h …`).
   On wake:
   - `db verify` exits 0;
   - `jobdb-errors.log` has no lines since step 2;
   - `psql jarvis -c "select event, count(*) from job_events where at >
     now() - interval '24 hours' group by 1"` shows real traffic.

**Rollback:** `jarvis-jobs db mode files` plus the same restarts. The
files never stopped being the truth, so no data moves. The database is
left as it is.

Report in the PR: counts, verify output, and the 24 h event counts.

### pgq-13 — Postgres read path and the file mirror (driver: local)

Files: `internal/agentjob/dbbackend.go`, `store.go`, `waiting.go`,
`children`, `settings.go`, `mirror.go` (new); `cmd/jarvis-jobs/main.go`
(`version`, `show -json`, `list -json`); tests; spec `jarvis-jobs`.

**Reads in `db`/`dbonly`:**
- `Get`, `List`, `Children`, `OpenChildren` and `StalledWaiting` read
  Postgres. `List` keeps its Go sort.
- A new `listLite()` selects `spec - 'instructions'`. Use it in
  `recover`, `SweepDeps`, `readyCandidates`, `groupOrder`, `PhotoReady`
  and `StalledWaiting`; the full documents are ~4 MB per list.
- `ReadFile` of a `dbFiles` name reads `job_files`; settings read
  `store_settings`.

**Writes in `db`:** one transaction does `SELECT spec, state, version
FROM jobs WHERE id=$1 FOR UPDATE`, then `fn`, the UPDATE, the event and
the outbox rows. After commit, `mirrorJob(id)` runs:
1. take the job flock;
2. re-select the row;
3. write job.json, state.json and the `dbFiles`.

A mirror error goes to `jobdb-errors.log`. `dbonly` does not mirror.
`Ingest` still creates `jobs/<id>/` in every mode, because blobs live
there.

**Claims in `db` mode, until pgq-14:** the same transaction shape, with
today's PID rule.

**CLI additions:**
- `jarvis-jobs version` prints `vcs.revision` and `vcs.time` from
  `debug.ReadBuildInfo`.
- `show -json <id>` prints the Job as JSON.
- `list -json [status]` prints one Job per line.
- `db mode db` is now allowed.

**Tests:** run the whole `internal/agentjob` and `cmd/jarvis-jobs`
suites with `JARVIS_JOBS_BACKEND=db` against the test DB. In test
binaries, a db-mode `Open` creates a fresh schema per store dir through
`jobdbtest`. Tests that read state.json directly keep working through
the mirror.

Check: `go test ./...` (files mode) and `JARVIS_JOBS_BACKEND=db
scripts/test-pg` (db mode) are both green.

### pgq-14 — claims, job leases, reaper, fencing (driver: local)

Files: `internal/agentjob/lease.go` (new), `dbbackend.go`, `store.go`
(`Recover`, `Claim`), `loopclaim.go`, `localrunning.go`, `run.go`,
`run_linux.go` (new); `cmd/jarvis-jobs/main.go` (`mark-running`,
`drain-node`, `db claim-as`); tests; specs `jarvis-jobs`, `loopd`,
`agent-run`.

All of this applies in `db`/`dbonly`; `files` and `dual` keep today's
rules.

- **Lease settings.**
  - `job_lease_seconds` (store setting, default 180, range 60..1800).
    The heartbeat interval is TTL/6.
  - `WorkerID()` is `JARVIS_WORKER_ID`, else
    `<JARVIS_NODE|box>/<binary>/<pid>`.
  - The Runner sets `JARVIS_WORKER_ID` for itself (`box/local/1`,
    `box/cloud/<n>`) and passes it into the round's env.
- **`Claim` / `ClaimLoop`.** One transaction:
  1. `SELECT pg_advisory_xact_lock(7710002)`, then `SELECT … FOR
     UPDATE`.
  2. Ready check.
  3. Re-count the group's in-flight jobs. At `per_epic_parallel`,
     return `ErrGroupAtCap`, and the caller re-picks.
  4. `UPDATE … lease_owner=$w, lease_until=now()+ttl`.
  5. Event `claimed` with `{worker, via}`, then the served clock.
- **Lease keeper.** One goroutine per Store, started at its first claim.
  Every heartbeat:
  1. `UPDATE jobs SET lease_until = now() + $ttl WHERE id = ANY($ids)
     AND lease_owner = $me AND status IN ('claimed','running','paused')
     RETURNING id`.
  2. Upsert this worker's `workers` row: last_seen, job_id, info
     `{version, pid}`.
  3. For each id not returned, re-read the job. If `lease_owner` is
     another worker, or the status is `ready`, call `s.OnLeaseLost(id)`.
     Otherwise (yielded, finished, stopped) drop it silently.
- **`Recover` / `RecoverLoopClaims`.** Reap with `SELECT id FROM jobs
  WHERE status IN ('claimed','running','paused') AND lease_owner IS NOT
  NULL AND lease_until < now() AND now() - pg_postmaster_start_time() >
  make_interval(secs => $ttl)`. Each id goes through `update` with
  `lease_expired`, detail `{owner, lease_until}` → `State{Status:
  Ready}`. No PID or `loop.lock` checks. Claims with a NULL lease (from
  before the switch) are left alone.
- **Fencing.** In `update`, when this Store's keeper holds the id and
  the row's `lease_owner` is someone else: return `ErrLeaseLost` and
  write `stale_write` in its own transaction, detail = the attempted
  status and summary.
- **`mark-running`** sets lease_owner `standin:<user>` and lease_until
  now()+6 h, with no keeper.
- **`LocalRunning`:** local-driver jobs claimed or running with
  `lease_until > now()`. This also fixes the container-PID blind spot.
- **`drain-node <node>`** requeues every job whose `lease_owner LIKE
  '<node>/%'` (`node_drained`) and prints them.
- **`db claim-as <worker> <id>`** claims with no keeper. It is the test
  tool for pgq-20.
- **Runner.** `OnLeaseLost` kills the round the way the stop signal
  does, and leaves the status alone. The driver child gets
  `SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}` in
  `run_linux.go`; on darwin it is a no-op, which the M1 plan handles.
  Keep any fields `SysProcAttr` already has.

Tests (test DB; tests set a 1 s TTL and turn off the postmaster grace
through a package var):
- 2 goroutines × 50 claims on one id: exactly one wins each time.
- 10 ready jobs in one group with cap 2 and 4 concurrent claimers: never
  more than 2 in flight.
- An expired lease gives `ready`, a `lease_expired` event and an outbox
  row.
- A stale finish is refused with `stale_write`.
- The keeper extends `lease_until`.
- A renewal miss with another owner calls `OnLeaseLost`; with status
  `waiting` it does not.

Check: `go test ./...`; `JARVIS_JOBS_BACKEND=db scripts/test-pg`.

### pgq-15 — Postgres outages: retry, spool, replay (driver: local)

Files: `internal/agentjob/spool.go` (new), `run.go`,
`cmd/jarvis-jobs/main.go`, `db.go`, tests, `specs/jarvis-jobs.md`
(Failure modes).

- **What counts as a connection error.** `pgconn.SafeToRetry(err)`, a
  `net.Error`, SQLSTATE class `08`, or `57P01`. Every other error is a
  logic error and is never retried.
- **`Runner.finish`.** On a connection error, retry the final write
  every 10 s for up to 15 min. Then write
  `~/.local/state/jarvis/jobdb-spool/<id>-<unix>.json` (0600) with `{id,
  worker, state, event, at}` and exit 1.
- **`jarvis-jobs db replay`** applies each spool file through `update`,
  fenced as usual. On `ErrLeaseLost` it writes `stale_write` with the
  spooled summary, so nothing is silently lost. The file is deleted once
  applied or recorded. `next` runs the replay first whenever the spool
  dir is not empty (best effort; errors go to stderr).
- **Loud errors.** Any other subcommand that hits a connection error
  prints `jobdb: cannot reach postgres at <host:port>: <err>` and exits
  1, never an empty list.
- `db status` shows the spool count.

Tests: a failing fake connection writes the spool file; replay applies
it; replay after the lease moved records `stale_write`.

Check:
1. `go test ./...`.
2. `JARVIS_JOBS_BACKEND=db
   JARVIS_PG_DSN='postgres://x:y@127.0.0.1:1/x?sslmode=disable'
   jarvis-jobs list; echo $?` prints the message and `1`.

### pgq-16 — LIVE: Postgres becomes the truth (driver: sonnet — it migrates the live store)

Preconditions: pgq-12 is done and clean, and pgq-13, pgq-14 and pgq-15
are merged.

1. **Preflight.**
   - `db verify` exits 0, and so does the last `jarvis-pg-restore-drill`.
   - Every store user runs a build that contains pgq-15: `jarvis-jobs
     version` = origin/main; containers were created after the merge
     (`docker inspect -f '{{.Created}}'`); host units were restarted
     after install.
2. **Switch.** `jarvis-jobs db mode db`. In the same command, every job
   that is claimed, running or paused with a NULL lease gets
   `lease_owner = 'legacy:<pid>'` and `lease_until = now() + 12 h`
   (event `legacy_lease`). Rounds started under dual mode carry on, and
   their final write lands in Postgres.
3. **Restart.** `scripts/jarvis-infra-restart postgres --yes`.
4. **Watch for 24 h:**
   - `jarvis-jobs db status`: no spool, no new error-log lines.
   - A local round and a cloud round each go claimed → running →
     done/waiting in `job_events`, with a worker id as actor.
   - `select count(*) from job_events where event = 'lease_expired' and
     at > <switch time>` is 0, or every one is explained.
   - The dashboard queue page matches `jarvis-jobs list`.
   - The `db verify` mirror check is clean.

**Rollback:** `jarvis-jobs db verify -fix` (rewrites the files from
Postgres), then `jarvis-jobs db mode dual` and the same restart.

Report in the PR: the preflight output, the switch time, and the 24 h
numbers.

### pgq-17 — `jobsd`: relay, reaper, timer, mirror (driver: local)

Files:
- `cmd/jobsd/main.go` (+ test), `internal/jobdb/relay.go`
- `internal/queue/dispatch.go` (new): `DispatchExchange = "dispatch"`;
  `DispatchArgs` = `{x-max-length: 100, x-overflow: drop-head,
  x-message-ttl: 3600000}`; `DeclareDispatch(ch, key)` (exchange + queue
  `dispatch.<key>` + bind); `PublishDoorbell(ch, key, Doorbell)` with
  confirms and `mandatory`
- `docker-compose.yml` (service `jobsd`)
- `specs/jobsd.md` (new), `specs/rabbitmq.md`, `specs/prometheus.md`
  and the prometheus scrape config
- `docs/event-driven.md`: a Queues table row, plus the note that
  doorbells are exempt from invariant 9

**Loops:**
1. **Relay.** Runs on `LISTEN job_outbox` plus a 2 s tick. One
   transaction:
   1. select pending rows, `FOR UPDATE SKIP LOCKED LIMIT 100`;
   2. for each, declare its queue once per process, then publish
      Doorbell `{job_id, pool, affinity, reason, outbox_id, at}` with
      message id `jobq-<outbox_id>`;
   3. on confirm, set `published_at` and add event `dispatched`
      `{routing_key, outbox_id, reason}`;
   4. commit.

   A publish error rolls back and retries next tick, so rows stay
   pending.
2. **Reaper.** Every 15 s, `store.Recover()` when the mode is
   `db`/`dbonly`.
3. **Back-off timer.** Every 15 s, ready jobs whose `not_before` is in
   `(last tick, now]` get outbox rows with reason `backoff_over`.
4. **Mirror pass.** In `db` mode, every 2 s: `mirrorJob` for each job
   whose `updated_at` or a `job_files.updated_at` is past the cursor.
   This covers writes made by other nodes.
5. **Housekeeping.** Hourly: delete published outbox rows older than 7
   days and `workers` rows not seen for 7 days.

**Metrics** on `:9113` (check the port is free in compose):
`jobsd_outbox_pending`, `jobsd_outbox_oldest_seconds`,
`jobsd_doorbells_total{pool}`, `jobsd_leases_expired_total`,
`jobsd_mirror_errors_total`. Plus `/healthz`.

**Compose service `jobsd`:**
- built from `docker/jarvis-go/Dockerfile` with `BIN: cmd/jobsd`;
- user 1001, `HOME: /home/agent`;
- the data dir mounted like the other store users;
- `RABBITMQ_URL` as the other services have it, until pgq-26;
- `restart: unless-stopped`.

**`specs/jobsd.md`:** group `plumbing`, kind `container`, `depends_on`
postgres ("outbox, leases, mirror") and rabbitmq ("dispatch doorbells"),
health `http://jobsd:9113/healthz`.

**Tests**, with the test DB and a fake publisher:
- rows are published in id order and marked;
- a publish failure leaves them pending;
- `dispatched` events are written;
- the timer adds exactly one row per passed `not_before`.

Check:
1. `go test ./...`.
2. After deploy: `docker exec jarvis-dashboard curl -s
   http://jobsd:9113/metrics | grep jobsd_outbox_pending`.
3. `jarvis-jobs requeue <a parked throwaway job>`. Within 2 s,
   `psql jarvis -c "select * from job_events where event='dispatched'
   order by seq desc limit 1"` shows it, and `docker exec
   jarvis-rabbitmq rabbitmqctl list_queues name messages | grep
   dispatch` shows the queue.

### pgq-18 — workers wait on doorbells (driver: local)

Files: `cmd/jarvis-jobs/main.go`, `lanes.go`, `wait.go` (new);
`internal/queue/dispatch.go` (`WaitDoorbell`);
`internal/agentjob/workers.go` (new); `scripts/agent-run`,
`scripts/agent-cloud`; tests; specs `jarvis-jobs`, `agent-run` (and
agent-cloud's spec); `docs/agent-lanes.md`.

- **Lanes and pools.**

  | lane | pools |
  |---|---|
  | `""` | brain, igpu, cloud |
  | `local` | brain, igpu |
  | `cloud` | cloud |

  - `next -pool p1,p2` overrides the lane, for nodes and tests.
  - Without `-pool`, `next` never offers a job whose pool is outside its
    lane's set. A test pool (driver `pgqtest`) is therefore never picked
    by agent-run.
- **`next -wait D`.**
  1. Drain first: pick as today, and print and exit 0 if there is a job.
  2. Otherwise, on one AMQP channel with prefetch 1, consume from
     `dispatch.<pool>.any` and `dispatch.<pool>.<node>` for every pool.
  3. On the first delivery: ack at once, cancel all consumers, and pick
     again.
  4. Repeat until D has passed, then exit 1.
  - If the broker is unavailable, print `dispatch: broker unavailable
    (<redacted err>), polling every 30s` to stderr once, and pick every
    `min(30s, remaining)`.
  - The broker URL is `infra.RabbitURL()`, else the
    `internal/queue` default.
- **Workers rows.** Every `next` upserts its `workers` row. The worker
  id is `JARVIS_WORKER_ID`, else `box/<lane|all>/<n>` (`n` from
  `-worker`, default 1). Idle workers show too.
- **`jarvis-jobs nodes`** prints worker, node, pool, job, last-seen age
  and version.
- **`db default-affinity box|any`** sets the store setting and
  recomputes `affinity` for ready jobs.
- **agent-run.** Read `fullauto` before `next`. In full auto, call `next
  "${lane_args[@]}" -wait 60s` and drop the `sleep 60`. The supervised
  path does not change. Install atomically (temp file + `mv`) and
  restart with `agent-run-restart`.
- **agent-cloud.** `next -lane cloud -wait "${AGENT_CLOUD_POLL:-30}s"`
  and `idle "no ready cloud job" 1`. Restart only when no cloud round
  runs.

Tests (fake doorbell source):
- `-wait` returns within 1 s of a job and its doorbell appearing;
- with the broker down, it polls;
- the lane/pool table;
- an unknown pool is never offered by plain `next`.

Check: `go test ./...`; `bash -n scripts/agent-run scripts/agent-cloud`.

### pgq-19 — loopd claims on doorbells (driver: local)

Files: `runtime/loop/claim.go`, `cmd/loopd/main.go`,
`config/runtime.yaml` (`loop_claim_poll: 30s`), tests, `specs/loopd.md`.

- **Measure first.** Count how often `ClaimNext` runs today: a counter
  `loopd_claim_attempts_total`, or a log count over 10 minutes. Put the
  number in the PR.
- **Doorbells.** loopd consumes `dispatch.loop.any` and
  `dispatch.loop.box` in a goroutine. A doorbell sets `claimWanted`
  (atomic) and wakes the scheduler.
- **When to claim.** `ClaimNext` runs only when `claimWanted` is set,
  `loop_claim_poll` has passed since the last attempt, or one of
  loopd's tasks ended.
- In db mode, loop claims carry leases (pgq-14). `loop.lock` then only
  gates `runtime.hold`.

Tests: with no doorbell, at most 2 attempts a minute; a doorbell leads
to a claim within 1 s.

Check:
1. `go test ./runtime/... ./cmd/loopd/`.
2. After deploy: `docker logs jarvis-loopd 2>&1 | grep 'dispatch:
   consuming dispatch.loop'`.
3. The attempt rate in the PR, before and after.

### pgq-20 — LIVE check of dispatch (driver: local)

Uses the test pool `pgqtest`. No round runs and no paid model is
called.

1. **Doorbell latency.**
   1. In one shell: `time jarvis-jobs next -pool pgqtest -wait 120s`.
   2. In another: `jarvis-jobs add -id pgq-live-1 -driver pgqtest -tags
      e2e -title "JDB dispatch check" -instructions "test only"`.
   3. The first shell prints `pgq-live-1` within 2 s.
   4. `psql jarvis -c "select seq, at, event, actor from job_events
      where job_id='pgq-live-1' order by seq"` shows `ingested`, then
      `dispatched`.
2. **Lease expiry.**
   1. `jarvis-jobs db claim-as box/pgqtest/1 pgq-live-1`.
   2. After 4 min the job is ready, with `lease_expired` then
      `dispatched` in the ledger.
3. **Broker down.**
   1. Start `RABBITMQ_URL=amqp://jarvis:wrong@127.0.0.1:5672/
      jarvis-jobs next -pool pgqtest -wait 60s` (the job claimed first
      with `claim-as`).
   2. After 5 s, `jarvis-jobs requeue pgq-live-1`.
   3. It prints within ~35 s, and stderr shows the polling line.
4. **Real traffic.** Over a day of real traffic, measure ready→claimed
   when a worker was idle, with the query below. The median should be
   under 5 s for cloud jobs.
   ```sql
   SELECT e.job_id, c.at - e.at AS ready_to_claim FROM job_events e
   JOIN LATERAL (SELECT at FROM job_events c WHERE c.job_id = e.job_id
     AND c.event = 'claimed' AND c.seq > e.seq ORDER BY c.seq LIMIT 1) c ON true
   WHERE e.to_status = 'ready' AND e.at > now() - interval '1 day';
   ```
5. **Clean up and record.** `jarvis-jobs skip pgq-live-1`. Record the
   numbers in `docs/agent-lanes.md`.

### pgq-21 — move the remaining direct file readers (driver: local)

Files:
- `scripts/jobsdb.py` (new)
- `scripts/memory_service.py`, `voice_service.py`, `improve_topup.py`,
  `think_topup.py`, `think_digest.py`
- `scripts/jarvis-worktree-prune`, `engine_cutover`, `engine_ctx_bump`,
  `bench_runtime.sh`, `e2e-cap-echo.sh`, `e2e-event-flow.sh`
- the memory and voice images (add `psycopg[binary]`)
- `cmd/jarvis-jobs` (`purge`)
- specs `memory`, `memory-reindex`, `voice`, and whichever specs claim
  the touched scripts

**`scripts/jobsdb.py`** provides `list_jobs()` and `get_job(id)`, each
returning dicts shaped like `jarvis-jobs show -json`. It reads the mode
from `settings/jobs_backend.json`:
- `files`: read the files, as the scripts do today;
- otherwise, when `jarvis-jobs` is on PATH (host scripts): `jarvis-jobs
  list -json`;
- otherwise (containers): psycopg as `jarvis_reader`, with the password
  from the mounted secrets store and the CA from
  `<dataDir>/tls/jarvis-ca.crt`.

**Callers:**
- Each Python reader replaces its folder walk with `jobsdb.list_jobs()`.
- voice's "worker busy" check becomes "any job with status running".
- The bash scripts use `jarvis-jobs show -json <id> | jq -r .status`
  instead of reading state.json.
- The e2e scripts replace `rm -rf <job dir>` with `jarvis-jobs purge
  <id>`.

**`purge <id>`** removes only jobs tagged `e2e`, unless given `-force`.
It deletes the row, its `job_files` and its folder, and adds a `purged`
event; the ledger keeps the history.

Check:
1. `python3 -m py_compile` on each Python file, `bash -n` on each
   script, `go test ./...`.
2. `grep -rn "state.json\|job.json" scripts/ | grep -v jobsdb.py` shows
   only comments.
3. After deploy: `curl -s localhost:8101/stats` shows the same number of
   job docs after a reindex.
4. `scripts/e2e-cap-echo.sh` passes.

### pgq-22 — LIVE: stop the file writes (driver: sonnet — it migrates the live store)

Preconditions:
- pgq-16 has run 7 days in `db` mode with no mirror errors.
- pgq-21 is deployed (the memory and voice images are rebuilt).
- `db verify` is clean.

1. **Backup.** `tar -C ~/.local/share/jarvis -czf
   /var/lib/jarvis/backups/jobs-json-$(date +%F).tgz --wildcards
   'jobs/*/job.json' 'jobs/*/state.json'`, and copy it to the NAS.
2. **Freeze.** `jarvis-jobs db mode dbonly`. It renames every job.json
   and state.json to `*.frozen` with mode 0444. A stale reader now fails
   loudly instead of reading old data. The folders stay, because
   transcripts and outputs keep being written there.
3. **Restart.** `scripts/jarvis-infra-restart postgres --yes`.
4. **Watch for 24 h.** `find ~/.local/share/jarvis/jobs -name
   state.json -newer <marker>` should find nothing. If a file appears,
   find its writer (`inotifywait`) and fix it.

**Rollback:** `jarvis-jobs db export` (rewrites every job.json and
state.json from Postgres), then `jarvis-jobs db mode db` and the
restart.

### pgq-23 — dashboard: ledger, timeline, history, nodes (driver: local)

Files: `internal/dashboard/jobsdb.go` (new), templates,
`internal/jobdb/queries/*.sql` (new, embedded), tests,
`specs/dashboard.md`.

- **Read-only pool.** A second pool as `jarvis_reader` (secret
  `postgres-reader`). These pages never use the app role.
- **Pages:**
  - `/ledger`: the last 200 events, with filters for job, event and
    actor; auto-refresh every 5 s.
  - `/jobs/<id>/timeline`: one job's events and runs, linked from the
    existing job page.
  - `/history`: finished jobs, filterable by owner, driver, epic, status
    and date, 100 per page.
  - `/nodes`: `workers`, online when last seen under 2 minutes ago.
  - On the existing queue page: the dispatch queue depths (the existing
    management-API client) and outbox pending/oldest.
- **SQL on every panel.** Each panel has `<details><summary>SQL</summary><pre>…</pre></details>`
  with the exact text of its `.sql` file.
- **Times** are rendered with moment in the viewer's time zone, never raw
  UTC.
- **Tests.** A handler test with fixture rows. Each query file runs
  against the test DB.

Check:
1. `go test ./internal/dashboard/ ./internal/jobdb/`.
2. After deploy: `curl -s -o /dev/null -w '%{http_code}'
   http://111.1.2.27:8080/ledger` gives 200, or 302 to login. Open the
   page logged in and confirm live events show.

### pgq-24 — stats page and `docs/jobs-database.md` (driver: local)

Files: `internal/dashboard` (`/stats`), `internal/jobdb/queries/stats_*.sql`,
`internal/jobdb/queries/examples/*.sql`, `docs/jobs-database.md` (new),
`specs/dashboard.md`.

- **`/stats`**, each panel with its SQL toggle:
  - per model per day, last 30 days: runs, total and median wall time,
    tokens in and out, cost, kWh, power cost;
  - the same per driver;
  - failures per day, and the top 10 first lines of the error over 7
    days.
- **`docs/jobs-database.md`:**
  - how to connect (`psql jarvis`, what `/etc/profile.d/jarvis-pg.sh`
    sets, what to set when Postgres moves);
  - the tables and views;
  - the event kinds;
  - the example queries, included verbatim from `queries/examples/`.
    That means the six in Design §7, plus "jobs per owner this week",
    "the ledger for the last hour", and pgq-20's latency query.
  - backup and restore: where the dumps are, and how to run the drill.
- **Tests:** every example file runs in the test DB.

Check:
1. `go test ./...`.
2. On the box, as nathan: `for f in internal/jobdb/queries/examples/*.sql;
   do psql jarvis -f "$f" >/dev/null || echo "FAIL $f"; done` prints
   nothing.

### pgq-25 — retire Kafka, kafka-exporter, kshadow (driver: local — asks Nathan first)

Files:
- `docker-compose.yml`: remove `kafka`, `kafka-init`, `kafka-exporter`,
  `kshadow`, and the `kafka_data` volume declaration. The volume itself
  stays on disk.
- `cmd/kshadow`, `cmd/jarvis-kq`, `cmd/kafka-exporter`, `internal/kq`,
  `internal/kshadow` (deleted).
- The dashboard's `/kafka` page, its APIs and its tile.
- The prometheus scrape of kafka-exporter.
- `specs/kafka.md` and `specs/kshadow.md` (deleted), plus any
  `depends_on: kafka|kshadow` in other specs.
- `docs/kafka-migration-plan.md`: a "RETIRED <date>" banner.

Steps:
1. **Ask.** `jarvis-discord ask -choices "Retire,Keep" "JDB: retire
   Kafka, kafka-exporter and kshadow? The jobs ledger (job_events) is
   now what Kafka was meant to be; nothing reads Kafka. Data kept 30
   days."`. On Keep, finish the card done with the answer, and change
   nothing.
2. **Remove the code** and fix what `go build ./...` and `go test ./...`
   then report.
3. **Stop the containers by hand after the merge.** jarvis-deploy-apply
   never touches `kafka*`. From the deploy tree: `docker compose stop
   kafka kafka-exporter kshadow && docker compose rm -f kafka
   kafka-init kafka-exporter kshadow`.
4. **Note the volume's deletion date** in the PR and in a `jarvis-notes
   add system` line: `docker volume rm ai-agent-build_kafka_data` after
   30 days.

Check:
1. `go build ./... && go test ./...`; `docker compose config -q`.
2. `docker ps --format '{{.Names}}' | grep -c -E 'kafka|kshadow'` prints
   0.
3. The dashboard home and `/map` load from `http://111.1.2.27:8080`.

### pgq-26 — broker admin password out of the repo (driver: sonnet — it restarts most of the stack; a wrong URL takes every consumer down)

Files:
- `docker-compose.yml`: every inline `RABBITMQ_URL` and broker password
  becomes `env_file: /home/agent/.config/jarvis/rabbitmq.env`.
- `rabbitmq/definitions.json`: drop the `users` and `permissions`
  entries for `jarvis`, so a broker restart cannot reset the password.
- `internal/queue/connection.go`: the default is `infra.RabbitURL()`;
  with none, return an error naming both sources. Drop the built-in
  `jarvis-local` defaults in `internal/dashboard/dashboard.go` and
  `cmd/jarvis-mq/main.go` too.
- `systemd/*.service` with `RABBITMQ_URL=` becomes
  `EnvironmentFile=/home/agent/.config/jarvis/rabbitmq-host.env`.
- `scripts/jarvis-rabbit-env` (new): writes both env files (0600) from
  the secret.
- `specs/rabbitmq.md` and each touched spec's Configuration section.

Steps:
1. **Check who uses `jarvis`.** `docker exec jarvis-rabbitmq rabbitmqctl
   list_connections user peer_host protocol`. If anything that is not a
   box service uses `jarvis` (Home Assistant's MQTT, for example):
   1. create its own user (`ha-mqtt`, MQTT-only rights);
   2. `jarvis-discord ask` Nathan to switch it, and wait;
   3. continue only once nothing outside the box uses `jarvis`.
2. **Make the new password.** `rabbitmq-jarvis` in the secrets store.
   Keep the old one as `rabbitmq-jarvis-old` for 7 days.
3. **Write the env files.** `scripts/jarvis-rabbit-env`. The container
   URL host is `rabbitmq:5672`, the host URL `127.0.0.1:5672`.
4. **Change the password.** Merge, then `docker exec -i
   jarvis-rabbitmq rabbitmqctl change_password jarvis`, with the
   password on stdin (rabbitmqctl reads it there when the argument is
   left out).
5. **Restart.** `scripts/jarvis-infra-restart rabbitmq --yes`. Do not
   run it during a voice call: check resourced `/state` for an open
   voice window first.

**Rollback:** `rabbitmqctl change_password jarvis` back to the old
secret, revert the PR, and restart the same list.

Check:
1. `grep -rn 'jarvis-local' --include=*.go --include=*.yml
   --include=*.json --include=*.service .` finds nothing.
2. `rabbitmqctl list_connections user | sort | uniq -c` shows every
   client reconnected.
3. `scripts/e2e-cap-echo.sh` passes.
4. `jarvis-mq caps` works on the host.
5. A Discord message gets an answer.

### pgq-27 — nodes on the LAN: AMQPS and per-node credentials (driver: local)

Files:
- `docker-compose.yml` (rabbitmq: `ports` + `"111.1.2.27:5671:5671"`,
  and the mount `/var/lib/jarvis/rabbitmq-tls:/etc/rabbitmq/tls:ro`)
- `rabbitmq/rabbitmq.conf`
- `rabbitmq/remote-user.sh` (extended)
- `scripts/jarvis-node` (new)
- `specs/rabbitmq.md`, `specs/postgres.md`, `specs/capworker-remote.md`
- `docs/remote-capworker.md`: fix the broker host there, which is
  111.1.2.27, not the NAS 111.1.2.222

Steps:
- **TLS listener.**
  1. `jarvis-ca issue rabbitmq IP:111.1.2.27,DNS:rabbitmq
     /var/lib/jarvis/rabbitmq-tls 999:999`. Check the image's rabbitmq
     uid first.
  2. In `rabbitmq.conf`: `listeners.ssl.default = 5671`,
     `ssl_options.cacertfile`, `certfile` and `keyfile` under
     `/etc/rabbitmq/tls/`, `ssl_options.verify = verify_none`, and
     `ssl_options.fail_if_no_peer_cert = false`. Client certs are not
     used; each node has its own password.
- **`scripts/jarvis-node add <name>`** (idempotent):
  1. Postgres role `node_<name>` (LOGIN, in `jarvis_worker`), password →
     secret `postgres-node-<name>`, created over stdin as in pgq-2.
  2. Broker user `node-<name>` through `remote-user.sh`, extended with:
     - configure `^(dispatch\..*|cap\..*|agent\.remote-<name>\.inbox)$`
     - write `^(dispatch|tasks|events)$`
     - read `^(dispatch\..*|cap\..*|agent\.remote-<name>\.inbox)$`

     Its password → secret `rabbitmq-node-<name>`.
  3. Print what to put on the node:
     - `JARVIS_NODE=<name>`
     - `JARVIS_SETTINGS_URL=http://111.1.2.27:8080`
     - `JARVIS_PG_USER=node_<name>`
     - `JARVIS_PG_PASSWORD_SECRET=postgres-node-<name>`
     - `JARVIS_MQ_USER=node-<name>`
     - `JARVIS_MQ_PASSWORD_SECRET=rabbitmq-node-<name>`
     - the CA file to copy, `/etc/jarvis/jarvis-ca.crt`
     - the two `jarvis-secrets get` commands the operator runs to fetch
       the passwords. The script never prints a password.
- **`jarvis-node revoke <name>`**: `ALTER ROLE node_<name> NOLOGIN`,
  `rabbitmqctl delete_user node-<name>`, then `jarvis-jobs drain-node
  <name>`. **`jarvis-node list`** shows the nodes.
- **Settings.** The RabbitMQ endpoint becomes `111.1.2.27:5671, tls on`.
  Box services keep their env file from pgq-26, so they are unaffected.

Check, from the box, through the LAN address, as a node:
1. `jarvis-node add jdbtest`.
2. `PGPASSWORD="$(jarvis-secrets get postgres-node-jdbtest)" psql
   "host=111.1.2.27 dbname=jarvis user=node_jdbtest sslmode=verify-full
   sslrootcert=/etc/jarvis/jarvis-ca.crt" -c 'select count(*) from
   jobs'` returns a count.
3. `JARVIS_NODE=jdbtest JARVIS_PG_USER=node_jdbtest
   JARVIS_PG_PASSWORD_SECRET=postgres-node-jdbtest
   JARVIS_MQ_USER=node-jdbtest
   JARVIS_MQ_PASSWORD_SECRET=rabbitmq-node-jdbtest
   JARVIS_JOBS_BACKEND=db jarvis-jobs next -pool pgqtest -wait 10s`
   connects over TLS to both. Exit 1 with no job is fine.
4. `openssl s_client -connect 111.1.2.27:5671 -CAfile
   /etc/jarvis/jarvis-ca.crt </dev/null | grep 'Verify return code: 0'`.
5. `jarvis-node revoke jdbtest`. The same psql now fails to log in.

The first line of the PR body is `NOT VERIFIED LIVE: from a second
machine — runs when the M1 plan's runner connects`.

### pgq-28 — job notes written by the round; transcripts kept apart (driver: local)

The round that did the work writes the notes worth keeping. It already
holds the whole context, so this is a few hundred tokens at the end of the
round, not a second model reading the transcript. Nothing mechanical
tries to guess what mattered, and the existing transcripts are left as
they are (no backfill).

- The round's closing instructions (prompts the runner adds to every
  round) end with: write `job-notes.md`, at most 40 lines, covering:
  - decisions and why;
  - what was discovered that a future round needs;
  - gotchas;
  - what is left.

  Anything a future engineer needs at the code goes in code comments, and
  the change itself in the commit message and PR description. "Nothing
  worth keeping" is a valid note.
- The runner stores `job-notes.md` in `job_files` with the job (shown on
  the job page, indexed by the vector graph). When a round leaves none,
  it stores the round's final result text instead and logs that the
  note was missing.
- The raw transcript stays a debug log outside the job store: zstd-compressed
  when the round ends, with its path in `jobs.transcript_ref` (a column
  this card adds), deleted after `TRANSCRIPT_KEEP_DAYS` (default 30) by a
  nightly prune. It is never read to run a job.
- agent-cloud and agent-run stop sending the raw stream to their own
  logs (`r.Tee = os.Stdout`): only the `==>` lines go there.
- Check:
  - a fake round that writes `job-notes.md` gets it in `job_files`;
  - one that writes none gets its result text and a log line;
  - a live round's job page shows its notes and a transcript link.

## Not in this plan

- **task-runner's location queues** (`jobs.gpu|cpu|igpu`) still ack after
  the work, so a card longer than 30 minutes risks redelivery
  (inferred). Moving them onto doorbells is a follow-up.
- **Retiring `jobs.jsonl`.** It is still written, and the dashboard and
  jarvis-ha read it.
- **WAL archiving / point-in-time recovery**, and a Postgres replica.
  Nightly dumps only.
- **For the M1 plan:** the Mac runner itself, shipping a remote round's
  transcript and output to the box, filing error-queue reports for
  remote failures, and the darwin build of the runner (no `Pdeathsig`).
