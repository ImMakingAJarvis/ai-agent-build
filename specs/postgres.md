---
id: postgres
name: PostgreSQL (jarvis database)
summary: The Jarvis shared database — PostgreSQL 18, LAN-only on 111.1.2.27:5432, TLS via the Jarvis LAN CA, scram-sha-256 roles.
group: plumbing
kind: container
status: active
compose:
  - postgres
binaries:
  - scripts/setup_postgres.sh
  - scripts/jarvis-ca
  - scripts/jobsdb.py
  - scripts/jarvis-pg-backup
  - scripts/jarvis-pg-restore-drill
  - scripts/install_pg_backup.sh
units:
  - jarvis-pg-backup.service
  - jarvis-pg-backup.timer
  - jarvis-pg-restore-drill.service
  - jarvis-pg-restore-drill.timer
ports:
  - "5432 (LAN 111.1.2.27, TLS)"
health: tcp://postgres:5432
docs: []
assumes: [users]
restart_on:
  - postgres/
---

## Purpose

The shared SQL database for Jarvis workloads (jobs state, capability results,
anything relational that outgrows SQLite). One container, `jarvis-postgres`,
bound to the LAN address only, TLS required, scram-sha-256 auth. Owned by the
plan-jobs-db epic (pgq-2); the nightly backup and monthly restore drill
(pgq-5) protect it.

## Interfaces

- **SQL, TCP** — `111.1.2.27:5432`, TLS `verify-full` against the Jarvis LAN
  CA (`/etc/jarvis/jarvis-ca.crt`). Clients: `psql` on the host (env from
  `/etc/profile.d/jarvis-pg.sh`), and containers on the docker bridge.
- **Local admin** — `docker exec -u postgres jarvis-postgres psql` (peer
  auth as the postgres superuser, no password).
- **scripts/setup_postgres.sh** — the one-shot/idempotent bring-up: psql
  client, CA + server cert, secrets, container up, roles, the `jarvis`
  database, `~/.pgpass` for nathan and agent, `/etc/profile.d/jarvis-pg.sh`.
  `--profile-only` (pgq-3) re-writes just that last file and stops;
  `scripts/jarvis-infra-restart postgres --yes` runs it after the endpoint
  moves, so the libpq env follows the endpoint instead of the values
  baked in at first setup. An unrecognised argument is an error, not a
  silent full re-setup. `PG_LAN_IP` / `PG_PORT` / `PG_SSLMODE` feed what
  it writes.
- **scripts/jarvis-ca** — LAN CA (`init`) and leaf issuer (`issue <name>
  <SAN,...> <outdir> [owner]`), reused for future services.
- **scripts/jobsdb.py** — the one Python read path for the agent job queue
  (jobs-db plan, card jobsdb-python-reader): `list_jobs`/`get_job` pick their
  source per process (files, `jarvis-jobs` CLI, or psycopg) from the backend
  mode; on the database path it connects only as **`jarvis_reader`** (DSN from
  `$JARVIS_JOBS_DSN`, a DSN naming another role is refused), TLS `verify-full`
  against `<dataDir>/tls/jarvis-ca.crt`, read-only SQL, never a superuser.
- **scripts/jarvis-pg-backup** — the nightly `pg_dump -Fc jarvis` (pgq-5),
  run by `jarvis-pg-backup.timer` (03:30, Persistent) or by hand as agent.
  Target: the NAS dir `/mnt/jarvis/backups/jarvis-db` when writable within
  15 s, else `/var/lib/jarvis/backups/jarvis-db`. Verifies each dump with
  `pg_restore -l` before promoting it, copies recent local dumps up to the
  NAS, prunes dumps older than 13 days from both dirs, records the run in
  `last.json`. Failure → Discord notify + exit 1.
- **scripts/jarvis-pg-restore-drill [dump]** — the monthly restore drill
  (pgq-5), run by `jarvis-pg-restore-drill.timer` (`OnCalendar=monthly`,
  Persistent) or by hand with an optional dump path. Restores the newest
  dump (NAS or local) into a scratch db `jarvis_restore_drill`
  (`--no-owner --exit-on-error`), requires the user-table set to equal the
  live one, prints per-table row counts drill vs live, and requires the
  `jobs` count ≥ 90 % of live (skipped with a note while the jobs table
  does not exist yet). Drops the scratch db on every exit path; PASS exit
  0, FAIL Discord notify + exit 1.
