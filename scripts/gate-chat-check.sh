#!/usr/bin/env bash
# M5.5 gate check (ELR-1, card m5-5o): a chat during a build, with numbers.
#
#   scripts/gate-chat-check.sh
#
# The live check of M5.5 as one command. It submits a build task that keeps
# the model busy about a minute, waits until a slot is busy, chats through
# POST /v1/chat while the build runs, and prints the numbers: time to first
# byte and total time of the chat, the build's final status and tick count,
# whether the chat preempted a build tick, and the loopd chat metrics.
#
# Exit 0 only when every criterion passes:
#
#   1. the chat reply contains "pong" (case-insensitive)
#   2. the time to first byte is under chat_wait_ms/1000 + 5 seconds
#   3. the build task finished with status done
#   4. no build message carries the "[runtime] your last reply could not
#      be used" note — a preempted reply is discarded, not noted
#
# Inputs (env):
#   LOOPD_URL        the daemon API. Default http://127.0.0.1:9110, the
#                    published address documented in specs/loopd.md (the
#                    API is published on loopback only — no LAN port).
#   LOOPD_TOKEN_FILE the bearer-token file. Default
#                    ~/.local/share/jarvis/secrets/loopd-token (the host
#                    file the loopd container mounts at /run/loopd/token).
#   CHAT_WAIT_MS     the daemon's chat_wait_ms, for criterion 2. Default:
#                    the chat_wait_ms key of the loopd config
#                    ($LOOPD_CONFIG, else ~/.config/jarvis/loopd.yaml),
#                    else the spec default 15000.
#
# The check submits a real build task to the runtime; when it bails early
# the task is cancelled (parked) so the gate leaves nothing running.
set -euo pipefail

die() { echo "gate-chat-check: $*" >&2; exit 1; }

LOOPD_URL="${LOOPD_URL:-http://127.0.0.1:9110}"
LOOPD_TOKEN_FILE="${LOOPD_TOKEN_FILE:-$HOME/.local/share/jarvis/secrets/loopd-token}"

command -v curl >/dev/null || die "curl not found"
command -v jq >/dev/null || die "jq not found"
[ -r "$LOOPD_TOKEN_FILE" ] || die "token file $LOOPD_TOKEN_FILE not readable"

token=$(cat "$LOOPD_TOKEN_FILE")
auth="Authorization: Bearer $token"

tmp=$(mktemp -d)
scratch="$tmp/scratch"
mkdir -p "$scratch"
task_id=""
build_status=""
cleanup() {
    # A cancel of a finished job is a 200 no-op (specs/loopd.md); this
    # only matters when the gate bailed while the build was still running.
    if [ -n "$task_id" ]; then
        curl -fsS --max-time 10 -X POST -H "$auth" \
            "$LOOPD_URL/v1/tasks/$task_id/cancel" >/dev/null 2>&1 || true
    fi
    rm -rf "$tmp"
}
trap cleanup EXIT

# --- the daemon's chat_wait_ms, for the ttfb limit -----------------------
chat_wait_ms="${CHAT_WAIT_MS:-}"
if [ -z "$chat_wait_ms" ]; then
    cfg="${LOOPD_CONFIG:-$HOME/.config/jarvis/loopd.yaml}"
    if [ -r "$cfg" ]; then
        chat_wait_ms=$(sed -nE 's/^[[:space:]]*chat_wait_ms:[[:space:]]*([0-9]+).*/\1/p' "$cfg" | tail -n 1)
    fi
fi
chat_wait_ms="${chat_wait_ms:-15000}"
ttfb_limit=$((chat_wait_ms / 1000 + 5))

curl -fsS --max-time 5 "$LOOPD_URL/healthz" >/dev/null \
    || die "loopd not healthy at $LOOPD_URL/healthz"

# --- (1) submit the build task, wait for a busy slot ---------------------
echo "gate-chat-check: submitting the build task"
task_body=$(jq -n --arg ws "$scratch" '{
    title: "M5.5 gate: chat during a build",
    instructions: "write the numbers 1 to 300, one per line, to gate-chat-count.txt in the working directory using the shell tool (end the command with && wc -l gate-chat-count.txt so it prints something), then read it back",
    workspace: $ws
}')
http_code=$(curl -sS --max-time 15 -o "$tmp/task" -w '%{http_code}' \
    -X POST -H "$auth" -H 'Content-Type: application/json' \
    -d "$task_body" "$LOOPD_URL/v1/tasks") || die "POST /v1/tasks: connection failed"
[ "$http_code" = 201 ] || die "POST /v1/tasks: http $http_code: $(head -c 200 "$tmp/task")"
task_id=$(jq -r '.id' "$tmp/task")
{ [ -n "$task_id" ] && [ "$task_id" != "null" ]; } || die "POST /v1/tasks: no id in response"
echo "gate-chat-check: task $task_id submitted"

echo "gate-chat-check: waiting for a slot to go busy (120 s cap)"
deadline=$(( $(date +%s) + 120 ))
busy=0
while :; do
    if curl -fsS --max-time 10 -H "$auth" "$LOOPD_URL/v1/overview" -o "$tmp/ov" 2>/dev/null; then
        if jq -e '[.slots[] | select(.job != null and .job != "")] | length > 0' \
            "$tmp/ov" >/dev/null 2>&1; then
            busy=1
            break
        fi
    fi
    [ "$(date +%s)" -lt "$deadline" ] || break
    sleep 2
done
[ "$busy" = 1 ] || die "no slot busy 120 s after submitting the build task"

