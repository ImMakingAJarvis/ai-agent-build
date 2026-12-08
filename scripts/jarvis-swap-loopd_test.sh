#!/usr/bin/env bash
# jarvis-swap-loopd_test.sh — unit test for jarvis-swap's loopd_call
# (card M6.3c, the shell half of the swap bracket). A python3
# http.server stub answers by a path-and-header table — 200 on the good
# token, 401 on a bad one, 504 for the model 'busy', 404 for 'nomodel' —
# and the test sources jarvis-swap with JARVIS_SWAP_SOURCE_ONLY=1, then
# checks the return codes, that {"grace_ms":0} arrived for
# `loopd_call suspend 0`, that the token never reaches the log, and that
# a dead port and a missing token file degrade to 0.
set -u

REPO="$(cd "$(dirname "$0")/.." && pwd)"
SWAP_SRC="$REPO/scripts/jarvis-swap"

WORK=$(mktemp -d)
STUB_PID=""
cleanup() {
  [[ -n "$STUB_PID" ]] && kill "$STUB_PID" 2>/dev/null
  rm -rf "$WORK"
}
trap cleanup EXIT

TOKEN="swap-loopd-test-$$-$(date +%s)"
TOKEN_FILE="$WORK/token"
printf '%s' "$TOKEN" > "$TOKEN_FILE"
chmod 600 "$TOKEN_FILE"
RECORD="$WORK/requests.tsv"
: > "$RECORD"

pick_port() {
  python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}
STUB_PORT=$(pick_port)
DEAD_PORT=$(pick_port)
[[ "$DEAD_PORT" == "$STUB_PORT" ]] && DEAD_PORT=$(( STUB_PORT + 1 ))

cat > "$WORK/stub.py" <<'PYEOF'
import http.server
import sys

port = int(sys.argv[1])
good = sys.argv[2]
record = sys.argv[3]

class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n).decode("utf-8", "replace") if n else ""
        auth = self.headers.get("Authorization", "")
        with open(record, "a") as f:
            f.write("\t".join([self.path, auth, body]) + "\n")
        if "nomodel" in self.path:
            code, resp = 404, '{"error":"not found"}'
        elif "busy" in self.path:
            code, resp = 504, '{"error":"loop: tick did not stop"}'
        elif auth == "Bearer " + good:
            code, resp = 200, '{"parked":[],"preempted":"","snapshots":[]}'
        else:
            code, resp = 401, '{"error":"unauthorized"}'
        data = resp.encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass

http.server.HTTPServer(("127.0.0.1", port), H).serve_forever()
PYEOF

python3 "$WORK/stub.py" "$STUB_PORT" "$TOKEN" "$RECORD" >/dev/null 2>&1 &
STUB_PID=$!
up=0
for _ in $(seq 1 100); do
  if timeout 1 bash -c "exec 3<>/dev/tcp/127.0.0.1/$STUB_PORT" 2>/dev/null; then
    up=1
    break
  fi
  sleep 0.05
done
if [[ "$up" != 1 ]]; then
  echo "FAIL: stub server did not start on port $STUB_PORT"
  exit 1
fi

# Source the script for its functions; the source-only guard (card M6.3c)
# stops it before the command dispatch.
export JARVIS_SWAP_SOURCE_ONLY=1
export SWAP_LOOPD_URL="http://127.0.0.1:$STUB_PORT"
export SWAP_LOOPD_TOKEN_FILE="$TOKEN_FILE"
. "$SWAP_SRC"
# A private state dir and log, not the real swap log.
STATE="$WORK/state"
mkdir -p "$STATE"
LOG="$STATE/swap.log"
: > "$LOG"

FAILS=0
OUTLOG="$WORK/outputs.log"
: > "$OUTLOG"