- **scripts/install_pg_backup.sh** — installs both scripts to
  `/usr/local/bin` and the four units to `/etc/systemd/system`, ensures the
  local backup dir, daemon-reloads and enables both timers. Idempotent.

## Configuration

- **Image** pinned: `postgres:18.7`. Data dir `/var/lib/jarvis/postgres`
  mounted at `/var/lib/postgresql`.
- **Server config** — `postgres/postgresql.conf` (repo) mounted read-only:
  `listen_addresses='*'`, `max_connections=200`, `shared_buffers=1GB`,
  `password_encryption=scram-sha-256`, `ssl=on` (cert
  `/etc/postgresql/tls/server.crt`, key `.../server.key`),
  `log_min_duration_statement=500`, `timezone='UTC'`. Changes need a
  container restart (the spec lists `postgres/` under restart_on).
- **Auth** — `postgres/pg_hba.conf`: local postgres peer; local others
  scram; `hostssl jarvis` for `111.1.2.0/24` (LAN) and `172.16.0.0/12`
  (docker NAT); the same two lines for `jarvis_test` (the throwaway test
  database, `scripts/test-pg`); everything else `reject`. A database with
  no line here is unreachable over TCP — adding one needs the merged file
  in the deploy tree and `pg_reload_conf()` (or a container restart).
- **Secrets** (dashboard Secrets page / `jarvis-secrets`, values never in
  the repo): `postgres-superuser` (container `POSTGRES_PASSWORD_FILE`),
  `postgres-owner`, `postgres-app`, `postgres-nathan`, `postgres-reader`.
- **TLS** — CA at `/var/lib/jarvis/tls/jarvis-ca.{key,crt}` (root 0600);
  server leaf at `/var/lib/jarvis/postgres-tls/server.{key,crt}` (owned
  999:999); public CA copies at `/etc/jarvis/jarvis-ca.crt` and
  `/home/agent/.local/share/jarvis/tls/jarvis-ca.crt`.
- **Roles** — LOGIN: `jarvis_owner` (database owner), `jarvis_app`,
  `nathan`, `jarvis_reader`; NOLOGIN groups: `jarvis_read`, `jarvis_worker`
  (`jarvis_read` granted to nathan and jarvis_reader).
- **Node roles** — remote capworker nodes use `node_<name>` roles (LOGIN,
  member of `jarvis_worker`). The password is stored as secret
  `postgres-node-<name>` (the same jarvis-secrets store). These roles are
  created and revoked **only** by `scripts/jarvis-node add|revoke` — no
  manual `CREATE ROLE` / `DROP ROLE`. A `node_` role can connect with TLS
  `verify-full`, has read/write access to the job queue tables (via
  `jarvis_worker` group membership), but cannot alter schema or read
  secrets.

## Data

- Data directory `/var/lib/jarvis/postgres` (bind mount, PGDATA under
  `/var/lib/postgresql/18/docker` inside the container).
- Database `jarvis`, owner `jarvis_owner`; PUBLIC locked off (no connect,
  no CREATE on schema public). Clients connect as their own role.
- Database `jarvis_test`, owner `jarvis_owner`, PUBLIC locked off — the
  throwaway the jobdb suites run in (`scripts/test-pg`, pgq-6). Every test
  takes its own `t_<8 hex>` schema and drops it afterwards; a test run
  never writes to `jarvis`.
- `~/.pgpass` (0600): nathan → `jarvis:nathan`; agent → `jarvis_app` and
  `jarvis_owner` lines.
- **Backups** (pgq-5): dumps `jarvis-<UTC stamp>.dump` (pg_dump -Fc) in
  `/mnt/jarvis/backups/jarvis-db` (NAS, automount from pgq-4) with
  `/var/lib/jarvis/backups/jarvis-db` as the local fallback; both pruned of
  dumps older than 13 days. `last.json` in the local dir records the newest
  run: `{at, target, file, bytes, ok}`. The drill's scratch db
  `jarvis_restore_drill` exists only while a drill runs.

## Deploy

1. Merge to main; the deploy tree picks the compose file up within ~5 min.
2. `sudo scripts/setup_postgres.sh` (idempotent; first run installs
   postgresql-client, creates the CA + secrets + certs, starts the
   container, creates roles/db, writes `.pgpass` and profile.d).
   `COMPOSE_DIR` overrides the compose project dir (default
   `/home/agent/deploy/ai-agent-build`), `PG_LAN_IP` the bound address.
