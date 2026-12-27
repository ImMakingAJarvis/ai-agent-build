#!/usr/bin/env bash
# Tests for jarvis-watchdog's stalled-queue / stalled-swap check
# (check_queue_flow). Run: bash scripts/jarvis-watchdog-queue_test.sh
# Everything is stubbed; nothing here reaches the real stack.
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/jarvis-watchdog"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
pass=0; failn=0
ok()  { echo "PASS $1"; pass=$((pass+1)); }
nok() { echo "FAIL $1"; failn=$((failn+1)); }
check() { if eval "$2"; then ok "$1"; else nok "$1"; fi; }

mkdir -p "$tmp/bin"
printf '#!/usr/bin/env bash\necho true\n' > "$tmp/bin/docker"
printf '#!/usr/bin/env bash\necho active\n' > "$tmp/bin/systemctl"
printf '#!/usr/bin/env bash\n[[ "$*" == */state* ]] && cat "$T/state.json" || printf 200\n' > "$tmp/bin/curl"
printf '#!/usr/bin/env bash\necho "$*" >> "$T/notify"\n' > "$tmp/bin/notify"
printf '#!/usr/bin/env bash\necho restart >> "$T/restarts"\n' > "$tmp/bin/restart"
printf '#!/usr/bin/env bash\n[[ -f "$T/running" ]]\n' > "$tmp/bin/round"
cat > "$tmp/bin/jobs" <<'FAKE'
#!/usr/bin/env bash
case "$1" in
  fullauto) cat "$T/fullauto" ;;
  next) [[ -s "$T/next" ]] || exit 1; cat "$T/next" ;;
  fixnow) echo "$*" >> "$T/fixnow" ;;
esac
FAKE
chmod +x "$tmp"/bin/*
export PATH="$tmp/bin:$PATH" WD_AGENT_LOG="$tmp/agent.log" WD_JOBS_CMD="$tmp/bin/jobs"
export WD_NOTIFY_CMD="$tmp/bin/notify" WD_AGENTRUN_RESTART_CMD="$tmp/bin/restart" WD_ROUND_PROBE_CMD="$tmp/bin/round"
export WD_BRAIN_START_CMD=/bin/false WD_BRAIN_RESTART_CMD=/bin/false WD_IGPU_RESTART_CMD=/bin/false
: > "$tmp/agent.log"

IDLE='{"swap":{"busy":false},"window":{"open":false,"reason":"no queued GPU work"}}'
fresh() { # fresh <state-json> — a new case: full auto on, nothing ready
  T="$tmp/c$((++c))"; export T; mkdir -p "$T/st/stall"
  echo on > "$T/fullauto"; echo "$1" > "$T/state.json"; : > "$T/fixnow"; : > "$T/restarts"
}
since() { echo $(( $(date +%s) - $2 )) > "$T/st/stall/$1"; }  # since <key> <seconds-ago>
one() { WD_STATE="$T/st" WD_LOG="$T/log" bash "$script" --once >/dev/null 2>&1; }
fixes() { wc -l < "$T/fixnow" | tr -d ' '; }

fresh "$IDLE"; printf 'j1\tjob\n' > "$T/next"; one
check "a ready job only starts the clock" '[[ -f "$T/st/stall/queue" && $(fixes) == 0 ]]'
since queue 700; one
check "ready but not running past the limit: fixnow" '[[ $(fixes) == 1 ]]'
one; check "one fixnow per hour" '[[ $(fixes) == 1 && ! -s "$T/restarts" ]]'
since queue 1300; one
check "still stuck at twice the limit: agent-run restarted once" '[[ $(wc -l < "$T/restarts") -eq 1 && ! -f "$T/st/stall/queue" ]]'

fresh "$IDLE"; printf 'j1\tjob\n' > "$T/next"; since queue 700; touch "$T/running"; one
check "a running round resets the clock" '[[ $(fixes) == 0 && ! -f "$T/st/stall/queue" ]]'

fresh "$IDLE"; printf 'j1\tjob\n' > "$T/next"; since queue 700; echo off > "$T/fullauto"; one
check "full auto off may wait" '[[ $(fixes) == 0 ]]'

fresh '{"swap":{"busy":false},"window":{"open":false,"reason":"queued GPU work: image.generate (depth 1), no local round running"}}'
since swap-pending 700; touch "$T/running"; one
check "a swap that never happens: fixnow, even with a photo round waiting" '[[ $(fixes) == 1 ]]'

fresh '{"swap":{"busy":false},"window":{"open":false,"reason":"queued GPU work: image.generate (depth 1), but 1 local round(s) running — rule 3"}}'
since swap-pending 700; one
check "a swap held for a round is normal" '[[ $(fixes) == 0 ]]'

fresh '{"swap":{"busy":true,"op":"in"},"window":{"open":true,"for":["image.generate"]}}'
since swap-busy 1000; one; check "a slow model load is not a stall" '[[ $(fixes) == 0 ]]'
since swap-busy 1300; one; check "a swap that never finishes: fixnow" '[[ $(fixes) == 1 ]]'

echo "-----"; echo "passed $pass, failed $failn"
[[ "$failn" == 0 ]]
