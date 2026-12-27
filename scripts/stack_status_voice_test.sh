#!/usr/bin/env bash
# Tests for the Voice line of scripts/jarvis-stack-status: the moshi state
# must read "idle by design" outside a voice window (compose profile "voice",
# restart policy "no" — specs/moshi.md) and be called a problem only when a
# voice window is open and moshi is not up.
#
#   bash scripts/stack_status_voice_test.sh
set -u
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
fail=0
ok()  { pass=$((pass+1)); printf 'ok   - %s\n' "$1"; }
bad() { fail=$((fail+1)); printf 'FAIL - %s\n' "$1"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (want [$3] got [$2])"; fi; }
has() { case "$2" in *"$3"*) ok "$1";; *) bad "$1 (missing [$3] in: $2)";; esac; }
hasnt() { case "$2" in *"$3"*) bad "$1 (unexpected [$3] in: $2)";; *) ok "$1";; esac; }

mkdir -p "$tmp/bin" "$tmp/home"

# Fake docker: answers the two inspect formats voice_window_info asks for,
# from env vars so each case sets its own container state. MOCK_MOSHI_MISSING
# makes inspect fail, as it does for a container that was never created.
cat > "$tmp/bin/docker" <<'EOT'
#!/usr/bin/env bash
# args: inspect -f <format> <container>
[ -n "${MOCK_MOSHI_MISSING:-}" ] && exit 1
[ "$1" = "inspect" ] || exit 0
case "$3" in
  *Status*)   printf '%s\n' "$MOCK_MOSHI_STATUS" ;;
  *ExitCode*) printf '%s %s\n' "$MOCK_MOSHI_EXIT" "$MOCK_MOSHI_FINISHED" ;;
  *)           exit 1 ;;
esac
exit 0
EOT
chmod +x "$tmp/bin/docker"

# voice_case <status> <exit> <finished-rfc3339|-> <http-ok> <http-code> <window-json|->
# Runs the report's voice section for one case and prints "VOICE <json>" then
# the human lines. Every helper build_report calls other than the voice one is
# stubbed, so the problem verdict line is exercised for real.
voice_case() {
  local state="$1" code="$2" fin="$3" httpok="$4" httpcode="$5" window="$6"
  local home="$tmp/home"
  mkdir -p "$home/.config/jarvis"
  rm -f "$home/.config/jarvis/local.env" "$home/swap-window.json"
  [ "$window" = "-" ] || printf '%s' "$window" > "$home/swap-window.json"
  MOCK_MOSHI_STATUS="$state" MOCK_MOSHI_EXIT="$code" \
  MOCK_MOSHI_FINISHED="$fin" \
  MOCK_MOSHI_MISSING=$([ "$state" = missing ] && echo 1) \
  HOME="$home" SWAP_WINDOW_STATE="$home/swap-window.json" \
  PATH="$tmp/bin:$PATH" python3 - "$PWD/scripts/jarvis-stack-status" "$httpok" "$httpcode" <<'EOT'
import importlib.machinery, importlib.util, json, sys
loader = importlib.machinery.SourceFileLoader("ss", sys.argv[1])
spec = importlib.util.spec_from_loader("ss", loader)
ss = importlib.util.module_from_spec(spec)
loader.exec_module(ss)

httpok, httpcode = sys.argv[2] == "1", int(sys.argv[3])
ss.http_status = lambda url: (httpok, httpcode if httpok else "connection refused")
# build_report reads a dozen live sources; stub every one but the voice path.
ss.list_containers = lambda all_: (([], []), None)
ss.known_engine_states = lambda ids: []
ss.find_llama_servers = lambda: []
ss.gpu_vram = lambda: None
ss.host_info = lambda: {}
ss.services_states = lambda: {}
ss.queue_counts = lambda: {"counts": {}, "bands": {}}
ss.swap_state = lambda: None
ss.context_state = lambda: None
ss.compose_env_drift = lambda running: []

r = ss.build_report(False)
print("VOICE " + json.dumps(r["voice"], sort_keys=True))
print("OK " + json.dumps(r["ok"]))
print("PROBLEMS " + json.dumps([p for p in r["problems"] if p.startswith("voice")]))
human = []
import io, contextlib
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    ss.print_human({"containers": [], "engines": [], "known_engines": [],
                    "host": {}, "services": {}, "queue": r["queue"],
                    "voice": r["voice"], "ok": r["ok"],
                    "problems": r["problems"]})
lines = buf.getvalue().splitlines()
for i, line in enumerate(lines):
    if line.startswith("Voice:"):
        human.append(line.strip())
        for nxt in lines[i + 1:]:
            if nxt.startswith(" "):
                human.append(nxt.strip())
            else:
                break
print("HUMAN " + " | ".join(human))
EOT
}
FINISHED=$(date -u -d '-7 days' '+%Y-%m-%dT%H:%M:%SZ')
RECENT=$(date -u -d '-90 seconds' '+%Y-%m-%dT%H:%M:%SZ')
WINDOW_VOICE='{"opened_at":"2026-12-22T04:00:00Z","for":["voice"],"reason":"call"}'
WINDOW_PHOTO='{"opened_at":"2026-12-22T04:00:00Z","for":["photo"],"reason":"art"}'

