#!/usr/bin/env bash
# queue-gate.sh — M5.6q gate: queue order, hold, reorder and priority, proven
# against a REAL loopd from INSIDE the loopd container, with numbers.
#
# WHAT THIS GATE NEEDS (read before running)
#   1. A loopd build that serves the queue API — cards m5-6g (GET /v1/queue),
#      m5-6i (POST/DELETE /v1/queue/order) and m5-6j (the /hold, /release,
#      /priority and /cancel writes). A build older than m5-6g answers 404 to
#      /v1/queue and this gate exits 2 without touching anything.
#   2. An IDLE queue at start: no ready loop jobs. The gate creates three
#      synthetic tasks (gate-a, gate-b, gate-c) and every position assertion
#      is only deterministic when they are the sole ready loop jobs. If the
#      queue is not idle, the gate exits 2 "cannot run" and touches nothing.
#   3. The loop must not consume those tasks while they sit ready. There is no
#      loop "pause"; instead the gate relies on card ELR-118 — until M5 the
#      loop and agent-run share slot 0, so while a live LOCAL round runs,
#      loopd claims and ticks nothing and the tasks stay ready. Run the gate
#      from inside a live local round (or with the engine unreachable). The
#      three tasks' instructions are a no-op wait, so even an unexpected tick
#      is harmless, and step 7 cancels them regardless.
#   4. The bearer token, read from the mounted token file. It is used only in
#      the Authorization header and is never printed.
#
# MODES
#   queue-gate.sh            run the full gate against the live loopd
#   queue-gate.sh --selftest run the JSON/HTML assertions against canned
#                            responses, with no daemon, then print
#                            "selftest: PASS" (the acceptance check)
#
# OUTPUT / EXIT
#   Each step prints "ok <step>" on success. On the first failure a step
#   prints "FAIL <step>: <why>" and the gate exits 1. A precondition that is
#   not met (no token, queue not idle, API not served) prints "cannot run:
#   <why>" and the gate exits 2. A clean run ends with "queue-gate: PASS"
#   and exit 0. No link this script prints uses localhost.

set -euo pipefail

TOKEN_FILE="${LOOPD_TOKEN_FILE:-/run/loopd/token}"
LOOPD_URL="${LOOPD_URL:-http://127.0.0.1:9110}"
UI_URL="${UI_URL:-http://127.0.0.1:9110/ui/queue}"

# The three tasks' instructions: a no-op wait. Even if the loop ticks one (it
# will not, while a live local round holds slot 0), the tick does nothing and
# step 7 cancels the task anyway.
WAIT_INSTR="queue-gate probe (card m5-6q): do nothing and take no action. Reply with the single word WAIT."

WORK=""
TOKEN=""
HTTP_CODE=""
HTTP_BODY=""
FAILMSG=""
STFAIL=0

cannot_run() { echo "cannot run: $1"; exit 2; }
fail()       { echo "FAIL $1: $2"; exit 1; }

# http METHOD PATH [BODY] — one authenticated call against the loopd API.
# Sets HTTP_CODE and HTTP_BODY; returns 1 when the connection itself fails.
http() {
  local method="$1" path="$2" body="${3-}"
  HTTP_CODE=""; HTTP_BODY=""
  local -a args=(-sS -X "$method" -H "Authorization: Bearer $TOKEN"
                 -o "$WORK/body" -w '%{http_code}')
  if [ -n "$body" ]; then
    args+=(-H 'Content-Type: application/json' --data "$body")
  fi
  local code
  if ! code=$(curl "${args[@]}" "$LOOPD_URL$path" 2>"$WORK/curl.err"); then
    HTTP_BODY="curl error: $(head -c 200 "$WORK/curl.err" 2>/dev/null || true)"
    return 1
  fi
  HTTP_CODE="$code"
  HTTP_BODY=$(cat "$WORK/body" 2>/dev/null || true)
  return 0
}

# --- pure assertions over a GET /v1/queue JSON body (or a page's HTML),
# shared by the live gate and the selftest. Each returns 0 on pass, or 1 with
# FAILMSG set. They make no network calls, so the selftest feeds them canned
# payloads. -------------------------------------------------------------------

