#!/usr/bin/env bash
# jarvis-swap-wait_test.sh — unit test for jarvis-swap's wait_for_quiet,
# the `--wait` lease primitive that lets an igpu round take the 4090
# between brain rounds (docs/brain-swap.md, "An igpu round leases the
# 4090"). Sources jarvis-swap with JARVIS_SWAP_SOURCE_ONLY=1 and
# redefines jarvis-jobs to report a controlled set of running rounds —
# nothing touches the real brain or the real queue: wait_for_quiet only
# reads the job list. Checks:
#   1. a quiet queue returns 0 immediately (no poll),
#   2. a local round that finishes mid-wait returns 0 on a later poll,
#   3. a round that never finishes returns 1 at the deadline (bounded),
#   4. an igpu round does NOT block the wait (it does not use the brain),
#   5. an unreadable driver counts as local — when in doubt, the wait
#      blocks (same rule as the round guard),
#   6. a photo-tagged local code executor does NOT block the wait: it is
#      not a brain round and must not deadlock the window it awaits,
#   7. the count is the number of ids, not the number of lines (the ids
#      arrive on one line; a line count always said 1).
# SWAP_WAIT_POLL=1 keeps the polls at one second.
set -u

REPO="$(cd "$(dirname "$0")/.." && pwd)"
WORK=$(mktemp -d)
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT

export JARVIS_SWAP_SOURCE_ONLY=1
# shellcheck source=/dev/null
source "$REPO/scripts/jarvis-swap"

LOG="$WORK/swap-test.log"
: > "$LOG"
export SWAP_WAIT_POLL=1

# The controlled job list: $WORK/running holds the ids of running rounds
# (one per line, in the shape `jarvis-jobs list running` prints them);
# $WORK/drivers/<id> holds the spec driver of each (absent = unreadable);
# $WORK/tags/<id> holds the tags line when the job has one.
: > "$WORK/running"
mkdir -p "$WORK/drivers" "$WORK/tags"
jarvis-jobs() {
  case "${1:-}" in
    list)
      if [[ "${2:-}" == "running" ]]; then
        local id
        for id in $(cat "$WORK/running" 2>/dev/null); do
          echo "running  $id  test job"
        done
      fi
      ;;
    show)
      local id="${2:-}"
      echo "status: running"
      echo "id: $id"
      echo "title: test job"
      [[ -f "$WORK/drivers/$id" ]] && echo "driver: $(cat "$WORK/drivers/$id")"
      [[ -f "$WORK/tags/$id" ]] && echo "tags: $(cat "$WORK/tags/$id")"
      true
      ;;
    *) return 0 ;;
  esac
}

pass=0; fail=0
ok()  { pass=$((pass + 1)); echo "ok   - $1"; }
bad() { fail=$((fail + 1)); echo "FAIL - $1"; }

# 1. Quiet queue: 0 immediately, without polling.
: > "$WORK/running"
t0=$SECONDS
wait_for_quiet 5; rc=$?
[[ "$rc" -eq 0 ]] && ok "quiet queue returns 0" || bad "quiet queue returned $rc"
[[ "$((SECONDS - t0))" -le 1 ]] && ok "quiet returns without polling" \
  || bad "quiet returned after $((SECONDS - t0))s (want <=1)"

# 2. One local round, finished after ~2 s: 0 on a later poll.
printf 'jobA\n' > "$WORK/running"
echo local > "$WORK/drivers/jobA"
( sleep 2; : > "$WORK/running" ) &
waiter=$!
wait_for_quiet 15; rc=$?
[[ "$rc" -eq 0 ]] && ok "wait returns 0 once the round finishes" \
  || bad "wait returned $rc once the round finished"
wait "$waiter" 2>/dev/null

# 3. A round that never finishes: 1 at the deadline, not before.
printf 'jobB\n' > "$WORK/running"
echo local > "$WORK/drivers/jobB"
t0=$SECONDS
wait_for_quiet 3; rc=$?
[[ "$rc" -eq 1 ]] && ok "timeout returns 1" || bad "timeout returned $rc"
[[ "$((SECONDS - t0))" -ge 3 ]] && ok "timeout waited the full secs ($((SECONDS - t0))s)" \
  || bad "timeout returned after $((SECONDS - t0))s (< 3)"

# 4. An igpu round runs on the iGPU helper, not the brain: it does not
#    block the wait.
printf 'jobC\n' > "$WORK/running"
echo igpu > "$WORK/drivers/jobC"
wait_for_quiet 3; rc=$?
[[ "$rc" -eq 0 ]] && ok "an igpu round does not block the wait" \
  || bad "an igpu round blocked the wait (rc=$rc)"

# 5. A running round whose driver cannot be read counts as local: the
#    wait blocks (the guard's when-in-doubt rule).
printf 'jobD\n' > "$WORK/running"
wait_for_quiet 2; rc=$?
[[ "$rc" -eq 1 ]] && ok "an unreadable driver counts as local (blocks)" \
  || bad "an unreadable driver did not block (rc=$rc)"

# 6. A photo-tagged job with a local spec driver runs as code, not on the
#    brain: it must not block the swap window it is waiting for.
printf 'jobE\n' > "$WORK/running"
echo local > "$WORK/drivers/jobE"
echo photo > "$WORK/tags/jobE"
wait_for_quiet 2; rc=$?
[[ "$rc" -eq 0 ]] && ok "a photo-tagged code executor does not block the wait" \
  || bad "a photo-tagged code executor blocked the wait (rc=$rc)"

# 7. The count is the number of ids, not the number of lines. The wait
#    logs "N local round(s) in flight (…)": count_local_rounds returns the
#    ids space-separated on ONE line, so a line count always said 1 and the
#    guard's "≥2 rounds" branch was unreachable (live log 2026-12-22:
#    "1 local round(s) in flight (a b c)" with three rounds up).
: > "$WORK/running"
printf 'jobF\njobG\njobH\n' > "$WORK/running"
echo local > "$WORK/drivers/jobF"; echo local > "$WORK/drivers/jobG"; echo local > "$WORK/drivers/jobH"
[[ "$(count_ids "$(count_local_rounds)")" -eq 3 ]] \
  && ok "count_ids counts every id on the one line" \
  || bad "count_ids said $(count_ids "$(count_local_rounds)") for three local rounds"
[[ "$(count_ids "")" -eq 0 ]] && ok "count_ids of an empty list is 0" \
  || bad "count_ids of an empty list said $(count_ids "")"
# The wait still blocks (decision unchanged) and the deadline message now
# names the true count.
: > "$LOG"
wait_for_quiet 2; rc=$?
[[ "$rc" -eq 1 ]] && ok "three local rounds still block the wait" \
  || bad "three local rounds did not block (rc=$rc)"
grep -q "3 local round(s) still in flight" "$LOG" \
  && ok "the deadline message reports the real count" \
  || bad "the deadline message did not report 3: $(grep 'still in flight' "$LOG" | tail -1)"

echo
echo "wait_for_quiet: $pass passed, $fail failed"
[[ "$fail" -eq 0 ]] || exit 1
exit 0