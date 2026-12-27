#!/usr/bin/env bash
# Tests for jarvis-watchdog's chat-bot container check (check_chat).
# Run: bash scripts/jarvis-watchdog-chat_test.sh
#
# Nathan is told when the Discord bot container is not running: the watchdog
# starts it and notifies; a failed start or the hourly restart cap escalates
# with the docker-logs pointer.
#
# Nothing here touches the real stack: a fake docker on PATH answers every
# `inspect` from per-container state files ($wd_ct_dir/<name>), the brain and
# iGPU URLs point at dead ports, systemctl is stubbed to "active", and
# WD_STATE / WD_LOG / WD_NOTIFY_CMD are throwaway temp files. Every probe the
# other checks make is stubbed, so a --once pass exercises check_chat only.
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/jarvis-watchdog"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT

pass=0; failn=0
ok()  { echo "PASS $1"; pass=$((pass+1)); }
nok() { echo "FAIL $1"; failn=$((failn+1)); }

# --- fakes --------------------------------------------------------------------

mkdir -p "$tmp/bin" "$tmp/ct"

# Fake docker. Container state lives in $wd_ct_dir/<name> ("running"/
# "exited"/"missing"; an absent file means running, so every container the
# watchdog does not target passes straight through). `start` succeeds only on
# a running-or-exited container and flips exited->running; a missing one
# cannot be started. Every start is recorded in $wd_calls.
cat > "$tmp/bin/docker" <<'FAKE'
#!/usr/bin/env bash
state_of() { cat "$wd_ct_dir/$1" 2>/dev/null || echo running; }
case "$1" in
  inspect)
    # either `docker inspect NAME` or `docker inspect -f FMT NAME`
    name="${@: -1}"
    st="$(state_of "$name")"
    case "$st" in
      missing) exit 1 ;;
      exited)
        # exists, but .State.Running is false (the zombie-network probe in
        # check_engine_container only runs for running containers)
        if [[ "${2:-}" == "-f" ]]; then echo false; else echo true; fi
        ;;
      *) echo true ;;
    esac
    ;;
  start)
    echo "start $2" >> "$wd_calls"
    case "$(state_of "$2")" in
      exited)  echo running > "$wd_ct_dir/$2" ;;
      running) : ;;
      *)       exit 1 ;;   # missing cannot be started
    esac
    ;;
  *) : ;;
esac
FAKE
chmod +x "$tmp/bin/docker"

# Stub systemctl: every unit reads "active" (check_agent_run passes through).
cat > "$tmp/bin/systemctl" <<'FAKE'
#!/usr/bin/env bash
echo active
FAKE
chmod +x "$tmp/bin/systemctl"

# Notify capture: WD_NOTIFY_CMD appends its message to $wd_notify_log.
cat > "$tmp/bin/notify" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >> "$wd_notify_log"
FAKE
chmod +x "$tmp/bin/notify"

export PATH="$tmp/bin:$PATH"
export wd_ct_dir="$tmp/ct" wd_calls="$tmp/docker.calls"
export WD_BRAIN_URL="http://127.0.0.1:1" WD_IGPU_URL="http://127.0.0.1:1"
# Belt and braces: even if a brain/iGPU path is reached, nothing real runs.
export WD_BRAIN_START_CMD=/bin/false WD_BRAIN_RESTART_CMD=/bin/false
export WD_JOBS_CMD=/bin/false WD_RESOURCED_URL="http://127.0.0.1:1"
export WD_IGPU_RESTART_CMD=/bin/false
export WD_AGENT_LOG="$tmp/agent.log"; : > "$WD_AGENT_LOG"

n=0
LAST_LOG=""
# one_pass — a single watchdog pass with a FRESH state and log (escalation
# dedupe and restart slots never leak between cases).
one_pass() {
  n=$((n+1))
  LAST_LOG="$tmp/wd$n.log"
  local notify_log="$tmp/notify$n.log"
  : > "$notify_log"; : > "$wd_calls"
  WD_STATE="$tmp/state$n" WD_LOG="$LAST_LOG" \
  WD_NOTIFY_CMD="$tmp/bin/notify" wd_notify_log="$notify_log" \
    bash "$script" --once >/dev/null 2>&1
  LAST_NOTIFY="$notify_log"
}
grep_c() { local c; c=$(grep -ca "$1" "$2" 2>/dev/null); echo "${c:-0}"; }

# --- cases --------------------------------------------------------------------

# 1. Running bot: silent — no start, no notify, nothing about chat in the log.
echo running > "$tmp/ct/jarvis-chat"; one_pass
[[ ! -s "$wd_calls" ]] && ok "running bot: no docker start" || nok "running bot triggered a start"
[[ ! -s "$LAST_NOTIFY" ]] && ok "running bot: nothing notified" || nok "running bot notified"
[[ "$(grep_c 'chat' "$LAST_LOG")" == 0 ]] && ok "running bot: log silent" || nok "running bot logged"

# 2. Exited bot: started, and Nathan is told.
echo exited > "$tmp/ct/jarvis-chat"; one_pass
grep -qa 'start jarvis-chat' "$wd_calls" && ok "exited bot: docker start called" || nok "exited bot: no start"
grep -qa 'jarvis-chat was down — restarted it' "$LAST_NOTIFY" && ok "exited bot: restart notified" || nok "exited bot: no notify"
grep -qa 'chat container started' "$LAST_LOG" && ok "exited bot: logged" || nok "exited bot: not logged"

# 3. Start fails (missing container): escalate with the docker-logs pointer.
echo missing > "$tmp/ct/jarvis-chat"; one_pass
grep -qa 'ESCALATION \[chat\]' "$LAST_NOTIFY" && ok "failed start escalates" || nok "failed start did not escalate"
grep -qa 'docker logs jarvis-chat' "$LAST_NOTIFY" && ok "escalation names docker logs" || nok "escalation text too thin"
grep -qa 'was down — restarted' "$LAST_NOTIFY" && nok "failed start claimed a restart" || ok "failed start: no restart claim"

# 4. Hourly cap: three prior attempts in the last hour -> escalate, no start.
n=$((n+1))
st="$tmp/state$n"; mkdir -p "$st/restarts"
for _ in 1 2 3; do date +%s >> "$st/restarts/chat"; done
echo exited > "$tmp/ct/jarvis-chat"
LAST_LOG="$tmp/wd$n.log"; LAST_NOTIFY="$tmp/notify$n.log"
: > "$wd_calls"; : > "$LAST_NOTIFY"
WD_STATE="$st" WD_LOG="$LAST_LOG" WD_NOTIFY_CMD="$tmp/bin/notify" wd_notify_log="$LAST_NOTIFY" \
  bash "$script" --once >/dev/null 2>&1
grep -qa 'ESCALATION \[chat\]' "$LAST_NOTIFY" && ok "cap reached escalates" || nok "cap reached did not escalate"
grep -qa 'still down after' "$LAST_NOTIFY" && ok "escalation says why" || nok "escalation text too thin (cap)"
[[ ! -s "$wd_calls" ]] && ok "cap reached: no further start" || nok "cap reached still started"

# 5. status prints a chat line with the container state.
echo exited > "$tmp/ct/jarvis-chat"
out=$(WD_STATE="$tmp/stateS" WD_LOG="$tmp/wdS.log" WD_NOTIFY_CMD=/bin/true \
  bash "$script" status 2>/dev/null)
grep -qa '^  chat .*jarvis-chat -> exited' <<<"$out" && ok "status shows chat state" || nok "status missing chat line"

echo "-----"
echo "passed $pass, failed $failn"
[[ "$failn" == 0 ]]