# step 2: all three tasks are in the ready queue, each with a non-empty reason.
check_queue_list() { # $1=json $2=idA $3=idB $4=idC
  local json="$1" id present reason
  for id in "$2" "$3" "$4"; do
    present=$(jq --arg id "$id" '[.queue[]|select(.id==$id)]|length' <<<"$json" 2>/dev/null || echo 0)
    if [ "$present" != 1 ]; then FAILMSG="$id is not in the ready queue"; return 1; fi
    reason=$(jq -r --arg id "$id" '.queue[]|select(.id==$id)|.reason//empty' <<<"$json" 2>/dev/null || true)
    if [ -z "$reason" ]; then FAILMSG="$id has an empty reason"; return 1; fi
  done
  return 0
}

# step 3: after pinning [c,a,b] the ready order is exactly c,a,b and c's
# reason starts "pinned at position 1".
check_order_cab() { # $1=json $2=idA $3=idB $4=idC
  local json="$1" A="$2" B="$3" C="$4" p1 p2 p3 creason
  p1=$(jq -r '.queue[0].id' <<<"$json" 2>/dev/null || true)
  p2=$(jq -r '.queue[1].id' <<<"$json" 2>/dev/null || true)
  p3=$(jq -r '.queue[2].id' <<<"$json" 2>/dev/null || true)
  if [ "$p1" != "$C" ]; then FAILMSG="position 1 is '$p1', want '$C'"; return 1; fi
  if [ "$p2" != "$A" ]; then FAILMSG="position 2 is '$p2', want '$A'"; return 1; fi
  if [ "$p3" != "$B" ]; then FAILMSG="position 3 is '$p3', want '$B'"; return 1; fi
  creason=$(jq -r --arg id "$C" '.queue[]|select(.id==$id)|.reason//empty' <<<"$json" 2>/dev/null || true)
  case "$creason" in
    "pinned at position 1"*) : ;;
    *) FAILMSG="'$C' reason does not start with 'pinned at position 1': $creason"; return 1 ;;
  esac
  return 0
}

# step 4a: after holding b it has left the ready queue and is in the backlog
# as kind "held".
check_held() { # $1=json $2=idB
  local json="$1" B="$2" inq held
  inq=$(jq --arg id "$B" '[.queue[]|select(.id==$id)]|length' <<<"$json" 2>/dev/null || echo 0)
  held=$(jq --arg id "$B" '[.backlog[]|select(.id==$id and .kind=="held")]|length' <<<"$json" 2>/dev/null || echo 0)
  if [ "$inq" != 0 ]; then FAILMSG="$B is still in the ready queue after hold"; return 1; fi
  if [ "$held" != 1 ]; then FAILMSG="$B is not in the backlog as kind 'held'"; return 1; fi
  return 0
}

# step 4b: after release, b is back in the ready queue.
check_released() { # $1=json $2=idB
  local json="$1" B="$2" inq
  inq=$(jq --arg id "$B" '[.queue[]|select(.id==$id)]|length' <<<"$json" 2>/dev/null || echo 0)
  if [ "$inq" != 1 ]; then FAILMSG="$B is not back in the ready queue after release"; return 1; fi
  return 0
}

# step 5: after reclassifying gate-a to fix and clearing every pin, gate-a is
# position 1 (fix outranks build) and its reason contains "fix priority".
check_fix_first() { # $1=json $2=idA
  local json="$1" A="$2" first reason
  first=$(jq -r '.queue[0].id' <<<"$json" 2>/dev/null || true)
  if [ "$first" != "$A" ]; then FAILMSG="position 1 is '$first', want '$A' (fix should lead)"; return 1; fi
  reason=$(jq -r --arg id "$A" '.queue[]|select(.id==$id)|.reason//empty' <<<"$json" 2>/dev/null || true)
  case "$reason" in
    *"fix priority"*) : ;;
    *) FAILMSG="gate-a reason lacks 'fix priority': $reason"; return 1 ;;
  esac
  return 0
}

