#!/usr/bin/env bash
# suspend-gate.sh — M6.2n gate: suspend and resume on a running loopd,
# proven against a REAL loopd WITHOUT stopping the brain.
#
# WHAT THIS GATE NEEDS (read before running)
#   1. A loopd build that serves the model routes — cards m6-2i (POST
#      /v1/models/{id}/suspend), m6-2j (POST /v1/models/{id}/resume and
#      GET /v1/models/{id}/state) and m6-2k (served through the loop).
#      A build older than m6-2j answers 404 to /v1/models/<id>/state and
#      the gate exits 2 "cannot run" without touching anything.
#   2. The model must NOT already be suspended: while it is suspended
#      the loop starts no tick (docs/runtime/suspend.md), so the probe
#      job could never run and the gate could prove nothing. The gate
#      checks the state first and exits 2 when the marker is set.
#   3. The loop must be able to claim: slot 0 is shared with agent-run
#      (card ELR-118) — while a live LOCAL round runs, the loop claims
#      nothing and starts no tick, so step 2 waits for that round. Run
#      the gate when no local round is in flight (from the loopd
#      container, or a terminal between rounds). The gate never stops,
#      starts or restarts any container or engine.
#   4. The bearer token, read from the mounted token file — the same
#      place scripts/queue-gate.sh reads it ($LOOPD_TOKEN_FILE, default
#      /run/loopd/token). It is used only in the Authorization header
#      and is never printed.
#
# WHAT IT DOES
#   Submits one synthetic loop job whose instruction is a 30-second
#   shell sleep followed by an answer, waits until it is running a tick,
#   then, one PASS line per step:
#     POST /v1/models/brain/suspend {"grace_ms":1000}   → 200
#     GET  /v1/models/brain/state                       → suspended true
#     GET  /v1/tasks/<id>                               → status waiting
#                                                          (on the model)
#     POST /v1/models/brain/resume                      → 200; the job
#                                                          leaves
#                                                          waiting/model
#                                                          within 10 s
#     GET  /v1/tasks/<id> until the job reaches done.
#   On the first failure the step prints "FAIL <step>: <why>" and the
#   gate exits 1. The EXIT trap always posts the resume again while the
#   gate left the model suspended, so a failed run never leaves it
#   suspended (the resume is a no-op 200 when the model is already
#   resumed). The probe job (and its task worktree) stays in the store
#   afterwards, like any other loop job.
#
# MODES
#   suspend-gate.sh            run the full gate against the live loopd
#   suspend-gate.sh --check    print the plan and exit 0 — no daemon, no
#                              token, no network (the acceptance check)
#
# OUTPUT / EXIT
#   "PASS <step>" per step; "FAIL <step>: <why>" ends the gate with exit
#   1. A precondition that is not met (no token, build too old, model
#   already suspended) prints "cannot run: <why>" and the gate exits 2.
#   A clean run ends with "suspend-gate: PASS" and exit 0.
#
# ENV
#   LOOPD_URL         (default http://127.0.0.1:9110)
#   LOOPD_TOKEN_FILE  (default /run/loopd/token)
#   GATE_MODEL        (default brain) the model the loop drives
#   GATE_SLEEP        (default 30) seconds the probe job sleeps
#   GATE_RUN_TIMEOUT  (default 300) s to wait for the tick to start
#   GATE_DONE_TIMEOUT (default 180) s to wait for the job to reach done

set -u

LOOPD_URL="${LOOPD_URL:-http://127.0.0.1:9110}"
TOKEN_FILE="${LOOPD_TOKEN_FILE:-/run/loopd/token}"
MODEL="${GATE_MODEL:-brain}"
SLEEP_SECONDS="${GATE_SLEEP:-30}"
RUN_TIMEOUT="${GATE_RUN_TIMEOUT:-300}"
DONE_TIMEOUT="${GATE_DONE_TIMEOUT:-180}"
LEAVE_TIMEOUT=10   # the card: the job leaves waiting/model within 10 s

PROBE_TITLE="suspend-gate probe (card m6-2n)"
PROBE_INSTR="suspend-gate probe (card m6-2n): run the shell command 'sleep ${SLEEP_SECONDS}' (one tool call), wait for it to finish, then reply with the single word SLEPT. Do nothing else."

TOKEN=""
WORK=""
TASK_ID=""
SUSPENDED=0
HTTP_CODE=""
HTTP_BODY=""

cannot_run() { echo "cannot run: $1"; exit 2; }
fail()       { echo "FAIL $1: $2"; exit 1; }

