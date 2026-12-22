#!/usr/bin/env bash
# Tests for check-agent-loop-md.sh. Run: bash scripts/check-agent-loop-md_test.sh
set -u
here="$(cd "$(dirname "$0")" && pwd)"
check="$here/check-agent-loop-md.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fails=0

good() {
  cat <<'DOC'
# The agent loop
## Definition of done
## Service specs
## Standing rules from the owner
## Secrets
## Keep notes
## Home Assistant
## Before you call a PR done
## PR review
## Waiting and wake
The loop parks a task on an op, approval, model, child or user.
## Approvals
## Snapshots and resume
## Slots and the brain
## Hooks
## Instruction files
See [dashboard](http://111.1.2.27:8080/map).
DOC
}

# expect <name> <want-exit> <file> [grep-pattern-in-output]
expect() {
  local name="$1" want="$2" file="$3" pat="${4:-}" out rc
  out="$(bash "$check" "$file" 2>&1)"; rc=$?
  if [ "$rc" -ne "$want" ] || { [ -n "$pat" ] && ! grep -Fq -- "$pat" <<<"$out"; }; then
    echo "FAIL $name: exit $rc (want $want), output: $out"; fails=$((fails+1))
  else
    echo "ok   $name"
  fi
}

TestMissingFileFails() { expect "$FUNCNAME" 1 "$tmp/nope.md" "missing"; }
TestMissingStandingHeadingFails() {
  good | grep -v '^## Secrets' >"$tmp/a.md"; expect "$FUNCNAME" 1 "$tmp/a.md" "Secrets"; }
TestYieldInstructionFails() {
  { good; echo 'Run `jarvis-jobs yield` then --wait-on c1.'; } >"$tmp/b.md"
  expect "$FUNCNAME" 1 "$tmp/b.md" "jarvis-jobs yield"; }
TestSwapInstructionFails() {
  { good; echo 'Run jarvis-swap handoff.'; } >"$tmp/c.md"; expect "$FUNCNAME" 1 "$tmp/c.md" "jarvis-swap"; }
TestMissingReplacementHeadingFails() {
  good | grep -v '^## Hooks' >"$tmp/d.md"; expect "$FUNCNAME" 1 "$tmp/d.md" "Hooks"; }
TestLocalhostLinkFails() {
  { good; echo 'See [x](http://localhost:8080/map).'; } >"$tmp/e.md"; expect "$FUNCNAME" 1 "$tmp/e.md" "localhost"; }
TestGoodFixturePasses() { good >"$tmp/g.md"; expect "$FUNCNAME" 0 "$tmp/g.md"; }

# --- engine-fact modes: the briefs must agree with the engine spec ----------
# A minimal specs/engine.md stand-in: the check reads its facts from here.
cat >"$tmp/engine.md" <<'SPEC'
---
name: Brain engine (Strata, Qwen4-35B-A3B)
ports: ["11434 (127.0.0.1; container jarvis-engine, internal port 8080)"]
---

## Purpose

Strata (`ghcr.io/niko1221/strata`) in the `jarvis-engine` container,
256K context.
SPEC

# brief_tpl <file> <local-brief-text>: a bootstrap.sh with four stage3 blocks.
brief_tpl() {
  local out="$1" local_text="$2" tag
  : >"$out"
  for tag in L I S O; do
    { echo "{"; echo "cat <<'STAGE3${tag}_EOF'";
      if [ "$tag" = L ]; then printf '%s\n' "$local_text"; else echo "You are the helper."; fi
      echo "STAGE3${tag}_EOF"; } >>"$out"
  done
}

# expect_mode <name> <want-exit> <mode> <arg> [pattern]
expect_mode() {
  local name="$1" want="$2" mode="$3" arg="$4" pat="${5:-}" out rc
  out="$(ENGINE_SPEC="$tmp/engine.md" bash "$check" "$mode" "$arg" 2>&1)"; rc=$?
  if [ "$rc" -ne "$want" ] || { [ -n "$pat" ] && ! grep -Fq -- "$pat" <<<"$out"; }; then
    echo "FAIL $name: exit $rc (want $want), output: $out"; fails=$((fails+1))
  else
    echo "ok   $name"
  fi
}

TestTemplateStaleBrainFails() {
  brief_tpl "$tmp/stale.sh" 'You ARE the local brain (llama.cpp on port 11434).
The window is 128K tokens.'
  expect_mode "$FUNCNAME" 1 --templates "$tmp/stale.sh" "stale engine fact"
}
TestTemplateNoStrataFails() {
  brief_tpl "$tmp/nostrata.sh" 'You ARE the local brain on port 11434 in jarvis-engine, 256K context.'
  expect_mode "$FUNCNAME" 1 --templates "$tmp/nostrata.sh" 'does not name the brain as "Strata"'
}
TestTemplateGoodPasses() {
  brief_tpl "$tmp/good.sh" 'You ARE the local brain: Strata in jarvis-engine on port 11434, 256K context.'
  expect_mode "$FUNCNAME" 0 --templates "$tmp/good.sh" "match specs/engine.md"
}
TestInstalledStaleFails() {
  mkdir -p "$tmp/conf"
  printf 'You ARE the local brain (llama.cpp on port 11434).\n' >"$tmp/conf/stage3-local.txt"
  expect_mode "$FUNCNAME" 1 --installed "$tmp/conf" "stale engine fact"
}
TestInstalledGoodPasses() {
  mkdir -p "$tmp/conf2"
  printf 'You ARE the local brain: Strata in jarvis-engine on port 11434, 256K context.\n' \
    >"$tmp/conf2/stage3-local.txt"
  expect_mode "$FUNCNAME" 0 --installed "$tmp/conf2" "match specs/engine.md"
}

TestMissingFileFails
TestMissingStandingHeadingFails
TestYieldInstructionFails
TestSwapInstructionFails
TestMissingReplacementHeadingFails
TestLocalhostLinkFails
TestGoodFixturePasses
TestTemplateStaleBrainFails
TestTemplateNoStrataFails
TestTemplateGoodPasses
TestInstalledStaleFails
TestInstalledGoodPasses

[ "$fails" -eq 0 ] && echo "PASS" || { echo "$fails failed"; exit 1; }
