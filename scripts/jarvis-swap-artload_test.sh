#!/usr/bin/env bash
# jarvis-swap-artload_test.sh — test for jarvis-swap's art model-load check
# (imp-20261214-744218, change 2). The old check grepped only '"loaded":true'
# and ignored art's error field: on 2026-12-10 the swap reported "art model
# loaded" and notified success while /health said
#   {"status":"ok","loaded":true,"error":"pipeline load failed: CUDA error: out of memory"}
# The new art_health_ok requires loaded:true AND status:"ok" AND no non-empty
# error, and wait_art_loaded aborts the OUT when art never comes up healthy.
# The test sources jarvis-swap with JARVIS_SWAP_SOURCE_ONLY=1 and checks:
#   1. art_health_ok unit cases (healthy / incident / not-loaded / empty error)
#   2. wait_art_loaded against a fake art /health returning the incident body
#      aborts (rc 1) with a WARNING and an ERROR log line
#   3. wait_art_loaded against a healthy fake /health succeeds (rc 0)
#   4. DRY_RUN=1 skips the wait entirely (rc 0)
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

pick_port() {
  python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}
STUB_PORT=$(pick_port)

# Fake art /health: serves whatever is in $1 (re-read per request, so the
# test can flip the body between phases).
cat > "$WORK/stub.py" <<'PYEOF'
import http.server
import sys

port, body_file = int(sys.argv[1]), sys.argv[2]

class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        if self.path == "/health":
            with open(body_file) as f:
                data = f.read().encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        else:
            self.send_response(404)
            self.send_header("Content-Length", "0")
            self.end_headers()

    def log_message(self, *args):
        pass

http.server.HTTPServer(("127.0.0.1", port), H).serve_forever()
PYEOF

# The 2026-12-10 incident body, verbatim shape.
BODY_FILE="$WORK/health.json"
printf '%s' '{"status":"ok","loaded":true,"error":"pipeline load failed: CUDA error: out of memory","dtype":"bfloat16"}' > "$BODY_FILE"

python3 "$WORK/stub.py" "$STUB_PORT" "$BODY_FILE" >/dev/null 2>&1 &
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

# Source the script for its functions; the source-only guard stops it
# before command dispatch.
export JARVIS_SWAP_SOURCE_ONLY=1
. "$SWAP_SRC"
# Private state dir and log, and point art at the stub — the real service
# and the real swap log are never touched.
STATE="$WORK/state"
mkdir -p "$STATE"
LOG="$STATE/swap.log"
: > "$LOG"
DRY_RUN=0
ART_URL="http://127.0.0.1:$STUB_PORT"

FAILS=0
check_rc() { # check_rc <name> <want> <got>
  if [[ "$2" == "$3" ]]; then
    echo "PASS: $1 (rc=$3)"
  else
    echo "FAIL: $1 (want rc=$2, got rc=$3)"
    FAILS=$(( FAILS + 1 ))
  fi
}

# 1. art_health_ok unit cases.
check_rc "healthy body"            0 "$(art_health_ok '{"status":"ok","loaded":true,"error":null,"dtype":"bfloat16"}'; echo $?)"
check_rc "incident body (loaded+error)" 1 "$(art_health_ok '{"status":"ok","loaded":true,"error":"pipeline load failed: CUDA error: out of memory"}'; echo $?)"
check_rc "not loaded yet"          1 "$(art_health_ok '{"status":"no-model","loaded":false,"error":null}'; echo $?)"
check_rc "empty error string ok"   0 "$(art_health_ok '{"status":"ok","loaded":true,"error":""}'; echo $?)"
check_rc "whitespace-tolerant"     0 "$(art_health_ok '{ "loaded" : true , "status" : "ok", "error" : null }'; echo $?)"
check_rc "no health body"          1 "$(art_health_ok ''; echo $?)"
check_rc "empty error still not ok" 1 "$(art_health_ok '{"status":"no-model","loaded":false,"error":""}'; echo $?)"

# 2. wait_art_loaded aborts on the incident body: a dead pipeline is never
#    reported as loaded. max=1 keeps it to one poll (+10 s loop sleep).
wait_art_loaded 1; rc=$?
check_rc "incident body aborts wait" 1 "$rc"
if grep -q 'WARNING: art reports loaded:true but is not ok' "$LOG"; then
  echo "PASS: incident surfaced as a WARNING log line"
else
  echo "FAIL: no WARNING line for loaded:true + error (log: $(tail -2 "$LOG"))"
  FAILS=$(( FAILS + 1 ))
fi
if grep -q 'ERROR: art model not loaded after 1 s' "$LOG"; then
  echo "PASS: abort logged with ERROR"
else
  echo "FAIL: no ERROR line on abort"
  FAILS=$(( FAILS + 1 ))
fi
if grep -q 'art model loaded' "$LOG"; then
  echo "FAIL: incident body must not log 'art model loaded'"
  FAILS=$(( FAILS + 1 ))
else
  echo "PASS: incident body does not log success"
fi

# 3. A genuinely healthy /health succeeds.
printf '%s' '{"status":"ok","loaded":true,"error":null,"dtype":"bfloat16","vram":"12.1 GB"}' > "$BODY_FILE"
wait_art_loaded 15; rc=$?
check_rc "healthy body passes wait" 0 "$rc"
if grep -q 'art model loaded' "$LOG"; then
  echo "PASS: healthy body logs 'art model loaded'"
else
  echo "FAIL: healthy body did not log success"
  FAILS=$(( FAILS + 1 ))
fi

# 4. DRY_RUN never touches the network.
DRY_RUN=1
wait_art_loaded 600; rc=$?
check_rc "dry-run skips wait" 0 "$rc"
grep -q '\[DRY-RUN\] would wait for art model to load' "$LOG" \
  && echo "PASS: dry-run logged its intent" \
  || { echo "FAIL: dry-run did not log"; FAILS=$(( FAILS + 1 )); }
DRY_RUN=0

if [[ "$FAILS" -gt 0 ]]; then
  echo "RESULT: $FAILS failure(s)"
  exit 1
fi
echo "RESULT: all art-load checks passed"
exit 0