# --- (2) chat while the build runs, with timing --------------------------
echo "gate-chat-check: chatting while the build runs"
curl -fsS --max-time 10 "$LOOPD_URL/metrics" -o "$tmp/metrics_pre" \
    || die "GET /metrics (before the chat) failed"

times=$(curl -sS -N --max-time 120 -o "$tmp/chat_stream" \
    -w '%{time_starttransfer} %{time_total} %{http_code}' \
    -X POST -H "$auth" -H 'Content-Type: application/json' \
    -d '{"messages":[{"role":"user","content":"Reply with the single word pong."}],"stream":true}' \
    "$LOOPD_URL/v1/chat") || die "POST /v1/chat: connection failed: $times"
read -r ttfb total http_code <<<"$times"
[ "$http_code" = 200 ] || die "POST /v1/chat: http $http_code: $(head -c 200 "$tmp/chat_stream")"

if grep -q '"error"' "$tmp/chat_stream" 2>/dev/null; then
    die "chat stream error: $(grep -m 1 '"error"' "$tmp/chat_stream" | head -c 200)"
fi
reply=$(sed -n 's/^data: //p' "$tmp/chat_stream" \
    | grep -v '^\[DONE\]$' \
    | jq -r 'if type == "object" then (.choices[0].delta.content // empty) else empty end' \
    | tr -d '\r\n') || die "chat stream: no usable content chunks"

# --- (3) the reply must say pong -----------------------------------------
pong=0
if printf '%s' "$reply" | grep -qi 'pong'; then
    pong=1
fi

# --- (4) wait for the build to finish, check status and messages ---------
echo "gate-chat-check: waiting for the build to finish (5 min cap)"
deadline=$(( $(date +%s) + 300 ))
while :; do
    if curl -fsS --max-time 10 -H "$auth" "$LOOPD_URL/v1/tasks/$task_id" -o "$tmp/task_state" 2>/dev/null; then
        build_status=$(jq -r '.job.status // empty' "$tmp/task_state")
        case "$build_status" in
            done | failed | skipped | parked) break ;;
        esac
    fi
    [ "$(date +%s)" -lt "$deadline" ] || break
    sleep 5
done

curl -fsS --max-time 10 -H "$auth" "$LOOPD_URL/v1/tasks/$task_id/messages" -o "$tmp/task_msgs" \
    || die "GET /v1/tasks/$task_id/messages failed"
build_ticks=$(jq '[.[] | select(.role == "assistant")] | length' "$tmp/task_msgs")
note_found=0
if jq -e '[.[] | select((.content | tostring) | contains("[runtime] your last reply could not be used"))] | length > 0' \
    "$tmp/task_msgs" >/dev/null 2>&1; then
    note_found=1
fi

# --- (5) the chat metrics --------------------------------------------------
curl -fsS --max-time 10 "$LOOPD_URL/metrics" -o "$tmp/metrics" \
    || die "GET /metrics failed"
preempt_val() { awk '/^jarvis_loop_chat_preempt_total / { v = $2 } END { print v + 0 }' "$1"; }
preempt_delta=$(( $(preempt_val "$tmp/metrics") - $(preempt_val "$tmp/metrics_pre") ))
if [ "$preempt_delta" -lt 0 ]; then
    preempt_delta=0
fi
preempted=0
if [ "$preempt_delta" -ge 1 ]; then
    preempted=1
fi

# --- the numbers, the criteria, the verdict -------------------------------
ttfb_ok=0
if awk -v a="$ttfb" -v b="$ttfb_limit" 'BEGIN { exit !(a + 0 < b + 0) }'; then
    ttfb_ok=1
fi
build_ok=0
if [ "$build_status" = "done" ]; then
    build_ok=1
fi
no_note_ok=0
if [ "$note_found" -eq 0 ]; then
    no_note_ok=1
fi
overall=1
if [ "$pong" -ne 1 ] || [ "$ttfb_ok" -ne 1 ] || [ "$build_ok" -ne 1 ] || [ "$no_note_ok" -ne 1 ]; then
    overall=0
fi
pf() { if [ "$1" -eq 1 ]; then echo PASS; else echo FAIL; fi; }

echo
echo "=== M5.5 gate: a chat during a build ==="
echo "loopd:              $LOOPD_URL"
echo "chat_wait_ms:       $chat_wait_ms (ttfb limit ${ttfb_limit}s)"
echo
printf '%-20s %s\n' 'chat_ttfb_s' "$ttfb"
printf '%-20s %s\n' 'chat_total_s' "$total"
printf '%-20s %s\n' 'build_final_status' "${build_status:-unknown}"
printf '%-20s %s\n' 'build_ticks' "$build_ticks"
printf '%-20s %s\n' 'preempted' "$preempted"
echo
echo "chat metrics:"
{ grep -E '^jarvis_loop_chat_(total|preempt_total) ' "$tmp/metrics" || true; } | sed 's/^/  /'
echo
printf '%-36s %s\n' 'reply contains pong' "$(pf "$pong")"
printf '%-36s %s\n' "ttfb under ${ttfb_limit}s" "$(pf "$ttfb_ok")"
printf '%-36s %s\n' 'build finished done' "$(pf "$build_ok")"
printf '%-36s %s\n' 'no preemption note in messages' "$(pf "$no_note_ok")"
echo
if [ "$overall" -eq 1 ]; then
    echo "M5.5 gate: PASS"
    exit 0
fi
echo "M5.5 gate: FAIL"
exit 1
