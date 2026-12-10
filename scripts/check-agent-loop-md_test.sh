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

TestMissingFileFails
TestMissingStandingHeadingFails
TestYieldInstructionFails
TestSwapInstructionFails
TestMissingReplacementHeadingFails
TestLocalhostLinkFails
TestGoodFixturePasses

[ "$fails" -eq 0 ] && echo "PASS" || { echo "$fails failed"; exit 1; }
