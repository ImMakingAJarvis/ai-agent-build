#!/usr/bin/env bash
# check-agent-loop-md.sh [file] — keeps docs/agent-loop.md honest (ELR-135, M4.10a).
# Exit 1 with one FAIL line per problem; exit 0 when the doc is fine.
#   1. the file exists
#   2. every standing-rule heading of docs/agent-claude.md is present
#   3. no blocking-harness workaround is taught as an instruction
#   4. a heading exists for each replacement concept
#   5. no localhost / 127.0.0.1 link target
set -u

here="$(cd "$(dirname "$0")" && pwd)"
file="${1:-$here/../docs/agent-loop.md}"
rc=0
bad() { echo "FAIL: $*"; rc=1; }

if [ ! -f "$file" ]; then
  bad "$file: file is missing"
  exit 1
fi

# has_heading <text>: a markdown heading line containing the text.
has_heading() { grep -E '^#{1,6}[[:space:]]' "$file" | grep -qiF -- "$1"; }

for h in "Definition of done" "Service specs" "Standing rules from the owner" \
  "Secrets" "Keep notes" "Home Assistant" "Before you call a PR done" "PR review"; do
  has_heading "$h" || bad "standing-rule heading missing: $h"
done

for w in 'jarvis-jobs yield' 'jarvis-swap' 'jarvis-mq listen' 'MACHINE SNAPSHOT' '--wait-on'; do
  grep -qF -- "$w" "$file" && bad "teaches a blocking-harness workaround: $w"
done

for h in "Waiting and wake" "Approvals" "Snapshots and resume" "Slots and the brain" \
  "Hooks" "Instruction files"; do
  has_heading "$h" || bad "replacement heading missing: $h"
done

if grep -nE '(https?://|\]\()(localhost|127\.0\.0\.1)' "$file" >/dev/null; then
  bad "localhost/127.0.0.1 used as a link target (use 111.1.2.27)"
fi

exit "$rc"
