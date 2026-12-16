#!/usr/bin/env bash
# setup_postgres.sh — bring up the Jarvis PostgreSQL service (pgq-2).
#
# Run with sudo. Idempotent: every step is skipped when it is already done,
# so re-running converges instead of failing or duplicating.
#
#   1. install postgresql-client when psql is missing
#   2. LAN CA + a server cert for postgres        (scripts/jarvis-ca)
#   3. the postgres-* secrets, as the agent user   (only when missing)
#   4. docker compose up -d postgres, then wait for pg_isready
#   5. roles: jarvis_owner/app/reader/nathan (LOGIN) + jarvis_read/worker
#      (NOLOGIN); passwords piped on stdin, never on argv
#   6. the `jarvis` database: own it, lock PUBLIC, own the public schema
#   7. ~/.pgpass for nathan and agent              (0600, own-user)
#   8. /etc/profile.d/jarvis-pg.sh — libpq env for login shells
#
#   setup_postgres.sh --profile-only
#       re-write step 8 only and stop (pgq-3). scripts/
#       jarvis-infra-restart postgres --yes runs this after the endpoint
#       moves, so the libpq env follows it.
#
# Env overrides (mainly for testing from a feature branch):
#   COMPOSE_DIR  compose project dir (default /home/agent/deploy/ai-agent-build)
#   PG_LAN_IP    LAN address to bind/advertise      (default 111.1.2.27)
#   PG_SSLMODE   sslmode the profile.d env advertises (default verify-full)

set -euo pipefail

COMPOSE_DIR=${COMPOSE_DIR:-/home/agent/deploy/ai-agent-build}
PG_LAN_IP=${PG_LAN_IP:-111.1.2.27}
PG_PORT=5432
PG_SSLMODE=verify-full   # what the profile.d env advertises to clients
PG_IMAGE=postgres:18.7
PG_UID=999          # the postgres user inside the image (docker run --rm <img> id postgres)

SECRETS_DIR=/home/agent/.local/share/jarvis/secrets
PG_TLS_DIR=/var/lib/jarvis/postgres-tls
PG_DATA_DIR=/var/lib/jarvis/postgres
CONTAINER=jarvis-postgres
JARVIS_SECRETS=/usr/local/bin/jarvis-secrets

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
JARVIS_CA="$SCRIPT_DIR/jarvis-ca"

log() { printf 'setup_postgres: %s\n' "$*"; }
die() { printf 'setup_postgres: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "run with sudo (this script installs packages and writes system paths)"

# --profile-only (pgq-3): re-write just step 8 and stop. scripts/
# jarvis-infra-restart calls this after an endpoint moves, so the libpq
# env tracks the endpoint instead of the values baked in at first setup.
# An unknown argument is an error rather than a silent full setup: a typo
# must not re-run roles, the database and compose.
PROFILE_ONLY=0
case "${1:-}" in
  "")             ;;
  --profile-only) PROFILE_ONLY=1 ;;
  *)              die "unknown argument '${1}' (only --profile-only is supported)" ;;
esac

# write_profile writes /etc/profile.d/jarvis-pg.sh from the current
# endpoint variables. Values come from the env overrides above, so a run
# with PG_LAN_IP/PG_PORT set records the moved endpoint.
write_profile() {
  log "writing /etc/profile.d/jarvis-pg.sh"
  cat > /etc/profile.d/jarvis-pg.sh <<EOF
# Jarvis PostgreSQL client env — written by scripts/setup_postgres.sh (pgq-2).
# Re-written by scripts/jarvis-infra-restart postgres --yes (--profile-only).
export PGHOST=$PG_LAN_IP
export PGPORT=$PG_PORT
export PGSSLMODE=$PG_SSLMODE
export PGSSLROOTCERT=/etc/jarvis/jarvis-ca.crt
EOF
  chmod 0644 /etc/profile.d/jarvis-pg.sh
}

if [ "$PROFILE_ONLY" -eq 1 ]; then
  write_profile
  log "done (--profile-only)."
  exit 0
fi

[ -x "$JARVIS_CA" ] || die "missing $JARVIS_CA"

# ---------------------------------------------------------------- 1. client
if command -v psql >/dev/null 2>&1; then
  log "psql already installed — skipping postgresql-client"
else
  log "installing postgresql-client"
  apt-get update -qq
  apt-get install -y postgresql-client
fi

# ----------------------------------------------------------------- 2. CA+cert
log "ensuring the LAN CA and the postgres server cert"
"$JARVIS_CA" init
if [ -f "$PG_TLS_DIR/server.crt" ] && [ -f "$PG_TLS_DIR/server.key" ]; then
  log "postgres server cert already present — skipping issue"
else
  "$JARVIS_CA" issue postgres \
    "IP:$PG_LAN_IP,DNS:postgres,DNS:jarvis-postgres" \
    "$PG_TLS_DIR" "$PG_UID:$PG_UID"
fi