check_rc() { # check_rc <name> <want> <got>
  if [[ "$2" == "$3" ]]; then
    echo "PASS: $1 (rc=$3)"
  else
    echo "FAIL: $1 (want rc=$2, got rc=$3)"
    FAILS=$(( FAILS + 1 ))
  fi
}

# 1. suspend 0 with the good token: rc 0, the code is printed, and the
#    request carried the body {"grace_ms":0}.
out=$(loopd_call suspend 0); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "suspend 0, good token" 0 "$rc"
if [[ "$(head -1 <<< "$out")" == "200" ]]; then
  echo "PASS: HTTP code printed (200)"
else
  echo "FAIL: HTTP code not printed (first line: $(head -1 <<< "$out"))"
  FAILS=$(( FAILS + 1 ))
fi
sent=$(awk -F'\t' '$1 == "/v1/models/brain/suspend" {print $3}' "$RECORD" | tail -1)
if [[ "$sent" == '{"grace_ms":0}' ]]; then
  echo 'PASS: body {"grace_ms":0} arrived'
else
  echo "FAIL: body {\"grace_ms\":0} did not arrive (got: ${sent:-nothing})"
  FAILS=$(( FAILS + 1 ))
fi

# 2. resume with the good token: rc 0, 200, and no body on the wire.
out=$(loopd_call resume); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "resume, good token" 0 "$rc"
res_body=$(awk -F'\t' '$1 == "/v1/models/brain/resume" {print $3}' "$RECORD" | tail -1)
if [[ -z "$res_body" ]]; then
  echo "PASS: resume sent no body"
else
  echo "FAIL: resume sent a body (${res_body})"
  FAILS=$(( FAILS + 1 ))
fi

# 3. A bad token: 401 -> rc 1.
BAD_TOKEN_FILE="$WORK/token-bad"
printf 'wrong-token' > "$BAD_TOKEN_FILE"
LOOPD_TOKEN_FILE="$BAD_TOKEN_FILE"
out=$(loopd_call resume); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "resume, bad token (401)" 1 "$rc"
LOOPD_TOKEN_FILE="$TOKEN_FILE"

# 4. The model 'busy': 504 -> rc 1.
BRAIN_MODEL_ID=busy
out=$(loopd_call suspend); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "suspend, model busy (504)" 1 "$rc"
BRAIN_MODEL_ID=brain

# 5. The model 'nomodel': 404 -> rc 0 (same as unreachable).
BRAIN_MODEL_ID=nomodel
out=$(loopd_call resume); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "resume, model nomodel (404)" 0 "$rc"
BRAIN_MODEL_ID=brain

# 6. A dead port: rc 0 (loopd is optional).
LOOPD_URL="http://127.0.0.1:$DEAD_PORT"
out=$(loopd_call resume); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "dead port" 0 "$rc"
LOOPD_URL="http://127.0.0.1:$STUB_PORT"

# 7. A missing token file: rc 0.
LOOPD_TOKEN_FILE="$WORK/no-such-token"
out=$(loopd_call resume); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "missing token file" 0 "$rc"
LOOPD_TOKEN_FILE="$TOKEN_FILE"

# 8. DRY_RUN: logs the would-POST, rc 0, nothing on the wire.
before=$(wc -l < "$RECORD")
DRY_RUN=1
out=$(loopd_call suspend 0); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
DRY_RUN=0
check_rc "DRY_RUN suspend" 0 "$rc"
if grep -q '\[DRY-RUN\] would POST' "$LOG"; then
  echo "PASS: DRY_RUN logged the would-POST"
else
  echo "FAIL: DRY_RUN did not log the would-POST"
  FAILS=$(( FAILS + 1 ))
fi
after=$(wc -l < "$RECORD")
if [[ "$before" == "$after" ]]; then
  echo "PASS: DRY_RUN made no request"
else
  echo "FAIL: DRY_RUN made a request"
  FAILS=$(( FAILS + 1 ))
fi

