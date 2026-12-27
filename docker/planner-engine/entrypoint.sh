#!/bin/bash
# Runs tandem-server, restarts it when it crashes, and stops it when nobody is
# planning any more.
#
# The planner refreshes HOLD_FILE every 20 s while a window is open. A stale
# one means the planner died: this engine then exits by itself, so the brain
# never comes back to a card that is still full, even if resourced (which
# closes the window on the same signal) is down too.
#
# A crash (tandem.cpp aborted on an illegal GPU memory access, 2026-12-23)
# costs a reload of about 45 s, up to MAX_RESTARTS times per window.
set -u

started=$(date +%s)
stopping=0
srv=""
trap 'stopping=1; kill -TERM "$srv" 2>/dev/null' TERM INT

stale() {
  [[ -n "${HOLD_FILE:-}" ]] || return 1
  local beat now
  now=$(date +%s)
  beat=$(stat -c %Y "$HOLD_FILE" 2>/dev/null || echo 0)
  (( beat > started )) || beat=$started
  (( now - beat > ${HOLD_STALE_S:-300} ))
}

for (( run = 0; ; run++ )); do
  "$@" &
  srv=$!
  while kill -0 "$srv" 2>/dev/null; do
    sleep "${POLL_S:-10}" &
    wait $!
    if [[ $stopping == 0 ]] && stale; then
      echo "planner-engine: $HOLD_FILE is stale, the planner is gone; stopping" >&2
      stopping=1
      kill -TERM "$srv" 2>/dev/null
      for _ in $(seq 30); do kill -0 "$srv" 2>/dev/null || break; sleep 1; done
      kill -KILL "$srv" 2>/dev/null
    fi
  done
  wait "$srv"
  code=$?
  if [[ $stopping == 1 || $code == 0 ]] || (( run >= ${MAX_RESTARTS:-3} )); then
    exit "$code"
  fi
  echo "planner-engine: the server died (exit $code), starting it again" >&2
done
