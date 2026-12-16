#!/usr/bin/env bash
# board-hook.sh — message board: mid-round delivery via `jarvis-mq board hook`
# (plugins plan plg-16). Claude Code pipes the hook JSON on stdin; the Go side
# reads it, delivers unread posts, claims Edit|Write paths and blocks a Stop
# when a question is unanswered. The claim_ignore list (notes/ by default)
# lives in the `board hook` settings, not here.
#
# Fail open: only a deliberate block (exit 2) stops the tool. A missing
# jarvis-mq, no job id, Redis down, plugin off, a crash or a 3 s timeout all
# exit 0 and let the round continue.
#
# Caveat: jarvis-mq also exits 2 on usage errors — and until plg-18's board.go
# is installed, `board hook` is "unknown command". A bare rc==2 would then
# false-block every Edit/Write on the machine, so stderr is captured and a
# block is only honoured when its output is not a usage dump; the block
# message (if any) is replayed to stderr so the model sees why.
[[ -n "${JARVIS_JOB_ID:-}" ]] || exit 0
command -v jarvis-mq >/dev/null 2>&1 || exit 0

errf=$(mktemp 2>/dev/null) || exit 0
timeout 3 jarvis-mq board hook 2>"$errf"
rc=$?
if (( rc == 2 )) && ! grep -q 'unknown command\|unknown board subcommand' "$errf"; then
  [[ -s "$errf" ]] && cat "$errf" >&2
  rm -f "$errf"
  exit 2
fi
rm -f "$errf"
exit 0