# 9. The token never reached the log or the printed output.
if ! grep -qF "$TOKEN" "$LOG" && ! grep -qF "$TOKEN" "$OUTLOG"; then
  echo "PASS: token absent from log and output"
else
  echo "FAIL: token leaked into the log or output"
  FAILS=$(( FAILS + 1 ))
fi

########################################
# cmd_out — the M6.3d suspend bracket: the loop's model is parked BEFORE
# the window marker and the brain stop, --game cuts the tick at once
# (grace 0), a failed suspend aborts with the brain left running, an
# unreachable loopd changes nothing, and a failed stop releases the loop
# again. SWAP_BRAIN_STOP_CMD / SWAP_BRAIN_START_CMD are scripts that
# append their name to an order file; jarvis-watchdog and nvidia-smi are
# stubbed on a private PATH; brain_up and the job listing are redefined
# (after the source above) so the round guard sees no local round and the
# already-out block never runs.
########################################

BIN="$WORK/bin"
mkdir -p "$BIN"
ORDER="$WORK/order"
: > "$ORDER"
for n in stop start notify; do
  printf '#!/usr/bin/env bash\necho "%s" >> "%s"\nexit 0\n' "$n" "$ORDER" > "$BIN/fake-$n"
done
printf '#!/usr/bin/env bash\necho "stop" >> "%s"\nexit 1\n' "$ORDER" > "$BIN/fake-stop-fail"
chmod +x "$BIN/fake-"*

cat > "$BIN/jarvis-watchdog" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" == "maintain" && "${2:-}" == "status" ]]; then
  echo "maintenance active: brain restarts skipped until 2026-12-08T04:00:00Z"
fi
exit 0
EOF
cat > "$BIN/nvidia-smi" <<'EOF'
#!/usr/bin/env bash
echo "24564, 100"
EOF
chmod +x "$BIN/jarvis-watchdog" "$BIN/nvidia-smi"
PATH="$BIN:$PATH"

BRAIN_STOP_CMD="$BIN/fake-stop"
BRAIN_START_CMD="$BIN/fake-start"
NOTIFY_CMD="$BIN/fake-notify"
WINDOW_STATE="$WORK/swap-window.json"
SUSPEND_GRACE_MS=""   # empty = loopd's own suspend_grace_ms
BRAIN_MODEL_ID=brain
LOOPD_TOKEN_FILE="$TOKEN_FILE"
LOOPD_URL="http://127.0.0.1:$STUB_PORT"
DRY_RUN=0
brain_up() { return 0; }    # brain up: the already-out block never runs
jarvis-jobs() { return 0; } # no running agent-job rounds: --force passes the guard

