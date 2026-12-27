#!/usr/bin/env bash
# jarvis-swap-log_test.sh — the writer-side timestamp contract. Sources
# jarvis-swap with JARVIS_SWAP_SOURCE_ONLY=1 and uses a private HOME/log, so
# the real swap log and brain are never touched.
set -u

REPO="$(cd "$(dirname "$0")/.." && pwd)"
WORK=$(mktemp -d)
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT
mkdir -p "$WORK/home"
export HOME="$WORK/home"
export JARVIS_SWAP_SOURCE_ONLY=1
# shellcheck source=/dev/null
source "$REPO/scripts/jarvis-swap"

LOG="$WORK/swap.log"
: > "$LOG"
output=$(log "timestamp test")
IFS= read -r line < "$LOG"

pass=0
fail=0
ok()  { pass=$((pass + 1)); echo "ok   - $1"; }
bad() { fail=$((fail + 1)); echo "FAIL - $1"; }

if [[ "$line" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([+-][0-9]{4})[[:space:]] ]]; then
  ok "log stamp carries a numeric offset"
else
  bad "log stamp lacks a numeric offset: $line"
fi
if [[ "$output" == "$line" ]]; then
  ok "stdout and log file carry the same stamped line"
else
  bad "stdout and log file differ"
fi

if [[ "$fail" -ne 0 ]]; then
  exit 1
fi
exit 0
