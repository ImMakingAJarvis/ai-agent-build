#!/usr/bin/env bash
# jarvis-swap-planning_test.sh — `out --planning` against stubs: nothing
# touches the real brain, docker or loopd. Checks:
#   1. a missing engine image aborts before the brain is stopped,
#   2. with the image, the brain stops first and then the engine starts,
#   3. an open window is refused, not joined,
#   4. `in` stops the planner engine before it starts the brain.
set -u

REPO="$(cd "$(dirname "$0")/.." && pwd)"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
export HOME="$WORK" SWAP_WINDOW_STATE="$WORK/window.json" JARVIS_SWAP_SOURCE_ONLY=1
# shellcheck source=/dev/null
source "$REPO/scripts/jarvis-swap"

CALLS="$WORK/calls"; IMAGE=1; BRAIN=1; MAINT=0
docker() {
  case "$1 ${2:-}" in
    "image inspect") [[ $IMAGE == 1 ]]; return ;;
  esac
  echo "docker $*" >> "$CALLS"
  [[ "$1 ${2:-}" == "stop jarvis-engine" ]] && BRAIN=0
  [[ "$1 ${2:-}" == "start jarvis-engine" ]] && BRAIN=1
  return 0
}
jarvis-watchdog() { [[ "$2" == status && $MAINT == 1 ]] && echo "maintenance active: x"; return 0; }
jarvis-jobs() { return 0; }
notify() { :; }
wait_vram() { return 0; }
api_check() { return 0; }
loopd_call() { return 0; }
brain_up() { [[ $BRAIN == 1 ]]; }
wait_health() { return 0; }
fail=0
check() { if eval "$2"; then echo "ok   - $1"; else echo "FAIL - $1"; cat "$CALLS"; fail=1; fi; }

: > "$CALLS"; IMAGE=0
cmd_out --planning --force >/dev/null; rc=$?
check "no image: aborts with the brain up" '[[ $rc != 0 && $BRAIN == 1 && ! -s "$CALLS" && ! -f "$SWAP_WINDOW_STATE" ]]'

: > "$CALLS"; IMAGE=1
cmd_out --planning --force >/dev/null; rc=$?
check "opens" '[[ $rc == 0 && $BRAIN == 0 ]] && grep -q "\"planning\"" "$SWAP_WINDOW_STATE"'
check "brain stops, then the engine starts" '[[ "$(sed -n 1p "$CALLS")" == "docker stop jarvis-engine" ]] && sed -n 2p "$CALLS" | grep -q -- "--no-build.*planner-engine"'

MAINT=1
cmd_out --planning --force >/dev/null; rc=$?
check "an open window is refused" '[[ $rc != 0 ]]'

: > "$CALLS"
cmd_in >/dev/null
check "in stops the engine before the brain starts" '(( $(grep -n "stop jarvis-planner-engine" "$CALLS" | cut -d: -f1) < $(grep -n "start jarvis-engine" "$CALLS" | cut -d: -f1) ))'
exit $fail
