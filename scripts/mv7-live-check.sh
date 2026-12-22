#!/bin/sh
# mv7-live-check.sh — live acceptance check for the Machines view (plan mv-7).
#
# Builds resourced + the dashboard, runs both on loopback with a temp state
# dir, takes three leases (a Hermes text chat kind=chat, an agent round
# kind=job with a /jobs/<id>/log link, a voice call kind=voice), each
# drawing a build slot from the brain-slot pool (the ledger allocates the
# slot index on that device, card lw-4), then asserts GET /api/machines
# shows each as a lease row with its kind and a resolving link, and its
# slot cube on the box node named with the holder (never the "busy"
# fallback). One PASS/FAIL line per assertion; non-zero exit on any failure.
# Needs: go, curl, jq, python3, a reachable RabbitMQ. Safety: the capability
# catalog points at a missing file, so resourced's swap-window controller
# stays disabled — the check never touches jarvis-swap.
set -u

REPO=$(cd "$(dirname "$0")/.." && pwd)
cd "$REPO" || exit 1
WORK=$(mktemp -d) || exit 1
RES_PID="" DASH_PID="" FAILN=0

cleanup() {
    [ -n "$RES_PID" ] && kill "$RES_PID" 2>/dev/null
    [ -n "$DASH_PID" ] && kill "$DASH_PID" 2>/dev/null
    rm -rf "$WORK"
}
trap cleanup EXIT

fail() { echo "FAIL: $1"; FAILN=$((FAILN + 1)); }
pass() { echo "PASS: $1"; }

free_port() {
    python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'
}

wait_http() { # url, seconds — poll until it answers
    i=0
    while [ "$i" -lt "$2" ]; do
        curl -sf -o /dev/null --max-time 2 "$1" && return 0
        i=$((i + 1)); sleep 1
    done
    return 1
}

# --- broker URL: both binaries require one (resourced exits without it) ---
if [ -z "${RABBITMQ_URL:-}" ] && [ -f /home/agent/.config/jarvis/rabbitmq-host.env ]; then
    . /home/agent/.config/jarvis/rabbitmq-host.env
fi
export RABBITMQ_URL
if [ -z "${RABBITMQ_URL:-}" ]; then
    echo "FAIL: no broker URL (set RABBITMQ_URL or source the rabbitmq env file)"
    exit 1
fi

# --- build ---
mkdir -p "$WORK/data"
printf 'slots: [0, 1, 2, 3]\nchat_slot: 1\n' > "$WORK/runtime.yaml"
if ! go build -o "$WORK/resourced" ./cmd/resourced ||
   ! go build -o "$WORK/dashboard" ./cmd/dashboard; then
    echo "FAIL: go build (resourced/dashboard)"
    exit 1
fi

RPORT=$(free_port)
DPORT=$(free_port)

# --- resourced: window controller off (missing catalog), temp state only ---
LISTEN_ADDR="127.0.0.1:$RPORT" \
CAPABILITIES_FILE="$WORK/no-catalog.yaml" \
JARVIS_RUNTIME_CONFIG="$WORK/runtime.yaml" \
JARVIS_DATA_DIR="$WORK/data" \
MEASUREMENTS_FILE="$WORK/data/measurements.json" \
SWAP_STATE_FILE="$WORK/data/swap-state.json" \
SETTINGS_FILE="$WORK/data/settings.json" \
    "$WORK/resourced" > "$WORK/resourced.log" 2>&1 &
RES_PID=$!
if ! wait_http "http://127.0.0.1:$RPORT/healthz" 25; then
    echo "FAIL: resourced did not come up on 127.0.0.1:$RPORT"; tail -3 "$WORK/resourced.log"; exit 1
fi

# --- dashboard: pointed at the test resourced, brain URL = the local engine ---
DASHBOARD_ADDR="127.0.0.1:$DPORT" \
RESOURCED_URL="http://127.0.0.1:$RPORT" \
JARVIS_BRAIN_URL="${JARVIS_BRAIN_URL:-http://127.0.0.1:11434}" \
NVIDIA_EXPORTER_URL="http://127.0.0.1:1" \
JARVIS_DATA_DIR="$WORK/data" \
JARVIS_STATE_DIR="$WORK/data" \
JARVIS_RUNTIME_CONFIG="$WORK/runtime.yaml" \
JARVIS_NODES_FILE="$WORK/no-nodes.yaml" \
    "$WORK/dashboard" > "$WORK/dashboard.log" 2>&1 &
