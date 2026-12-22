#!/usr/bin/env bash
# Check the agent's standing prose against what must be true.
#
# Usage:
#   check-agent-loop-md.sh [file]        docs/agent-loop.md (default): the
#                                        standing-rule doc, headings, banned
#                                        blocking-harness workarounds.
#   check-agent-loop-md.sh --templates  the round-prompt briefs in bootstrap.sh
#   check-agent-loop-md.sh --installed  the installed briefs in ~/.config/jarvis
#
# The two engine-fact modes exist because the local round brief described the
# brain as "llama.cpp on port 11434" for weeks after the 2026-12-08 Strata
# cutover (specs/engine.md): a brief the model reads every round, written
# from memory, drifts silently. Both modes take their facts from
# specs/engine.md and fail when a brief or an installed file contradicts it.
# (Retired literal fact *values* are a separate gate: specs/facts_drift_test.go.)
# Exit 1 with one line per failure.
set -u

fail=0
nfail=0
say() { echo "FAIL: $f: $*"; fail=1; nfail=$((nfail+1)); }

case "${1:-}" in
  --templates|--installed) mode="$1"; shift ;;
  *) mode="doc" ;;
esac

# --- engine-fact modes ------------------------------------------------------
if [ "$mode" != "doc" ]; then
  here="$(cd "$(dirname "$0")" && pwd)"
  root="$(cd "$here/.." && pwd)"
  espec="${ENGINE_SPEC:-$root/specs/engine.md}"
  # Engine facts read out of the spec, so the briefs and the spec cannot
  # disagree without this check noticing.
  port="" container="" ctx=""
  if [ -f "$espec" ]; then
    port="$(grep -m1 '^ports:' "$espec" | grep -oE '[0-9]{4,5}' | head -1)"
    container="$(grep -m1 -o 'container [A-Za-z0-9_-]*' "$espec" | awk '{print $2}')"
    ctx="$(grep -oE '[0-9]+K context' "$espec" | head -1 | grep -oE '^[0-9]+K')"
  fi

  # Prose that stopped being true; none of it may appear in a round brief.
  retired=(
    'llama.cpp on port 11434'
    'pkill llama-server'
    'the 27B brain'
    'Qwen3.8'
  )

  # $1 = label, $2 = file, $3 = text.
  check_engine_facts() {
    local label="$1" file="$2" text="$3" req tok
    f="$label"
    for tok in "${retired[@]}"; do
      grep -Fq -- "$tok" <<<"$text" && say "stale engine fact: \"$tok\" (specs/engine.md: $(sed -n 's/^name: //p' "$espec" | head -1))"
    done
    # The local brief is the one that talks the model out of killing the
    # engine; it has to name the real one.
    if grep -q 'You ARE the local brain' <<<"$text"; then
      for req in Strata "$port" "$container"; do
        [ -n "$req" ] || continue
        grep -Fq -- "$req" <<<"$text" || say "does not name the brain as \"$req\""
        # A required token the spec itself no longer states means the spec
        # moved and this check has to follow, not the brief.
        grep -Fq -- "$req" "$espec" || say "specs/engine.md no longer states \"$req\" — update this check"
      done
      if [ -n "$ctx" ]; then
        grep -Fq -- "$ctx" <<<"$text" || say "does not state the brain's context ($ctx)"
        grep -Eo '\b[0-9]+K tokens' <<<"$text" | grep -Fqv -- "$ctx" \
          && say "states a context that is not the brain's ($ctx)"
      fi
    fi
  }

  if [ "$mode" = "--templates" ]; then
    tpl="${1:-$root/bootstrap.sh}"
    if [ ! -f "$tpl" ]; then
      echo "FAIL: $tpl: template file is missing"; exit 1
    fi
    for tag in L I S O; do
      block="$(sed -n "/^cat <<'STAGE3${tag}_EOF'\$/,/^STAGE3${tag}_EOF\$/p" "$tpl")"
      [ -n "$block" ] || { echo "FAIL: $tpl: no STAGE3${tag} block"; nfail=$((nfail+1)); continue; }
      check_engine_facts "$tpl STAGE3$tag" "$tpl" "$block"
    done
    [ "$nfail" -eq 0 ] && echo "ok: the round-prompt briefs in $tpl match specs/engine.md"
    [ "$nfail" -eq 0 ] || exit 1
    exit 0
  fi

  dir="${1:-$HOME/.config/jarvis}"
  if [ ! -d "$dir" ]; then
    echo "FAIL: $dir: no installed briefs here"; exit 1
  fi
  for name in stage3-local.txt stage3-igpu.txt stage3-sonnet.txt stage3-opus.txt; do
    [ -f "$dir/$name" ] || continue
    check_engine_facts "$dir/$name" "$dir/$name" "$(cat "$dir/$name")"
  done
  [ "$nfail" -eq 0 ] && echo "ok: the installed briefs in $dir match specs/engine.md"
  [ "$nfail" -eq 0 ] || exit 1
  exit 0
fi

# --- doc mode (default) -----------------------------------------------------
f="${1:-docs/agent-loop.md}"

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