# cleanup — the safety net: a failed run must never leave the model
# suspended. While SUSPENDED is 1 (a suspend answered 200 and no resume
# has answered 200 since) the trap posts the resume again; the API
# answers a no-op 200 when the model is already resumed.
cleanup() {
  if [ "$SUSPENDED" = 1 ] && [ -n "$TOKEN" ] && [ -n "$WORK" ]; then
    local code
    code=$(curl -sS -X POST -H "Authorization: Bearer $TOKEN" \
               -o "$WORK/resume.out" -w '%{http_code}' \
               "$LOOPD_URL/v1/models/$MODEL/resume" 2>"$WORK/curl.err" || true)
    if [ "$code" != 200 ]; then
      echo "suspend-gate: WARNING: safety resume failed (HTTP ${code:-000}); the model may still be suspended" >&2
    fi
  fi
  [ -n "$WORK" ] && rm -rf "$WORK"
}
trap cleanup EXIT
# route the fatal signals through exit so the EXIT trap (and the safety
# resume) runs on Ctrl-C and kill, not just on the gate's own exit 1.
trap 'exit 1' INT TERM HUP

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

# job_status — GET /v1/tasks/$TASK_ID and leave the job's status in
# JOB_STATUS (and its wait_reason in WAIT_REASON) for the caller.
# Returns 1 when the call itself failed (the last seen values are left
# as they were).
job_status() {
  if ! http GET "/v1/tasks/$TASK_ID"; then return 1; fi
  if [ "$HTTP_CODE" != 200 ]; then return 1; fi
  JOB_STATUS=$(jq -r '.job.status//empty' <<<"$HTTP_BODY" 2>/dev/null || true)
  WAIT_REASON=$(jq -r '.job.wait_reason//empty' <<<"$HTTP_BODY" 2>/dev/null || true)
  return 0
}
JOB_STATUS=""
WAIT_REASON=""

# check — the --check mode: print the plan and exit 0 (no daemon, no
# token, no network).
check() {
  cat <<EOF
suspend-gate: plan (nothing is done; --check prints the plan and exits 0)
  loopd:   $LOOPD_URL   (LOOPD_URL)
  token:   $TOKEN_FILE   (LOOPD_TOKEN_FILE)
  model:   $MODEL   (GATE_MODEL)
  1. submit       POST /v1/tasks — one probe loop job: run a ${SLEEP_SECONDS}-second shell sleep, then answer
  2. tick-running GET /v1/tasks/<id> until status "running" — a tick is in flight — up to ${RUN_TIMEOUT} s
  3. suspend      POST /v1/models/$MODEL/suspend {"grace_ms":1000} — expect 200
  4. verify-suspended GET /v1/models/$MODEL/state → suspended true, and GET /v1/tasks/<id> → status waiting on the model
  5. resume       POST /v1/models/$MODEL/resume — expect 200; the job leaves waiting/model within ${LEAVE_TIMEOUT} s
  6. done         GET /v1/tasks/<id> until status "done" — up to ${DONE_TIMEOUT} s
  safety:     the EXIT trap posts the resume again while the model is suspended, so a failed run never leaves it suspended; the gate never stops, starts or restarts any container or engine
EOF
  exit 0
}