# step 6: the Queue page's HTML names gate-a and shows the Backlog section.
check_ui() { # $1=html
  local html="$1"
  case "$html" in *"gate-a"*) : ;; *) FAILMSG="the Queue page does not contain 'gate-a'"; return 1 ;; esac
  case "$html" in *"Backlog"*) : ;; *) FAILMSG="the Queue page does not contain 'Backlog'"; return 1 ;; esac
  return 0
}

# run_step NAME CHECKFN ARGS... — run one pure assertion and report the step.
run_step() {
  local name="$1"; shift
  local rc=0
  "$@" || rc=1
  if [ "$rc" -ne 0 ]; then fail "$name" "${FAILMSG:-assertion failed}"; fi
  echo "ok $name"
}

# The live gate: precondition, then the seven steps against the running loopd.
live() {
  WORK=$(mktemp -d "${TMPDIR:-/tmp}/queue-gate.XXXXXX") || { echo "cannot run: cannot create a temp dir"; exit 2; }
  trap 'rm -rf "$WORK"' EXIT

  if [ ! -r "$TOKEN_FILE" ]; then cannot_run "token file not readable at $TOKEN_FILE"; fi
  TOKEN=$(head -n1 "$TOKEN_FILE" 2>/dev/null || true)
  if [ -z "$TOKEN" ]; then cannot_run "token file is empty at $TOKEN_FILE"; fi

  # Precondition: the daemon serves /v1/queue and the queue is idle.
  if ! http GET /v1/queue; then cannot_run "cannot reach the loopd API"; fi
  case "$HTTP_CODE" in
    200) : ;;
    404) cannot_run "/v1/queue is not served by this loopd build (needs card m5-6g)" ;;
    *)   cannot_run "GET /v1/queue answered HTTP $HTTP_CODE" ;;
  esac
  local qcount
  qcount=$(jq '.queue|length' <<<"$HTTP_BODY" 2>/dev/null || echo -1)
  if [ "$qcount" != 0 ]; then
    cannot_run "queue is not idle: $qcount ready loop job(s) are already queued"
  fi

  # step 1: create the three tasks (driver loop, class build).
  local -a IDS=()
  local t body id
  for t in gate-a gate-b gate-c; do
    body=$(jq -n --arg t "$t" --arg i "$WAIT_INSTR" '{title:$t, instructions:$i}')
    if ! http POST /v1/tasks "$body"; then fail "create $t" "cannot reach the loopd API"; fi
    case "$HTTP_CODE" in
      201) : ;;
      *)   fail "create $t" "POST /v1/tasks answered HTTP $HTTP_CODE" ;;
    esac
    id=$(jq -r '.id//empty' <<<"$HTTP_BODY" 2>/dev/null || true)
    if [ -z "$id" ]; then fail "create $t" "the response has no id"; fi
    IDS+=("$id")
  done
  local A="${IDS[0]}" B="${IDS[1]}" C="${IDS[2]}"
  echo "ok create"

  # step 2: all three are in the ready queue with a non-empty reason.
  if ! http GET /v1/queue; then fail "queue-list" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 200 ] || fail "queue-list" "GET /v1/queue answered HTTP $HTTP_CODE"
  run_step queue-list check_queue_list "$HTTP_BODY" "$A" "$B" "$C"

  # step 3: pin the order [c,a,b]; the queue shows c,a,b and c is pinned first.
  local orderbody
  orderbody=$(jq -n --arg c "$C" --arg a "$A" --arg b "$B" '{ids:[$c,$a,$b]}')
  if ! http POST /v1/queue/order "$orderbody"; then fail "queue-order" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 204 ] || fail "queue-order" "POST /v1/queue/order answered HTTP $HTTP_CODE"
  if ! http GET /v1/queue; then fail "queue-order" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 200 ] || fail "queue-order" "GET /v1/queue answered HTTP $HTTP_CODE"
  run_step queue-order check_order_cab "$HTTP_BODY" "$A" "$B" "$C"

  # step 4a: hold b — it leaves the queue and appears in the backlog as held.
  if ! http POST "/v1/tasks/$B/hold" '{"reason":"queue-gate probe (m5-6q)"}'; then fail "hold" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 204 ] || fail "hold" "POST hold answered HTTP $HTTP_CODE"
  if ! http GET /v1/queue; then fail "hold" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 200 ] || fail "hold" "GET /v1/queue answered HTTP $HTTP_CODE"
  run_step hold check_held "$HTTP_BODY" "$B"

  # step 4b: release b — it is back in the queue.
  if ! http POST "/v1/tasks/$B/release"; then fail "release" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 204 ] || fail "release" "POST release answered HTTP $HTTP_CODE"
  if ! http GET /v1/queue; then fail "release" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 200 ] || fail "release" "GET /v1/queue answered HTTP $HTTP_CODE"
  run_step release check_released "$HTTP_BODY" "$B"

  # step 5: reclassify gate-a to fix and clear every pin — gate-a leads.
  if ! http POST "/v1/tasks/$A/priority" '{"class":"fix"}'; then fail "priority" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 204 ] || fail "priority" "POST priority answered HTTP $HTTP_CODE"
  if ! http DELETE /v1/queue/order; then fail "priority" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 204 ] || fail "priority" "DELETE /v1/queue/order answered HTTP $HTTP_CODE"
  if ! http GET /v1/queue; then fail "priority" "cannot reach the loopd API"; fi
  [ "$HTTP_CODE" = 200 ] || fail "priority" "GET /v1/queue answered HTTP $HTTP_CODE"
  run_step priority check_fix_first "$HTTP_BODY" "$A"

  # step 6: the Queue page shows gate-a and the Backlog section. The page is
  # loopback-only, so fetch it from inside the container (UI_URL defaults to
  # the in-container loopback address).
  local html
  if ! html=$(curl -sS "$UI_URL" 2>"$WORK/ui.err"); then
    fail "ui" "could not fetch the Queue page: $(head -c 160 "$WORK/ui.err" 2>/dev/null || true)"
  fi
  run_step ui check_ui "$html"

  # step 7: cancel the three tasks.
  local x
  for x in "$A" "$B" "$C"; do
    if ! http POST "/v1/tasks/$x/cancel"; then fail "cancel" "cannot reach the loopd API"; fi
    case "$HTTP_CODE" in
      2??) : ;;
      *)   fail "cancel" "cancel $x answered HTTP $HTTP_CODE" ;;
    esac
  done
  echo "ok cancel"

  echo "queue-gate: PASS"
}

