#!/usr/bin/env bash
# Check that the agent's own instruction files still say what they must
# and nothing they must not — the facts that go stale when the machine
# moves and the docs do not.
#
# Usage: check-agent-claude-md.sh [file ...]
#   default: docs/agent-claude.md CLAUDE.md (repo root)
# Exit 1 with one line per failure.
#
# Audit that produced the rules: 2026-12-21, job
# improve-claudemd-machine-state-audit. Two live-verified errors were
# found in these files: a hard-coded Plane prefix list six prefixes
# behind ~/.config/jarvis/agent.env, and task-runner described as
# serving the dashboard on :8080 (it has no listener; the dashboard
# container owns :8080). Rules (2) and (3) below exist so those cannot
# come back silently.
set -u

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/.." && pwd)"

files=("$@")
[ ${#files[@]} -gt 0 ] || files=("$repo/docs/agent-claude.md" "$repo/CLAUDE.md")

fail=0
for f in "${files[@]}"; do
  if [ ! -f "$f" ]; then
    echo "FAIL: $f: file is missing"
    fail=1
    continue
  fi

  has_heading() { grep -Eiq "^#{1,6}[[:space:]]+$1" "$f"; }

  # (1) standing-rule headings — the sections every round relies on.
  # Only required in the agent's own memory file (docs/agent-claude.md);
  # the repo CLAUDE.md carries a different subset.
  case "$(basename "$f")" in
    agent-claude.md)
      for h in "Definition of done" "Service specs" "Standing rules from the owner" \
        "Secrets" "Keep notes" "Home Assistant" "Before a PR: impact check" "PR review"; do
        has_heading "$h" || { echo "FAIL: $f: missing standing-rule heading: $h"; fail=1; }
      done
      ;;
  esac

  # (2) no hard-coded Plane project prefix list. The authoritative list
  # is PLANE_PROJECTS in ~/.config/jarvis/agent.env and it grows with
  # every epic; a copy in a doc is stale within weeks. Flag five or more
  # comma-separated ALL-CAPS identifiers on one line.
  if grep -Eq '\b([A-Z][A-Z0-9]{1,6}, ){4,}[A-Z][A-Z0-9]{1,6}\b' "$f"; then
    echo "FAIL: $f: hard-coded Plane project prefix list — point at PLANE_PROJECTS in ~/.config/jarvis/agent.env instead"
    fail=1
  fi

  # (3) task-runner has no listener; :8080 belongs to the dashboard
  # container. A paragraph that pairs task-runner with a port must say
  # explicitly that it has none — otherwise it reads like the error this
  # audit found ("task-runner (kanban; dashboard on :8080)"). Paragraphs
  # are joined first, because the original error wrapped onto two lines.
  paragraphs="$(awk '
    /^[[:space:]]*$/ { if (p != "") { print p; p = "" } ; next }
    { p = (p == "" ? $0 : p " " $0) }
    END { if (p != "") print p }' "$f")"
  while IFS= read -r para; do
    case "$para" in
      *task-runner*) ;;
      *) continue ;;
    esac
    printf '%s' "$para" | grep -Eq ':[0-9]{4}' || continue
    printf '%s' "$para" | grep -Eqi 'no listener|no port|listens? to nothing' && continue
    echo "FAIL: $f: task-runner paired with a port without saying it has no listener — the dashboard container owns :8080"
    fail=1
  done <<< "$paragraphs"

  # (4) no localhost link targets (owner reads links on his phone).
  if grep -Eiq '\]\([^)]*(localhost|127\.0\.0\.1)|(href|src)=["'\''][^"'\'']*(localhost|127\.0\.0\.1)|<https?://(localhost|127\.0\.0\.1)' "$f"; then
    echo "FAIL: $f: link target uses localhost or 127.0.0.1"
    fail=1
  fi
done

exit "$fail"