#!/usr/bin/env bash
# entrypoint_test.sh — the planner engine's entrypoint with a stand-in server:
# a crash restarts it, a clean stop and a stale marker do not.
set -u
here="$(cd "$(dirname "$0")" && pwd)"
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
fail=0
check() { if [[ "$2" == "$3" ]]; then echo "ok   - $1"; else echo "FAIL - $1: got $2, want $3"; fail=1; fi; }
printf '#!/bin/bash\necho x >> %s/runs\n%s\n' "$work" '[[ -n "${LIVE:-}" ]] && exec sleep 60; exit 134' > "$work/server"
chmod +x "$work/server"

POLL_S=0.1 MAX_RESTARTS=2 "$here/entrypoint.sh" "$work/server" 2>/dev/null; rc=$?
check "a crash restarts it, up to the limit" "$(wc -l < "$work/runs") $rc" "3 134"

: > "$work/runs"
LIVE=1 POLL_S=0.1 HOLD_FILE="$work/none" HOLD_STALE_S=1 "$here/entrypoint.sh" "$work/server" 2>/dev/null; rc=$?
check "a stale marker stops it for good" "$(wc -l < "$work/runs") $rc" "1 143"

: > "$work/runs"
LIVE=1 POLL_S=0.1 "$here/entrypoint.sh" "$work/server" 2>/dev/null & pid=$!
sleep 1; kill -TERM $pid; wait $pid; rc=$?
check "docker stop is not a crash" "$(wc -l < "$work/runs") $rc" "1 143"
exit $fail