DASH_PID=$!
if ! wait_http "http://127.0.0.1:$DPORT/healthz" 25; then
    echo "FAIL: dashboard did not come up on 127.0.0.1:$DPORT"; tail -3 "$WORK/dashboard.log"; exit 1
fi

# --- three leases, each drawing a build slot (kinds per the mv-6 table) ---
CHAT_H="mv7-hermes-chat"; JOB_H="mv7-round"; VOICE_H="mv7-voice"
JOB_LINK="/jobs/mv7-round/log"
HTTP_LINK="http://127.0.0.1:$DPORT/healthz"

take_lease() { # holder kind link -> sets SLOT; exits on anything but a grant
    resp=$(curl -s --max-time 5 -X POST "http://127.0.0.1:$RPORT/lease" \
        -d "{\"holder\":\"$1\",\"device\":\"brain-slot\",\"slots\":1,\"kind\":\"$2\",\"link\":\"$3\"}")
    SLOT=$(echo "$resp" | jq -r '.lease.slot // empty')
    st=$(echo "$resp" | jq -r '.status // "error"')
    if [ "$st" != granted ] || [ -z "$SLOT" ]; then
        echo "FAIL: lease $1 not granted with a slot (status=$st slot=$SLOT)"
        exit 1
    fi
}

take_lease "$CHAT_H" chat "$HTTP_LINK";    CHAT_SLOT=$SLOT
take_lease "$JOB_H" job "$JOB_LINK";      JOB_SLOT=$SLOT
take_lease "$VOICE_H" voice "$HTTP_LINK"; VOICE_SLOT=$SLOT

# --- poll /api/machines until all three holders show ---
poll_ready() {
    for h in "$CHAT_H" "$JOB_H" "$VOICE_H"; do
        jq -e --arg h "$h" '[.leases[].holder] | index($h) != null' \
            "$WORK/machines.json" > /dev/null 2>&1 || return 1
    done
    return 0
}
i=0
while [ "$i" -lt 20 ]; do
    curl -sf --max-time 5 "http://127.0.0.1:$DPORT/api/machines" > "$WORK/machines.json" 2>/dev/null || : > "$WORK/machines.json"
    poll_ready && break
    i=$((i + 1)); sleep 1
done
if ! poll_ready; then
    echo "FAIL: /api/machines never showed all three leases (errors: $(jq -r '.errors | join("; ")' "$WORK/machines.json" 2>/dev/null))"
    exit 1
fi

# --- assertions: one PASS/FAIL line per lease per check ---
check_lease() { # holder kind link slot
    row=$(jq -c --arg h "$1" '.leases[] | select(.holder==$h)' "$WORK/machines.json")
    got_kind=$(echo "$row" | jq -r '.kind // empty')
    got_link=$(echo "$row" | jq -r '.link // empty')
    if [ "$got_kind" = "$2" ] && [ -n "$got_link" ]; then
        pass "$1: lease row carries kind=$got_kind and a link"
    else
        fail "$1: lease row kind='$got_kind' link='$got_link'"
    fi
    case "$3" in
        http*)
            code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$3" || echo 000)
            if [ "$code" -ge 200 ] && [ "$code" -lt 400 ]; then
                pass "$1: link resolves ($code)"
            else
                fail "$1: link $3 returned $code"
            fi ;;
        /jobs/*)
            if echo "$3" | grep -Eq '^/jobs/[^/]+(/log)?$'; then
                pass "$1: link matches the /jobs/... log route"
            else
                fail "$1: link $3 is not a /jobs/... route"
            fi ;;
        *) fail "$1: link $3 has no resolvable form" ;;
    esac
    cube=$(jq -c --arg h "$1" --argjson s "$4" \
        '.nodes[] | select(.id=="homeai") | .slots[] | select(.id==$s)' "$WORK/machines.json")
    cube_holder=$(echo "$cube" | jq -r '.holder // empty')
    if [ -n "$cube_holder" ] && [ "$cube_holder" != "busy" ] && [ "$cube_holder" = "$1" ]; then
        pass "$1: slot $4 cube is named (holder=$cube_holder)"
    else
        fail "$1: slot $4 cube holder='$cube_holder' (want '$1', not busy)"
    fi
}

check_lease "$CHAT_H" chat "$HTTP_LINK" "$CHAT_SLOT"
check_lease "$JOB_H" job "$JOB_LINK" "$JOB_SLOT"
check_lease "$VOICE_H" voice "$HTTP_LINK" "$VOICE_SLOT"

if [ "$FAILN" -gt 0 ]; then
    echo "mv7-live-check: $FAILN assertion(s) FAILED"
    exit 1
fi
echo "mv7-live-check: all assertions passed"
exit 0