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

echo
if [[ "$FAILS" == 0 ]]; then
  echo "PASS: all cases passed"
  exit 0
fi
echo "FAIL: $FAILS case(s) failed"
exit 1
