#!/usr/bin/env bash
# Tests for scripts/gate-chat-check.sh (ELR-1, card m5-5o).
#
#   bash scripts/gate-chat-check_test.sh
#
# Runs the gate against a tiny python3 -I stub of the loopd API on a random
# loopback port — the real daemon is left alone. Scenarios:
#
#   pass         reply "pong", build done, no note        -> exit 0
#   no-pong      reply "nope", build done                 -> exit 1
#   build-failed reply "pong", build failed               -> exit 1
#   preempt-note reply "pong", build done, runtime note   -> exit 1
set -u
cd "$(dirname "$0")/.."

SCRIPT=scripts/gate-chat-check.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
fail=0
ok()  { pass=$((pass+1)); printf 'ok   - %s\n' "$1"; }
bad() { fail=$((fail+1)); printf 'FAIL - %s\n' "$1"; }

printf 'test-token-123\n' > "$tmp/token"

# --- the stub server -------------------------------------------------------
cat > "$tmp/stub.py" <<'PY'
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

PORT, SCENARIO = int(sys.argv[1]), sys.argv[2]
TOKEN = "test-token-123"
TASK = "task-test-1"
NOTE = "[runtime] your last reply could not be used"


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def _authed(self):
        if self.headers.get("Authorization") != "Bearer " + TOKEN:
            self._json(401, {"error": "unauthorized"})
            return False
        return True

    def _json(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _body(self):
        n = int(self.headers.get("Content-Length", 0))
        return json.loads(self.rfile.read(n) or b"{}")

    def _raw(self, code, body, ctype):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/healthz":
            self._raw(200, b"ok", "text/plain")
            return
        if self.path == "/metrics":
            self._raw(200, (
                "jarvis_loop_chat_total{class=\"chat\",outcome=\"ok\"} 1\n"
                "jarvis_loop_chat_preempt_total 1\n"
            ).encode(), "text/plain")
            return
        if not self._authed():
            return
        if self.path == "/v1/overview":
            self._json(200, {"slots": [{"slot": 0, "job": TASK}], "waiting": {},
                             "next": [], "models": [], "alerts": []})
            return
        if self.path == "/v1/tasks/" + TASK:
            status = "failed" if SCENARIO == "build-failed" else "done"
            self._json(200, {"job": {"id": TASK, "status": status}, "ops": []})
            return
        if self.path == "/v1/tasks/" + TASK + "/messages":
            msgs = [{"seq": 1, "role": "user", "content": "the build task",
                     "at": "2026-12-07T00:00:00Z"}]
            for i in range(3):
                msgs.append({"seq": i + 2, "role": "assistant",
                             "content": "tick %d" % (i + 1),
                             "at": "2026-12-07T00:00:%02dZ" % (i + 1)})
            if SCENARIO == "preempt-note":
                msgs.append({"seq": 5, "role": "user",
                             "content": NOTE + ": preempted by a chat. Reply again.",
                             "at": "2026-12-07T00:00:09Z"})
            self._json(200, msgs)
            return
        self._json(404, {"error": "not found"})

    def do_POST(self):
        if not self._authed():
            return
        req = self._body()
        if self.path == "/v1/tasks":
            if not req.get("instructions"):
                self._json(400, {"error": "instructions must not be empty"})
                return
            self._json(201, {"id": TASK})
            return
        if self.path == "/v1/chat":
            if not req.get("stream"):
                self._json(400, {"error": "the test stub streams only"})
                return
            word = "nope" if SCENARIO == "no-pong" else "pong"
            head = ('data: {"id":"chat-test","object":"chat.completion.chunk",'
                    '"choices":[{"index":0,"delta":{"role":"assistant"}}]}\n\n').encode()
            mid = ('data: {"id":"chat-test","object":"chat.completion.chunk",'
                   '"choices":[{"index":0,"delta":{"content":"%s"}}]}\n\n' % word).encode()
            tail = (b'data: {"id":"chat-test","object":"chat.completion.chunk",'
                    b'"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],'
                    b'"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}\n\n'
                    b'data: [DONE]\n\n')
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", str(len(head + mid + tail)))
            self.end_headers()
            self.wfile.write(head)
            self.wfile.flush()
            time.sleep(0.3)  # first byte out, then the model "thinks"
            self.wfile.write(mid + tail)
            self.wfile.flush()
            return
        self._json(404, {"error": "not found"})


HTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
PY

free_port() {
    python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}

# --- one scenario: stub on a free port, gate pointed at it ----------------
run_case() { # name expected_exit scenario
    local name=$1 want=$2 scenario=$3
    local port pid out rc i
    port=$(free_port)
    python3 -I "$tmp/stub.py" "$port" "$scenario" &
    pid=$!
    for i in $(seq 1 100); do
        if curl -fs --max-time 1 "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then break; fi
        sleep 0.1
    done
    out=$(LOOPD_URL="http://127.0.0.1:$port" LOOPD_TOKEN_FILE="$tmp/token" \
        CHAT_WAIT_MS=15000 bash "$SCRIPT" 2>&1)
    rc=$?
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true

    if [ "$rc" -eq "$want" ]; then
        ok "$name (exit $rc)"
    else
        bad "$name: exit $rc, want $want"
        printf '%s\n' "$out" | tail -n 8 | sed 's/^/    /'
        return
    fi
    if [ "$want" -eq 0 ]; then
        case "$out" in
            *"M5.5 gate: PASS"*) ok "$name prints PASS" ;;
            *) bad "$name: no PASS verdict: $(printf '%s' "$out" | tail -n 1)"; return ;;
        esac
        if printf '%s\n' "$out" | grep -Eq 'build_ticks +3'; then
            ok "$name prints build_ticks 3"
        else
            bad "$name: build_ticks 3 not in output"
        fi
    else
        case "$out" in
            *"M5.5 gate: FAIL"*) ok "$name prints FAIL" ;;
            *) bad "$name: no FAIL verdict: $(printf '%s' "$out" | tail -n 1)" ;;
        esac
    fi
}

TestWrongTokenFails() {
    local port pid i
    port=$(free_port)
    python3 -I "$tmp/stub.py" "$port" pass &
    pid=$!
    for i in $(seq 1 100); do
        if curl -fs --max-time 1 "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then break; fi
        sleep 0.1
    done
    printf 'wrong-token\n' > "$tmp/badtoken"
    if LOOPD_URL="http://127.0.0.1:$port" LOOPD_TOKEN_FILE="$tmp/badtoken" \
        bash "$SCRIPT" >/dev/null 2>&1; then
        bad "wrong token passed"
    else
        ok "wrong token fails"
    fi
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
}

TestMissingTokenFileFails() {
    if LOOPD_URL="http://127.0.0.1:1" LOOPD_TOKEN_FILE="$tmp/no-such-token" \
        bash "$SCRIPT" >/dev/null 2>&1; then
        bad "missing token file passed"
    else
        ok "missing token file fails"
    fi
}

run_case "all pass" 0 pass
run_case "no pong fails" 1 no-pong
run_case "build failed fails" 1 build-failed
run_case "preemption note fails" 1 preempt-note
TestWrongTokenFails
TestMissingTokenFileFails

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
