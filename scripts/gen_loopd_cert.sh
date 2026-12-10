#!/usr/bin/env bash
# gen_loopd_cert.sh — self-signed TLS cert for loopd's UI-only listener.
#
# loopd's /ui/ shell is exposed on the LAN over HTTPS (card m9-6n): the
# second listener loopd.ui_listen serves the web shell with TLS while the
# API listener stays plain HTTP for loopback and the inter-container
# callers. Browsers warn on a self-signed cert — accept it once (or add
# the cert to the machine's trust store); the login password is the
# loopd bearer token (/run/loopd/token in the container).
#
# This writes a 10-year self-signed cert covering localhost, this box's
# hostname and its current IPv4 addresses into ~/.config/jarvis/tls/
# (gitignored, outside the repo). Re-run after the machine's IP changes
# (the old SAN list goes stale), then:
#   docker compose up -d loopd        (from the repo root)
set -euo pipefail

TLS_DIR="${TLS_DIR:-$HOME/.config/jarvis/tls}"
DAYS="${DAYS:-3650}"
host_short="$(hostname)"

ips=()
for ip in $(hostname -I 2>/dev/null); do
  [[ "$ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] && ips+=("$ip")
done

san="DNS:$host_short,DNS:${host_short}.local,DNS:localhost,IP:127.0.0.1"
for ip in "${ips[@]:-}"; do
  [[ -n "$ip" ]] && san+=",IP:$ip"
done

mkdir -p "$TLS_DIR"
chmod 700 "$TLS_DIR"

# Regenerate in place; the container must be restarted afterwards.
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$TLS_DIR/loopd.key" \
  -out "$TLS_DIR/loopd.crt" \
  -days "$DAYS" \
  -subj "/CN=${host_short}.local" \
  -addext "subjectAltName=${san}"

chmod 600 "$TLS_DIR/loopd.key"
chmod 644 "$TLS_DIR/loopd.crt"

echo "Wrote $TLS_DIR/loopd.crt + loopd.key"
echo "SAN: $san"
echo "Recreate the container to apply: docker compose up -d loopd (from the repo root)"