# --- selftest: run the assertions against canned responses, no daemon. -----

# expect_pass NAME CHECKFN ARGS... — the check must return 0 on the payload.
expect_pass() {
  local name="$1"; shift
  local rc=0
  "$@" || rc=1
  if [ "$rc" -ne 0 ]; then echo "selftest: '$name' should pass but failed: ${FAILMSG:-}"; STFAIL=$((STFAIL+1)); fi
}
# expect_fail NAME CHECKFN ARGS... — the check must return 1 on the payload.
expect_fail() {
  local name="$1"; shift
  local rc=0
  "$@" || rc=1
  if [ "$rc" -eq 0 ]; then echo "selftest: '$name' should fail but passed"; STFAIL=$((STFAIL+1)); fi
}

selftest() {
  local A=id-a B=id-b C=id-c

  # Canned GET /v1/queue bodies, one per step, in the correct end-state.
  local q_list='{"queue":[
    {"id":"id-a","position":1,"class":"build","reason":"build priority 50; first in line; starts now"},
    {"id":"id-b","position":2,"class":"build","reason":"build priority 50; behind id-a: tie broken by id; starts now"},
    {"id":"id-c","position":3,"class":"build","reason":"build priority 50; behind id-b: tie broken by id; waits for a free slot"}],
    "backlog":[]}'
  local q_order='{"queue":[
    {"id":"id-c","position":1,"class":"build","reason":"pinned at position 1; first in line; starts now"},
    {"id":"id-a","position":2,"class":"build","reason":"pinned at position 2; behind id-c: pinned ahead; starts now"},
    {"id":"id-b","position":3,"class":"build","reason":"pinned at position 3; behind id-a: pinned earlier; waits for a free slot"}],
    "backlog":[]}'
  local q_held='{"queue":[
    {"id":"id-c","position":1,"class":"build","reason":"pinned at position 1; first in line; starts now"},
    {"id":"id-a","position":2,"class":"build","reason":"pinned at position 2; behind id-c: pinned ahead; starts now"}],
    "backlog":[{"id":"id-b","title":"gate-b","class":"build","kind":"held","reason":"held by you: queue-gate probe","since":""}]}'
  local q_released='{"queue":[
    {"id":"id-c","position":1,"class":"build","reason":"pinned at position 1; first in line; starts now"},
    {"id":"id-a","position":2,"class":"build","reason":"pinned at position 2; behind id-c: pinned ahead; starts now"},
    {"id":"id-b","position":3,"class":"build","reason":"build priority 50; behind id-a: pinned ahead; waits for a free slot"}],
    "backlog":[]}'
  local q_fix='{"queue":[
    {"id":"id-a","position":1,"class":"fix","reason":"fix priority 70; first in line; starts now"},
    {"id":"id-c","position":2,"class":"build","reason":"build priority 50; behind id-a: higher priority; starts now"},
    {"id":"id-b","position":3,"class":"build","reason":"build priority 50; behind id-c: tie broken by id; waits for a free slot"}],
    "backlog":[]}'
  local ui_html='<!doctype html><title>queue</title><main><section id="queue"><h2>Queue (3)</h2><tr data-id="id-a"><td class="mono">id-a &mdash; gate-a</td></tr></section><section id="backlog"><h2>Backlog (0)</h2></section></main>'

  # Each assertion passes on its canned, correct response.
  expect_pass "queue-list" check_queue_list "$q_list" "$A" "$B" "$C"
  expect_pass "queue-order" check_order_cab "$q_order" "$A" "$B" "$C"
  expect_pass "hold" check_held "$q_held" "$B"
  expect_pass "release" check_released "$q_released" "$B"
  expect_pass "priority" check_fix_first "$q_fix" "$A"
  expect_pass "ui" check_ui "$ui_html"

  # And each fails on a deliberately broken response — proving the assertions
  # discriminate rather than passing vacuously.
  local q_missing_b='{"queue":[
    {"id":"id-a","position":1,"class":"build","reason":"build priority 50; first in line; starts now"},
    {"id":"id-c","position":2,"class":"build","reason":"build priority 50; behind id-a: higher priority; starts now"}],
    "backlog":[]}'
  local q_wrong_first='{"queue":[
    {"id":"id-b","position":1,"class":"build","reason":"pinned at position 1; first in line; starts now"},
    {"id":"id-a","position":2,"class":"build","reason":"pinned at position 2; behind id-b: pinned ahead; starts now"},
    {"id":"id-c","position":3,"class":"build","reason":"pinned at position 3; behind id-a: pinned earlier; waits for a free slot"}],
    "backlog":[]}'
  local q_no_fix='{"queue":[
    {"id":"id-b","position":1,"class":"build","reason":"build priority 50; first in line; starts now"},
    {"id":"id-a","position":2,"class":"build","reason":"build priority 50; behind id-b: tie broken by id; starts now"}],
    "backlog":[]}'
  local ui_no_backlog='<!doctype html><title>queue</title><main><section id="queue"><h2>Queue (1)</h2><tr data-id="id-a"><td class="mono">id-a &mdash; gate-a</td></tr></section></main>'

  expect_fail "queue-list (id-b missing)" check_queue_list "$q_missing_b" "$A" "$B" "$C"
  expect_fail "queue-order (wrong first)" check_order_cab "$q_wrong_first" "$A" "$B" "$C"
  expect_fail "hold (b still queued)" check_held "$q_released" "$B"
  expect_fail "priority (no fix first)" check_fix_first "$q_no_fix" "$A"
  expect_fail "ui (no Backlog)" check_ui "$ui_no_backlog"

  if [ "$STFAIL" -ne 0 ]; then
    echo "selftest: FAIL ($STFAIL assertion(s) behaved wrongly)"
    exit 1
  fi
  echo "selftest: PASS"
}

main() {
  case "${1:-}" in
    --selftest) selftest ;;
    "" | run)   live ;;
    *)          echo "usage: $0 [--selftest]" >&2; exit 64 ;;
  esac
}
main "$@"