# The live gate: precondition, then the six steps against the running
# loopd.
live() {
  WORK=$(mktemp -d "${TMPDIR:-/tmp}/suspend-gate.XXXXXX") || cannot_run "cannot create a temp dir"

  if [ ! -r "$TOKEN_FILE" ]; then cannot_run "token file not readable at $TOKEN_FILE"; fi
  TOKEN=$(head -n1 "$TOKEN_FILE" 2>/dev/null || true)
  if [ -z "$TOKEN" ]; then cannot_run "token file is empty at $TOKEN_FILE"; fi

  # Precondition: the build serves the model routes and the model is not
  # already suspended. Unreachable daemon → a FAIL line (exit 1); a 404
  # or an already-suspended model → cannot run (exit 2).
  if ! http GET "/v1/models/$MODEL/state"; then
    fail "precheck" "cannot reach the loopd API at $LOOPD_URL: $HTTP_BODY"
  fi
  case "$HTTP_CODE" in
    200) : ;;
    404) cannot_run "/v1/models/$MODEL/state is not served by this loopd build (needs cards m6-2i/m6-2j)" ;;
    *)   cannot_run "GET /v1/models/$MODEL/state answered HTTP $HTTP_CODE" ;;
  esac
  local sus
  sus=$(jq -r '.suspended//false' <<<"$HTTP_BODY" 2>/dev/null || echo "false")
  if [ "$sus" = "true" ]; then
    cannot_run "model $MODEL is already suspended — the loop ticks nothing while it is suspended; resume it first"
  fi

  # step 1: submit the probe loop job.
  local body
  body=$(jq -n --arg t "$PROBE_TITLE" --arg i "$PROBE_INSTR" '{title:$t, instructions:$i}')
  if ! http POST /v1/tasks "$body"; then
    fail "submit" "cannot reach the loopd API at $LOOPD_URL: $HTTP_BODY"
  fi
  case "$HTTP_CODE" in
    201) : ;;
    *)   fail "submit" "POST /v1/tasks answered HTTP $HTTP_CODE (body: $(head -c 160 <<<"$HTTP_BODY"))" ;;
  esac
  TASK_ID=$(jq -r '.id//empty' <<<"$HTTP_BODY" 2>/dev/null || true)
  if [ -z "$TASK_ID" ]; then fail "submit" "the response has no id"; fi
  echo "PASS submit"

  # step 2: wait until the job is running a tick (the loop must claim it
  # first; while a live local round holds slot 0, this waits for it).
  local deadline err
  deadline=$(( $(date +%s) + RUN_TIMEOUT ))
  while :; do
    job_status || true
    if [ "$JOB_STATUS" = "running" ]; then echo "PASS tick-running"; break; fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "tick-running" "the job did not reach status running within ${RUN_TIMEOUT} s (last status: ${JOB_STATUS:-unreachable})"
    fi
    sleep 2
  done

  # step 3: suspend the model with a 1 s grace — the tick in flight is
  # preempted and the probe job parks on the model.
  if ! http POST "/v1/models/$MODEL/suspend" '{"grace_ms":1000}'; then
    fail "suspend" "cannot reach the loopd API at $LOOPD_URL: $HTTP_BODY"
  fi
  case "$HTTP_CODE" in
    200) SUSPENDED=1 ;;
    *)   fail "suspend" "POST /v1/models/$MODEL/suspend answered HTTP $HTTP_CODE (body: $(head -c 160 <<<"$HTTP_BODY"))" ;;
  esac
  echo "PASS suspend"

  # step 4: the model is suspended and the probe job waits on it.
  if ! http GET "/v1/models/$MODEL/state"; then
    fail "verify-suspended" "cannot reach the loopd API at $LOOPD_URL: $HTTP_BODY"
  fi
  if [ "$HTTP_CODE" != 200 ]; then
    fail "verify-suspended" "GET /v1/models/$MODEL/state answered HTTP $HTTP_CODE"
  fi
  sus=$(jq -r '.suspended//false' <<<"$HTTP_BODY" 2>/dev/null || echo "false")
  if [ "$sus" != "true" ]; then
    fail "verify-suspended" "GET /v1/models/$MODEL/state says suspended=$sus, want true"
  fi
  if ! job_status; then
    fail "verify-suspended" "cannot read /v1/tasks/$TASK_ID (HTTP ${HTTP_CODE:-unreachable})"
  fi
  if [ "$JOB_STATUS" != "waiting" ]; then
    fail "verify-suspended" "the job's status is '$JOB_STATUS', want waiting"
  fi
  if [ "$WAIT_REASON" != "model" ]; then
    fail "verify-suspended" "the job waits with reason '$WAIT_REASON', want 'model'"
  fi
  echo "PASS verify-suspended"

  # step 5: resume — 200, and the job leaves waiting/model within 10 s.
  if ! http POST "/v1/models/$MODEL/resume"; then
    fail "resume" "cannot reach the loopd API at $LOOPD_URL: $HTTP_BODY"
  fi
  if [ "$HTTP_CODE" != 200 ]; then
    fail "resume" "POST /v1/models/$MODEL/resume answered HTTP $HTTP_CODE (body: $(head -c 160 <<<"$HTTP_BODY"))"
  fi
  SUSPENDED=0
  deadline=$(( $(date +%s) + LEAVE_TIMEOUT ))
  while :; do
    job_status || true
    if { [ -n "$JOB_STATUS" ] && [ "$JOB_STATUS" != "waiting" ]; } || [ "$WAIT_REASON" != "model" ]; then
      echo "PASS resume"
      break
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "resume" "the job is still waiting on the model ${LEAVE_TIMEOUT} s after the resume (last status: ${JOB_STATUS:-unreachable})"
    fi
    sleep 1
  done

  # step 6: the probe job runs its sleep, answers, and reaches done.
  deadline=$(( $(date +%s) + DONE_TIMEOUT ))
  while :; do
    if job_status; then
      if [ "$JOB_STATUS" = "done" ]; then echo "PASS done"; break; fi
      if [ "$JOB_STATUS" = "failed" ]; then
        err=$(jq -r '.job.error//empty' <<<"$HTTP_BODY" 2>/dev/null || true)
        fail "done" "the job failed instead of reaching done: ${err:-no error recorded}"
      fi
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail "done" "the job did not reach done within ${DONE_TIMEOUT} s (last status: ${JOB_STATUS:-unreachable})"
    fi
    sleep 2
  done

  echo "suspend-gate: PASS"
}

main() {
  case "${1:-}" in
    --check) check ;;
    "" | run) live ;;
    *)        echo "usage: $0 [--check]" >&2; exit 64 ;;
  esac
}
main "$@"