3. Config changes in `postgres/`: `docker compose restart postgres` from
   the deploy tree (jarvis-deploy-apply does it via restart_on).
4. Backups and the drill (pgq-5): `scripts/install_pg_backup.sh` (idempotent
   — installs both scripts to `/usr/local/bin`, the four `jarvis-pg-*`
   units, enables both timers). Then run `jarvis-pg-backup` and
   `jarvis-pg-restore-drill` by hand once to prove the path.

## Verify live

- `docker inspect --format '{{.State.Health.Status}}' jarvis-postgres` →
  `healthy`.
- `sudo -iu nathan psql jarvis -c 'select current_user'` → `nathan`.
- `psql -U jarvis_app jarvis -c 'select 1'` (agent, via .pgpass) → `1`.
- `sudo -iu nathan psql jarvis -c 'create table x(i int)'` → permission
  denied (PUBLIC locked, nathan not owner).
- `openssl s_client -starttls postgres -connect 111.1.2.27:5432 -CAfile
  /etc/jarvis/jarvis-ca.crt </dev/null 2>/dev/null | grep 'Verify return
  code: 0'`.
- From a container: `docker exec jarvis-dashboard bash -c 'exec
  3<>/dev/tcp/111.1.2.27/5432 && echo ok'`.
- `scripts/test-pg` (from a checkout) → the jobdb suites pass against
  `jarvis_test`; it creates that database when it is missing and skips the
  step when `JARVIS_TEST_PG_DSN` is already set.
- Backup: `jarvis-pg-backup` exits 0 and a new `jarvis-*.dump` appears in
  the NAS dir (or the local dir when the NAS is down);
  `cat /var/lib/jarvis/backups/jarvis-db/last.json` shows `"ok":true` with
  that file.
- Drill: `jarvis-pg-restore-drill` prints `PASS` and exits 0 (table sets
  equal, row counts printed, jobs ratio ok or skipped while the table is
  absent); afterwards `jarvis_restore_drill` no longer exists
  (`docker exec -u postgres jarvis-postgres psql -At -c "\l" | grep
  drill` → empty).
- Timers: `systemctl list-timers | grep jarvis-pg` shows
  `jarvis-pg-backup.timer` (nightly 03:30) and
  `jarvis-pg-restore-drill.timer` (monthly), both enabled;
  `systemctl start jarvis-pg-backup.service && systemctl status
  jarvis-pg-backup.service` → `inactive (dead)` with exit status 0/success
  (journalctl shows the `ok` line).

## Failure modes

- **LAN IP change** — the `111.1.2.27:5432` port bind fails and the
  container enters a restart loop. Update the compose port,
  `pg_hba.conf` subnet, `PG_LAN_IP`, the cert SANs (re-issue) and
  `.pgpass`/profile.d entries, then `docker compose up -d postgres`.
- **Missing secret file** — the mount source
  `secrets/postgres-superuser` absent makes compose fail to create the
  container; re-run `setup_postgres.sh` (creates it only when missing).
- **Cert expiry/rotation** — the leaf lives 825 days; re-issue with
  `jarvis-ca issue postgres IP:...,DNS:postgres,DNS:jarvis-postgres
  /var/lib/jarvis/postgres-tls 999:999` and restart the container. Clients
  keep the CA root cert, so no client-side change.
- **Peer-auth loss** — admin access only via `docker exec -u postgres`;
  if the container itself will not start, check `docker logs
  jarvis-postgres` (bad config file path, port conflict, data dir
  permissions must be 999:999 0700).
- **Backup failure** — `jarvis-pg-backup` Discords
  `pg backup failed: <step>` and exits 1; `last.json` keeps the last
  successful run. A dump that fails the `pg_restore -l` check is discarded
  (the `.part` file is removed), so a corrupt dump never becomes the newest.
- **NAS down** — the target probe (`timeout 15 mkdir/test -w`) falls back to
  the local dir; the backup still runs, just on the box's disk. When the NAS
  returns, recent local dumps are copied up and old ones pruned from both.
- **Drill FAIL** — `jarvis-pg-restore-drill` Discords
  `pg restore drill failed: <reason>` (restore error, table-set mismatch, or
  jobs count below 90% of live) and exits 1; the scratch db
  `jarvis_restore_drill` is dropped on every exit path. A FAIL means the
  newest dump cannot be trusted — check `journalctl -u
  jarvis-pg-restore-drill.service` and the backup log before the next dump
  overwrites anything.