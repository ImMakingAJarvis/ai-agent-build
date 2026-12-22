#!/usr/bin/env bash
# Tests for check-agent-claude-md.sh. Run: bash scripts/check-agent-claude-md_test.sh
set -u
here="$(cd "$(dirname "$0")" && pwd)"
check="$here/check-agent-claude-md.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fails=0

# A doc that passes: every required heading, no stale facts.
good_doc() {
  cat <<'DOC'
# The agent's own CLAUDE.md
## Definition of done
## Service specs
## Standing rules from the owner
## Secrets
## Keep notes
## Home Assistant
## Before a PR: impact check
## PR review

The work board is Plane. The prefixes live in PLANE_PROJECTS in
~/.config/jarvis/agent.env, and that file is the source of truth.
The dashboard container owns :8080; task-runner has no listener.
DOC
}

expect() { # expect <want-exit> <label> <file>
  local want="$1" label="$2" file="$3" got
  bash "$check" "$file" >/dev/null 2>&1; got=$?
  if [ "$got" -ne "$want" ]; then
    echo "FAIL: $label: expected exit $want, got $got"
    fails=$((fails + 1))
  fi
}

# 1. the good doc passes
printf '%s\n' "$(good_doc)" > "$tmp/good.md"
expect 0 "good doc" "$tmp/good.md"

# 2. a hard-coded Plane prefix list fails (the 2026-12-21 drift)
{ good_doc; echo; echo "Each epic is its own Plane project (currently E2E, TST, NBR, MOE, QDB — see NOTES)."; } > "$tmp/prefixes.md"
expect 1 "prefix enumeration" "$tmp/prefixes.md"

# 3. task-runner given a port fails (the other 2026-12-21 drift)
{ good_doc; echo; echo "- **Services**: task-runner (kanban; dashboard on :8080)."; } > "$tmp/port.md"
expect 1 "task-runner port claim" "$tmp/port.md"

# 3b. the same error as it was actually written — the port wrapped onto
# the next line, so the check has to look at paragraphs, not lines.
{ good_doc; echo; echo "- **Services**: \`agent-run\` (job loop),"; echo "  \`task-runner\` (kanban; dashboard on"; echo "  :8080), \`jarvis-memory\` (:8101)."; } > "$tmp/port2.md"
expect 1 "task-runner port claim, wrapped" "$tmp/port2.md"

# 3c. the corrected wording passes: task-runner named, port named, and
# the doc says plainly that task-runner has no listener.
{ good_doc; echo; echo "- **Host services (systemd)**: \`task-runner\` (the kanban"; echo "  \`run_task\` loop — it has no listener of its own)."; } > "$tmp/port3.md"
expect 0 "task-runner, correctly disclaimed" "$tmp/port3.md"

# 4. a localhost link target fails
{ good_doc; echo; echo "See [the board](http://localhost:8080/kanban)."; } > "$tmp/local.md"
expect 1 "localhost link" "$tmp/local.md"

# 5. a missing file fails
expect 1 "missing file" "$tmp/nope.md"

if [ "$fails" -eq 0 ]; then
  echo "ok: check-agent-claude-md_test.sh (8 cases)"
  exit 0
fi
exit 1