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
ports:
  - "5432 (LAN 111.1.2.27, TLS)"
health: tcp://postgres:5432
docs: []
restart_on:
  - postgres/
---

## Purpose

The shared SQL database for Jarvis workloads (jobs state, capability results,
anything relational that outgrows SQLite). One container, `jarvis-postgres`,
bound to the LAN address only, TLS required, scram-sha-256 auth. Owned by the
plan-jobs-db epic (pgq-2); backups come with pgq-5.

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

## Deploy

1. Merge to main; the deploy tree picks the compose file up within ~5 min.
2. `sudo scripts/setup_postgres.sh` (idempotent; first run installs
   postgresql-client, creates the CA + secrets + certs, starts the
   container, creates roles/db, writes `.pgpass` and profile.d).
   `COMPOSE_DIR` overrides the compose project dir (default
   `/home/agent/deploy/ai-agent-build`), `PG_LAN_IP` the bound address.
3. Config changes in `postgres/`: `docker compose restart postgres` from
   the deploy tree (jarvis-deploy-apply does it via restart_on).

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
- **No backups yet** — a single bind-mounted data dir with no dump/replica;
  backup units arrive with pgq-5. Until then treat the box's disk as the
  only copy.