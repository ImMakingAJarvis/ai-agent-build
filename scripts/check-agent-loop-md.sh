#!/usr/bin/env bash
# Check that docs/agent-loop.md says what it must and nothing it must not.
# Usage: check-agent-loop-md.sh [file]   (default docs/agent-loop.md)
# Exit 1 with one line per failure.
set -u

f="${1:-docs/agent-loop.md}"
fail=0
say() { echo "FAIL: $f: $*"; fail=1; }

if [ ! -f "$f" ]; then
  say "file is missing"
  exit 1
fi

has_heading() { grep -Eiq "^#{1,6}[[:space:]]+$1" "$f"; }

# (2) standing-rule headings carried over from docs/agent-claude.md
for h in "Definition of done" "Service specs" "Standing rules from the owner" \
  "Secrets" "Keep notes" "Home Assistant" "Before you call a PR done" "PR review"; do
  has_heading "$h" || say "missing standing-rule heading: $h"
done

# (3) blocking-harness workarounds must not be taught
for p in 'jarvis-jobs yield' 'jarvis-swap' 'jarvis-mq listen' 'MACHINE SNAPSHOT' '--wait-on'; do
  grep -Fq -- "$p" "$f" && say "still teaches blocking-harness workaround: $p"
done

# (4) a heading for each replacement
for h in "Waiting and wake" "Approvals" "Snapshots and resume" "Slots and the brain" \
  "Hooks" "Instruction files"; do
  has_heading "$h" || say "missing replacement heading: $h"
done

# (5) no localhost link targets
if grep -Eiq '\]\([^)]*(localhost|127\.0\.0\.1)|(href|src)=["'\''][^"'\'']*(localhost|127\.0\.0\.1)|<https?://(localhost|127\.0\.0\.1)' "$f"; then
  say "link target uses localhost or 127.0.0.1"
fi

exit "$fail"