# 10. Out order: the suspend lands on loopd BEFORE the window marker and
#     the brain stop, and the marker + stop both happen on success.
rm -f "$WINDOW_STATE"
: > "$ORDER"
out=$(cmd_out --force --game 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "out: full game run" 0 "$rc"
sus_l=$(grep -n "loopd suspend ok" "$LOG" | tail -1 | cut -d: -f1)
win_l=$(grep -n "window state:" "$LOG" | tail -1 | cut -d: -f1)
sto_l=$(grep -n "stopping brain container" "$LOG" | tail -1 | cut -d: -f1)
if [[ -n "$sus_l" && -n "$win_l" && -n "$sto_l" && "$sus_l" -lt "$win_l" && "$win_l" -lt "$sto_l" ]]; then
  echo "PASS: out order is suspend, then window marker, then stop"
else
  echo "FAIL: out order wrong (suspend@$sus_l window@$win_l stop@$sto_l)"
  FAILS=$(( FAILS + 1 ))
fi
if [[ -f "$WINDOW_STATE" && "$(head -1 "$ORDER")" == "stop" ]]; then
  echo "PASS: window marker written and the brain stop ran"
else
  echo "FAIL: window marker missing or the stop never ran (order: $(head -1 "$ORDER"))"
  FAILS=$(( FAILS + 1 ))
fi

# 11. Suspend 504 (the tick would not stop): the brain stop never runs,
#     no window marker is written, a best-effort resume is sent, the
#     abort is notified (plain run), and the run exits 1.
rm -f "$WINDOW_STATE"
: > "$ORDER"
rec_before=$(wc -l < "$RECORD")
BRAIN_MODEL_ID=busy   # the stub answers 504 for the model 'busy'
out=$(cmd_out --force 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
BRAIN_MODEL_ID=brain
rec_new=$(tail -n +$(( rec_before + 1 )) "$RECORD")
check_rc "out: suspend 504 aborts" 1 "$rc"
if grep -q "ABORT: loopd could not suspend (a tick would not stop)" "$LOG"; then
  echo "PASS: the 504 abort is logged"
else
  echo "FAIL: the 504 abort is not logged"
  FAILS=$(( FAILS + 1 ))
fi
if [[ ! -f "$WINDOW_STATE" ]] && ! grep -qx "stop" "$ORDER"; then
  echo "PASS: the stop never ran and no window marker was written"
else
  echo "FAIL: the stop ran or a marker was written (order: $(tr '\n' ' ' < "$ORDER"))"
  FAILS=$(( FAILS + 1 ))
fi
if grep -qx "notify" "$ORDER"; then
  echo "PASS: the plain-run abort notified"
else
  echo "FAIL: the plain-run abort did not notify"
  FAILS=$(( FAILS + 1 ))
fi
rec_sus=$(grep -c "/v1/models/busy/suspend" <<< "$rec_new")
rec_res=$(grep -c "/v1/models/busy/resume" <<< "$rec_new")
if [[ "$rec_sus" -ge 1 && "$rec_res" -ge 1 ]]; then
  echo "PASS: a resume was attempted after the failed suspend"
else
  echo "FAIL: no resume after the failed suspend (suspend=$rec_sus resume=$rec_res)"
  FAILS=$(( FAILS + 1 ))
fi

# 12. --game sends grace_ms 0: the game needs the VRAM now, so the
#     running tick is cut at once.
rm -f "$WINDOW_STATE"
: > "$ORDER"
rec_before=$(wc -l < "$RECORD")
out=$(cmd_out --force --game 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "out: game run" 0 "$rc"
sent=$(tail -n +$(( rec_before + 1 )) "$RECORD" | awk -F'\t' '$1 == "/v1/models/brain/suspend" {print $3}' | tail -1)
if [[ "$sent" == '{"grace_ms":0}' ]]; then
  echo 'PASS: the game suspend sent {"grace_ms":0}'
else
  echo "FAIL: the game suspend body is wrong (got: ${sent:-nothing})"
  FAILS=$(( FAILS + 1 ))
fi

# 13. loopd unreachable: loopd_call answers 0 and nothing changes — the
#     brain stop still runs and the run succeeds.
rm -f "$WINDOW_STATE"
: > "$ORDER"
LOOPD_TOKEN_FILE="$WORK/no-such-token"
rec_before=$(wc -l < "$RECORD")
out=$(cmd_out --force --game 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
LOOPD_TOKEN_FILE="$TOKEN_FILE"
rec_after=$(wc -l < "$RECORD")
check_rc "out: unreachable loopd" 0 "$rc"
if [[ -f "$WINDOW_STATE" && "$(head -1 "$ORDER")" == "stop" && "$rec_before" == "$rec_after" ]]; then
  echo "PASS: unreachable loopd still stops the brain (no request on the wire)"
else
  echo "FAIL: unreachable-loopd run wrong (order: $(head -1 "$ORDER"), record lines $rec_before -> $rec_after)"
  FAILS=$(( FAILS + 1 ))
fi

# 14. The brain stop fails (the brain is still up): a resume is sent so
#     the loop is not left parked next to a running brain, and the run
#     exits 1.
rm -f "$WINDOW_STATE"
: > "$ORDER"
BRAIN_STOP_CMD="$BIN/fake-stop-fail"
rec_before=$(wc -l < "$RECORD")
out=$(cmd_out --force --game 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
BRAIN_STOP_CMD="$BIN/fake-stop"
rec_new=$(tail -n +$(( rec_before + 1 )) "$RECORD")
check_rc "out: stop failure" 1 "$rc"
if grep -qx "stop" "$ORDER" && grep -q "/v1/models/brain/resume" <<< "$rec_new"; then
  echo "PASS: the stop failure triggered a resume"
else
  echo "FAIL: the stop failure did not resume (order: $(tr '\n' ' ' < "$ORDER"))"
  FAILS=$(( FAILS + 1 ))
fi

# 15. The M6.3c invariant still holds after the cmd_out runs: the token
#     never reached the log or the captured output.
if ! grep -qF "$TOKEN" "$LOG" && ! grep -qF "$TOKEN" "$OUTLOG"; then
  echo "PASS: token absent from log and output (after the cmd_out runs)"
else
  echo "FAIL: token leaked into the log or output"
  FAILS=$(( FAILS + 1 ))
fi

########################################
# cmd_in — the M6.3e resume bracket: once the brain answers (start,
# /health, API check), the loop's model is resumed so the parked loop
# tasks restore their snapshots; a resume that fails 3 times exits 1
# with the window marker kept (the whole close is retried), and a resume
# that lands on attempt 2 exits 0 and clears it. Same stubs as the
# cmd_out section: fake start/notify on a private PATH, jarvis-watchdog
# and nvidia-smi stubbed, plus a fake docker (the brain-down path runs
# `docker compose stop art bench` and the call-engine stops). Like
# brain_up/jarvis-jobs above, the brain-facing functions are redefined
# after the source: brain_up false (the full start path), wait_health
# and api_check gated by flags, and loopd_call a counter — it records
# each resume in the order file and fails the first RESUME_FAIL_TIMES
# calls.
########################################

printf '#!/usr/bin/env bash\nexit 0\n' > "$BIN/docker"
chmod +x "$BIN/docker"

brain_up() { return 1; }    # brain down: cmd_in runs the full start path
WAIT_HEALTH_OK=1
API_CHECK_OK=1
wait_health() {
  [[ "$WAIT_HEALTH_OK" == 1 ]] || return 1
  echo "health" >> "$ORDER"
  return 0
}
api_check() { [[ "$API_CHECK_OK" == 1 ]]; }

RESUME_FAIL_TIMES=0
RESUME_CALLS=0
loopd_call() {
  [[ "${1:-}" == "resume" ]] || return 0
  RESUME_CALLS=$(( RESUME_CALLS + 1 ))
  echo "resume" >> "$ORDER"
  if (( RESUME_CALLS <= RESUME_FAIL_TIMES )); then
    return 1
  fi
  return 0
}
MARKER_JSON='{"for":[],"reason":"test","opened_at":"2026-12-08T00:00:00Z"}'

# 16. In order: start, then health, then resume — and the run exits 0
#     and clears the window marker.
: > "$ORDER"
RESUME_CALLS=0
RESUME_FAIL_TIMES=0
printf '%s\n' "$MARKER_JSON" > "$WINDOW_STATE"
out=$(cmd_in 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
check_rc "in: full run" 0 "$rc"
if [[ "$(sed -n '1p' "$ORDER")" == "start" && "$(sed -n '2p' "$ORDER")" == "health" && "$(sed -n '3p' "$ORDER")" == "resume" ]]; then
  echo "PASS: in order is start, health, resume"
else
  echo "FAIL: in order wrong ($(tr '\n' ' ' < "$ORDER"))"
  FAILS=$(( FAILS + 1 ))
fi
if [[ ! -f "$WINDOW_STATE" ]]; then
  echo "PASS: the window marker was cleared"
else
  echo "FAIL: the window marker survived a successful in"
  FAILS=$(( FAILS + 1 ))
fi

# 17. A brain that never answers: wait_health fails -> the run exits 1
#     and resume is never called (the brain is not usable — the tasks
#     stay parked, the watchdog is retrying the brain).
: > "$ORDER"
RESUME_CALLS=0
RESUME_FAIL_TIMES=0
WAIT_HEALTH_OK=0
printf '%s\n' "$MARKER_JSON" > "$WINDOW_STATE"
out=$(cmd_in 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
WAIT_HEALTH_OK=1
check_rc "in: brain never answers" 1 "$rc"
if ! grep -qx "resume" "$ORDER"; then
  echo "PASS: no resume call when the brain never answers"
else
  echo "FAIL: resume was called without a usable brain (calls=$RESUME_CALLS)"
  FAILS=$(( FAILS + 1 ))
fi
if [[ -f "$WINDOW_STATE" ]]; then
  echo "PASS: the marker stays when the brain never answers"
else
  echo "FAIL: the marker was cleared without a usable brain"
  FAILS=$(( FAILS + 1 ))
fi

# 18. Resume failing 3 times: the run exits 1, resume is attempted
#     exactly 3 times, the window marker is still there for resourced's
#     next tick, and the failure is logged and notified.
: > "$ORDER"
RESUME_CALLS=0
RESUME_FAIL_TIMES=3
printf '%s\n' "$MARKER_JSON" > "$WINDOW_STATE"
out=$(cmd_in 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
RESUME_FAIL_TIMES=0
check_rc "in: resume fails 3 times" 1 "$rc"
if [[ "$(grep -cx 'resume' "$ORDER")" == 3 ]]; then
  echo "PASS: resume was attempted 3 times"
else
  echo "FAIL: resume attempts wrong (got $(grep -cx 'resume' "$ORDER"), want 3)"
  FAILS=$(( FAILS + 1 ))
fi
if [[ -f "$WINDOW_STATE" ]]; then
  echo "PASS: the window marker is still there for the retry"
else
  echo "FAIL: the marker was cleared despite the failed resume"
  FAILS=$(( FAILS + 1 ))
fi
if grep -q "ERROR: loopd resume failed — loop tasks stay parked" "$LOG"; then
  echo "PASS: the resume failure is logged"
else
  echo "FAIL: the resume failure is not logged"
  FAILS=$(( FAILS + 1 ))
fi
if grep -qx "notify" "$ORDER"; then
  echo "PASS: the resume failure notified"
else
  echo "FAIL: the resume failure did not notify"
  FAILS=$(( FAILS + 1 ))
fi

# 19. Resume succeeding on attempt 2: the run exits 0 and the marker is
#     cleared (the loop tasks are back).
: > "$ORDER"
RESUME_CALLS=0
RESUME_FAIL_TIMES=1
printf '%s\n' "$MARKER_JSON" > "$WINDOW_STATE"
out=$(cmd_in 2>&1); rc=$?
printf '%s\n' "$out" >> "$OUTLOG"
RESUME_FAIL_TIMES=0
check_rc "in: resume succeeds on attempt 2" 0 "$rc"
if [[ "$(grep -cx 'resume' "$ORDER")" == 2 ]]; then
  echo "PASS: the second resume attempt landed"
else
  echo "FAIL: resume attempts wrong (got $(grep -cx 'resume' "$ORDER"), want 2)"
  FAILS=$(( FAILS + 1 ))
fi
if [[ ! -f "$WINDOW_STATE" ]]; then
  echo "PASS: the window marker was cleared"
else
  echo "FAIL: the marker survived the successful in"
  FAILS=$(( FAILS + 1 ))
fi

echo
if [[ "$FAILS" == 0 ]]; then
  echo "PASS: all cases passed"
  exit 0
fi
echo "FAIL: $FAILS case(s) failed"
exit 1