# 1. the round-to-round idle case: exited (0), no window open.
out=$(voice_case exited 0 "$FINISHED" 0 000 -)
v=$(sed -n 's/^VOICE //p' <<<"$out")
check "idle is its own state, not 'down'" "$(jq -r .ready <<<"$v")" "idle"
check "idle carries the exit code" "$(jq -r .exit_code <<<"$v")" "0"
has "idle says why it is stopped" "$v" 'idle by design'
has "idle names the profile gate" "$(sed -n 's/^HUMAN //p' <<<"$out")" 'compose profile "voice"'
check "idle is not a problem" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "[]"
check "idle keeps the report green" "$(sed -n 's/^OK //p' <<<"$out")" "true"
has "the human line leads with idle" "$(sed -n 's/^HUMAN //p' <<<"$out")" "moshi (8124) idle"
hasnt "the human line never says down" "$(sed -n 's/^HUMAN //p' <<<"$out")" "down"
has "the state text shows when it exited" "$(sed -n 's/^HUMAN //p' <<<"$out")" "exited (0)"

# 2. a freshly closed window: idle too, with the age.
out=$(voice_case exited 0 "$RECENT" 0 000 -)
has "a recent exit shows its age" "$(sed -n 's/^HUMAN //p' <<<"$out")" "exited (0)"
has "age is in seconds or minutes" "$(sed -n 's/^HUMAN //p' <<<"$out")" "ago"

# 3. up and answering: ready.
out=$(voice_case running 0 "$FINISHED" 1 200 -)
check "a 2xx is ready" "$(jq -r .ready <<<"$(sed -n 's/^VOICE //p' <<<"$out")")" "ready"
check "ready raises no problem" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "[]"

# 4. up but still warming: loading, not a failure.
out=$(voice_case running 0 "$FINISHED" 0 000 -)
v=$(sed -n 's/^VOICE //p' <<<"$out")
check "up without a 2xx is loading" "$(jq -r .ready <<<"$v")" "loading"
check "loading raises no problem" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "[]"

# 5. a voice window is open and moshi is not up: the real failure.
out=$(voice_case exited 0 "$FINISHED" 0 000 "$WINDOW_VOICE")
v=$(sed -n 's/^VOICE //p' <<<"$out")
check "window open + not up is down" "$(jq -r .ready <<<"$v")" "down"
check "and it is unexpected" "$(jq -r .unexpected <<<"$v")" "true"
check "it turns the report red" "$(sed -n 's/^OK //p' <<<"$out")" "false"
has "and says so in problems" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "voice window is open"

# 6. a photo window says nothing about moshi.
out=$(voice_case exited 0 "$FINISHED" 0 000 "$WINDOW_PHOTO")
check "a non-voice window leaves it idle" "$(jq -r .ready <<<"$(sed -n 's/^VOICE //p' <<<"$out")")" "idle"
check "and raises no problem" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "[]"

# 7. last window ended on a crash: a note, not a live problem.
out=$(voice_case exited 1 "$RECENT" 0 000 -)
v=$(sed -n 's/^VOICE //p' <<<"$out")
check "a non-zero last exit reads failed" "$(jq -r .ready <<<"$v")" "failed"
check "failed is not a live problem" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "[]"
has "but it is named" "$v" "last exit 1"

# 8. container never created: still the design state, no crash invented.
out=$(voice_case missing 0 - 0 000 -)
v=$(sed -n 's/^VOICE //p' <<<"$out")
check "a missing container is missing" "$(jq -r .state <<<"$v")" "missing"
check "and idle, not failed" "$(jq -r .ready <<<"$v")" "idle"
check "missing raises no problem" "$(sed -n 's/^PROBLEMS //p' <<<"$out")" "[]"

# 9. the window marker parser.
wout=$(HOME="$tmp/home" SWAP_WINDOW_STATE="$tmp/home/swap-window.json" \
  python3 - "$PWD/scripts/jarvis-stack-status" <<'EOT3'
import importlib.machinery, importlib.util, sys
loader = importlib.machinery.SourceFileLoader("ss", sys.argv[1])
spec = importlib.util.spec_from_loader("ss", loader)
ss = importlib.util.module_from_spec(spec)
loader.exec_module(ss)
import os
res = []
for body in ('{"for":["voice"]}', '{"for":["photo"]}', '{"for":[]}', 'garbage'):
    open(os.environ["SWAP_WINDOW_STATE"], "w").write(body)
    res.append(ss.voice_window_open())
open(os.environ["SWAP_WINDOW_STATE"]).close()
os.remove(os.environ["SWAP_WINDOW_STATE"])
res.append(ss.voice_window_open())
print("WIN " + " ".join(str(x) for x in res))
EOT3
)
check "window parser: voice/photo/empty/garbage/absent" \
  "$(sed -n 's/^WIN //p' <<<"$wout")" "True False False False False"

# 10. age formatting.
ageout=$(python3 - "$PWD/scripts/jarvis-stack-status" <<'EOT4'
import importlib.machinery, importlib.util, sys
loader = importlib.machinery.SourceFileLoader("ss", sys.argv[1])
spec = importlib.util.spec_from_loader("ss", loader)
ss = importlib.util.module_from_spec(spec)
loader.exec_module(ss)
print("AGE " + " ".join(ss.human_age(s) for s in (5, 90, 3725, 90000, -1)))
EOT4
)
check "human_age buckets" "$(sed -n 's/^AGE //p' <<<"$ageout")" "5s 1m 1h 2m 1d 1h ?"

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
