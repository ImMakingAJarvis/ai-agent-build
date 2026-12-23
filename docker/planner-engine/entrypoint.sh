#!/bin/bash
# Runs tandem-server, and stops it when nobody is planning any more.
#
# The planner refreshes HOLD_FILE every 20 s while a window is open. A stale
# one means the planner died: this engine then exits by itself, so the brain
# never comes back to a card that is still full, even if resourced (which
# closes the window on the same signal) is down too.
set -u

"$@" &
srv=$!
trap 'kill -TERM "$srv" 2>/dev/null' TERM INT

started=$(date +%s)
while kill -0 "$srv" 2>/dev/null; do
  sleep 10 &
  wait $!
  [[ -n "${HOLD_FILE:-}" ]] || continue
  now=$(date +%s)
  beat=$(stat -c %Y "$HOLD_FILE" 2>/dev/null || echo 0)
  (( beat > started )) || beat=$started
  if (( now - beat > ${HOLD_STALE_S:-300} )); then
    echo "planner-engine: $HOLD_FILE is stale, the planner is gone; stopping" >&2
    kill -TERM "$srv" 2>/dev/null
    for _ in $(seq 30); do kill -0 "$srv" 2>/dev/null || break; sleep 1; done
    kill -KILL "$srv" 2>/dev/null
    break
  fi
done
wait "$srv"
