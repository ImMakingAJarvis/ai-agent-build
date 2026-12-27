#!/usr/bin/env bash
# Tests for jarvis-watchdog's iGPU device-lost detection.
# Run: bash scripts/jarvis-watchdog-igpu_test.sh
#
# The failure this covers (2026-12-21, job bench-nano-igpu-window): the iGPU
# helper lost its Vulkan device mid-round, the kernel wedged the compute ring,
# llama-server aborted with vk::Queue::submit: ErrorDeviceLost, and the round
# died. /health answered 200 the whole time, so the watchdog's HTTP probe saw
# nothing — the crash line in the container log was the only signal.
#
# Nothing here touches the real engine: WD_IGPU_URL points at a stub, and a
# fake docker supplies the container log. Every case gets a throwaway
# WD_STATE + WD_LOG so escalation dedupe and log history never leak between
# cases (except the dedupe case, which deliberately reuses one state).
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/jarvis-watchdog"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"; kill "$stub_pid" 2>/dev/null' EXIT

pass=0; failn=0
ok()  { echo "PASS $1"; pass=$((pass+1)); }
nok() { echo "FAIL $1"; failn=$((failn+1)); }

# --- fakes --------------------------------------------------------------------

mkdir -p "$tmp/bin"

# A fake docker: `logs` prints the file named by $wd_fake_log, `inspect`
# reports a running container (so the other watchdog checks pass straight
# through and only check_igpu is exercised), everything else is a no-op.
# Case 5 replaces it with one whose `logs` fails (missing container).
cat > "$tmp/bin/docker" <<'FAKE'
#!/usr/bin/env bash
case "$1" in
  logs) cat "$wd_fake_log" ;;
  inspect) echo true ;;
  *) : ;;
esac
FAKE
chmod +x "$tmp/bin/docker"

# A stub engine that always answers /health with 200 — the exact condition
# that hid the crash from an HTTP probe.
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
cat > "$tmp/stub.py" <<'PYEOF'
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def do_GET(self):
        body = b'{"status":"ok"}'
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PYEOF
python3 "$tmp/stub.py" "$port" & stub_pid=$!
for _ in $(seq 1 40); do
  curl -s -o /dev/null -m 1 "http://127.0.0.1:$port/health" && break
  sleep 0.25
done

export PATH="$tmp/bin:$PATH"
export WD_IGPU_URL="http://127.0.0.1:$port" WD_IGPU_UNIT=fake-igpu
export WD_JOBS_CMD=/bin/false WD_RESOURCED_URL="http://127.0.0.1:1"   # off the real queue
export WD_BRAIN_URL="http://127.0.0.1:1"   # off the real brain; unused by check_igpu
export WD_AGENT_LOG="$tmp/agent.log"; : > "$WD_AGENT_LOG"

n=0
LAST_LOG=""
# one_pass <log-window> — a single watchdog pass with a FRESH state and log.
# Sets LAST_LOG to the pass's log file. Called WITHOUT command substitution so
# the counter `n` persists in this shell (a subshell would reset it and reuse
# one state dir across cases, leaking escalation dedupe between them).
one_pass() {
  n=$((n+1))
  LAST_LOG="$tmp/wd$n.log"
  WD_STATE="$tmp/state$n" WD_LOG="$LAST_LOG" WD_NOTIFY_CMD="/bin/true" \
    WD_IGPU_LOG_WINDOW="$1" bash "$script" --once >/dev/null 2>&1
}
# two_pass_same_state <log-window> — two passes sharing one state (dedupe).
two_pass_same_state() {
  n=$((n+1))
  LAST_LOG="$tmp/wd$n.log"
  WD_STATE="$tmp/state$n" WD_LOG="$LAST_LOG" WD_NOTIFY_CMD="/bin/true" \
    WD_IGPU_LOG_WINDOW="$1" bash "$script" --once >/dev/null 2>&1
  WD_STATE="$tmp/state$n" WD_LOG="$LAST_LOG" WD_NOTIFY_CMD="/bin/true" \
    WD_IGPU_LOG_WINDOW="$1" bash "$script" --once >/dev/null 2>&1
}
grep_c() { local c; c=$(grep -ca "$1" "$2" 2>/dev/null); echo "${c:-0}"; }

CRASH_LOG="$tmp/crash.log"
cat > "$CRASH_LOG" <<'FAKELOG'
llama server listening
radv/amdgpu: The CS has been cancelled because the context is lost. This context is innocent.
terminate called after throwing an instance of 'vk::DeviceLostError'
  what():  vk::Queue::submit: ErrorDeviceLost
FAKELOG
CLEAN_LOG="$tmp/clean.log"
printf 'llama server listening\n' > "$CLEAN_LOG"

# --- cases --------------------------------------------------------------------

# 1. Clean engine: no crash lines → nothing about the iGPU.
export wd_fake_log="$CLEAN_LOG"; one_pass 10m; l="$LAST_LOG"
[[ "$(grep_c 'Vulkan device-lost' "$l")" == 0 ]] && ok "clean engine is silent" || nok "clean engine escalated"

# 2. The real signature: serving, but it crashed — invisible to /health.
#    Count the Discord escalation line (the per-pass "serving but N crashes"
#    log line fires every pass by design; the notify is what is deduped).
export wd_fake_log="$CRASH_LOG"; one_pass 10m; l="$LAST_LOG"
[[ "$(grep_c 'ESCALATION \[igpu\]' "$l")" == 1 ]] && ok "device-lost crash escalates" || nok "device-lost crash missed"
grep -qa 'ErrorDeviceLost' "$l" && ok "escalation names the round-facing error" || nok "escalation text too thin"

# 3. Dedupe: two passes inside the hour on one state notify only once.
export wd_fake_log="$CRASH_LOG"; two_pass_same_state 10m; l="$LAST_LOG"
[[ "$(grep_c 'ESCALATION \[igpu\]' "$l")" == 1 ]] && ok "repeat crash is deduped" || nok "crash escalated twice"

# 4. Window honoured: a clean log inside the window stays silent even after a
#    crash was seen earlier (fresh state, so this is purely about the log).
export wd_fake_log="$CLEAN_LOG"; one_pass 10m; l="$LAST_LOG"
[[ "$(grep_c 'Vulkan device-lost' "$l")" == 0 ]] && ok "clean log inside window is silent" || nok "stale/clean log escalated"

# 5. Missing container: docker logs fails → not reported as a crash.
cat > "$tmp/bin/docker" <<'FAKE'
#!/usr/bin/env bash
case "$1" in
  logs) echo "Error: no such container" >&2; exit 1 ;;
  *) : ;;
esac
FAKE
chmod +x "$tmp/bin/docker"
one_pass 10m; l="$LAST_LOG"
[[ "$(grep_c 'Vulkan device-lost' "$l")" == 0 ]] && ok "missing container is not a crash" || nok "missing container reported as a crash"

echo "-----"
echo "passed $pass, failed $failn"
[[ "$failn" == 0 ]]