# ---------------------------------------------------------------- 3. secrets
log "ensuring the postgres secrets (created as the agent user, only when missing)"
for name in postgres-superuser postgres-owner postgres-app postgres-nathan postgres-reader; do
  if [ -f "$SECRETS_DIR/$name" ]; then
    log "  $name exists — skipping"
    continue
  fi
  # 32 chars from the base64 alphabet, minus /+= and newlines. Generated and
  # piped straight into jarvis-secrets on stdin, so the value never lands in
  # any argv (not even printf's). jarvis-secrets takes the value from stdin only.
  openssl rand -base64 33 | tr -d '/+=\n' | head -c 32 | \
    sudo -u agent env JARVIS_SECRETS_DIR="$SECRETS_DIR" "$JARVIS_SECRETS" add "$name"
  log "  created secret $name"
done

# ------------------------------------------------------- 4. compose up + wait
log "starting $CONTAINER from $COMPOSE_DIR"
# The data dir must be writable by the postgres uid inside the container.
install -d -m 0700 -o "$PG_UID" -g "$PG_UID" "$PG_DATA_DIR"
( cd "$COMPOSE_DIR" && docker compose up -d postgres )

log "waiting for postgres to accept connections"
ready=0
for _ in $(seq 1 60); do
  if docker exec -u postgres "$CONTAINER" pg_isready -U postgres >/dev/null 2>&1; then
    ready=1; break
  fi
  sleep 1
done
[ "$ready" -eq 1 ] || die "postgres not ready after 60s — check: docker logs $CONTAINER"
log "postgres is up"

# psql on stdin as the postgres superuser (peer auth, no password on argv).
psql_sql() {  # $1 = database; SQL is read from this script's stdin
  docker exec -i -u postgres "$CONTAINER" psql -v ON_ERROR_STOP=1 -q -d "$1"
}

# ------------------------------------------------------------------ 5. roles
log "creating roles and groups"
{
  # NOLOGIN groups first, then LOGIN roles; idempotent via catalog checks.
  cat <<'SQL'
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'jarvis_read')   THEN CREATE ROLE jarvis_read   NOLOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'jarvis_worker') THEN CREATE ROLE jarvis_worker NOLOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'jarvis_owner')  THEN CREATE ROLE jarvis_owner  LOGIN;    END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'jarvis_app')    THEN CREATE ROLE jarvis_app    LOGIN;    END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'nathan')        THEN CREATE ROLE nathan        LOGIN;    END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'jarvis_reader') THEN CREATE ROLE jarvis_reader LOGIN;    END IF;
END $$;
GRANT jarvis_read TO nathan, jarvis_reader;
SQL
  # Passwords: \set puts the value on psql's stdin (never argv); :'var'
  # makes psql quote_literal it into the ALTER ROLE. Values are alphanumeric.
  cat <<SQL
\set pw_owner $(cat "$SECRETS_DIR/postgres-owner")
ALTER ROLE jarvis_owner PASSWORD :'pw_owner';
\set pw_app $(cat "$SECRETS_DIR/postgres-app")
ALTER ROLE jarvis_app PASSWORD :'pw_app';
\set pw_nathan $(cat "$SECRETS_DIR/postgres-nathan")
ALTER ROLE nathan PASSWORD :'pw_nathan';
\set pw_reader $(cat "$SECRETS_DIR/postgres-reader")
ALTER ROLE jarvis_reader PASSWORD :'pw_reader';
SQL
} | psql_sql postgres

# ------------------------------------------------------------- 6. database
log "creating the jarvis database and locking down PUBLIC"
psql_sql postgres <<'SQL'
SELECT 'CREATE DATABASE jarvis OWNER jarvis_owner'
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'jarvis')\gexec
REVOKE ALL ON DATABASE jarvis FROM PUBLIC;
GRANT CONNECT ON DATABASE jarvis TO jarvis_app, jarvis_worker, jarvis_read;
SQL
psql_sql jarvis <<'SQL'
ALTER SCHEMA public OWNER TO jarvis_owner;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
SQL

# ---------------------------------------------------------------- 7. .pgpass
log "writing ~/.pgpass for nathan and agent"
pw_nathan=$(cat "$SECRETS_DIR/postgres-nathan")
pw_app=$(cat "$SECRETS_DIR/postgres-app")
pw_owner=$(cat "$SECRETS_DIR/postgres-owner")
# Heredoc -> cat's stdin -> file: the password never lands in any argv.
( umask 077
  cat > /home/nathan/.pgpass <<EOF
$PG_LAN_IP:$PG_PORT:jarvis:nathan:$pw_nathan
EOF
  cat > /home/agent/.pgpass <<EOF
$PG_LAN_IP:$PG_PORT:jarvis:jarvis_app:$pw_app
$PG_LAN_IP:$PG_PORT:jarvis:jarvis_owner:$pw_owner
EOF
)
chown nathan:nathan /home/nathan/.pgpass
chown agent:agent  /home/agent/.pgpass
chmod 0600 /home/nathan/.pgpass /home/agent/.pgpass

# ------------------------------------------------------------- 8. profile.d
write_profile

log "done. Quick check:  sudo -iu nathan psql jarvis -c 'select current_user'"