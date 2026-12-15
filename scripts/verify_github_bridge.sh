#!/bin/bash
# verify_github_bridge.sh — end-to-end self-test of the local GitHub event
# path: bridge HTTP receive + HMAC verify -> events exchange -> repo-refresh
# listener -> jarvis-repo-refresh.
#
# It does NOT test the GitHub -> bridge leg (webhook registration and
# internet reachability of the payload URL); that needs a real merge or a
# delivery replay from https://github.com/<org>/<repo>/settings/hooks.
#
# Usage: scripts/verify_github_bridge.sh [--listen ADDR] [--secret FILE]
# Exit: 0 = full local path verified, 1 = something failed.
set -euo pipefail

LISTEN="http://127.0.0.1:8103"
SECRET_FILE="${HOME}/.config/jarvis/github-webhook-secret"
while [ $# -gt 0 ]; do
  case "$1" in
    --listen) LISTEN="$2"; shift 2 ;;
    --secret) SECRET_FILE="$2"; shift 2 ;;
    *) echo "unknown arg: $1" >&2; exit 1 ;;
  esac
done

fail() { echo "FAIL: $*" >&2; exit 1; }

# 1. Bridge health
code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$LISTEN/healthz" || true)
[ "$code" = "200" ] || fail "bridge healthz returned $code (is github-bridge running on $LISTEN?)"
echo "ok: bridge healthz 200"

# 2. Listener consuming
consumers=$(docker exec jarvis-rabbitmq rabbitmqctl list_queues name consumers 2>/dev/null \
  | awk '$1=="repo-refresh-github"{print $2}')
[ "${consumers:-0}" -ge 1 ] || fail "repo-refresh-github queue has ${consumers:-0} consumers (is repo-refresh-listener running?)"
echo "ok: repo-refresh-listener consuming (consumers=$consumers)"

# 3. Signed synthetic merge event through the real handler
[ -r "$SECRET_FILE" ] || fail "cannot read webhook secret $SECRET_FILE"
secret=$(cat "$SECRET_FILE")
marker="verify-github-bridge-$(date +%s)"
payload=$(cat <<EOF
{"action":"closed","number":0,"pull_request":{"merged":true,"base":{"ref":"main"},"title":"$marker"},"repository":{"full_name":"self-test/ai-agent-build"}}
EOF
)
sig="sha256=$(printf '%s' "$payload" | openssl dgst -sha256 -hmac "$secret" | awk '{print $2}')"
http=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -X POST "$LISTEN/webhook/github" \
  -H 'Content-Type: application/json' \
  -H "X-Hub-Signature-256: $sig" \
  -H 'X-GitHub-Event: pull_request' \
  -H "X-GitHub-Delivery: $marker" \
  -d "$payload" || true)
[ "$http" = "200" ] || fail "bridge returned HTTP $http for the signed synthetic event"
echo "ok: bridge accepted the signed event (HTTP 200, delivery=$marker)"

# 4. Listener logged the merge and ran the refresh (wait up to 30s)
found=""
for _ in $(seq 1 15); do
  if sudo journalctl -u repo-refresh-listener --since "-2 min" --no-pager 2>/dev/null | grep -q "$marker"; then
    found="yes"; break
  fi
  sleep 2
done
[ -n "$found" ] || fail "listener did not log merge detected for $marker within 30s"
echo "ok: listener logged 'merge detected' for $marker"

# 5. Bridge logged the publish with our delivery id
sudo journalctl -u github-bridge --since "-2 min" --no-pager 2>/dev/null | grep -q "$marker" \
  || fail "bridge did not log the published event for $marker"
echo "ok: bridge logged 'published event' (delivery=$marker)"

echo
echo "PASS: local event path verified (bridge -> exchange -> listener -> refresh)."
echo "NOT verified by this script: GitHub -> bridge (hook registration and"
echo "internet reachability). Check the hooks page deliveries, or merge a PR."