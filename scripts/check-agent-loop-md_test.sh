#!/usr/bin/env bash
# check-agent-loop-md_test.sh — fixture tests for scripts/check-agent-loop-md.sh (ELR-135).
set -u
here="$(cd "$(dirname "$0")" && pwd)"
check="$here/check-agent-loop-md.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fail=0

STANDING="Definition of done|Service specs|Standing rules from the owner|Secrets|Keep notes|Home Assistant|Before you call a PR done|PR review"
REPLACE="Waiting and wake|Approvals|Snapshots and resume|Slots and the brain|Hooks|Instruction files"

# good_fixture <path> [skip-heading]: a passing doc, optionally without one heading.
good_fixture() {
  local f="$1" skip="${2:-}" h
  : >"$f"
  local IFS='|'
  for h in $STANDING $REPLACE; do
    [ "$h" = "$skip" ] && continue
    printf '## %s\n\nText about it.\n\n' "$h" >>"$f"
  done
}

# expect <name> <file> <want-rc> <substring-of-output|->
expect() {
  local name="$1" f="$2" want="$3" sub="$4" out rc
  out="$(bash "$check" "$f" 2>&1)"; rc=$?
  if [ "$rc" -ne "$want" ]; then echo "FAIL $name: exit $rc, want $want: $out"; fail=1; return; fi
  if [ "$sub" != "-" ] && ! printf '%s\n' "$out" | grep -qF -- "$sub"; then
    echo "FAIL $name: output lacks '$sub': $out"; fail=1; return
  fi
  echo "ok   $name"
}

TestMissingFileFails() { expect TestMissingFileFails "$tmp/nope.md" 1 "file is missing"; }
TestMissingStandingHeadingFails() {
  good_fixture "$tmp/a.md" "Home Assistant"
  expect TestMissingStandingHeadingFails "$tmp/a.md" 1 "standing-rule heading missing: Home Assistant"
}
TestYieldInstructionFails() {
  good_fixture "$tmp/b.md"; echo 'Run `jarvis-jobs yield $ID --wait-on x`.' >>"$tmp/b.md"
  expect TestYieldInstructionFails "$tmp/b.md" 1 "jarvis-jobs yield"
}
TestSwapInstructionFails() {
  good_fixture "$tmp/c.md"; echo 'Run jarvis-swap handoff first.' >>"$tmp/c.md"
  expect TestSwapInstructionFails "$tmp/c.md" 1 "jarvis-swap"
}
TestMissingReplacementHeadingFails() {
  good_fixture "$tmp/d.md" "Snapshots and resume"
  expect TestMissingReplacementHeadingFails "$tmp/d.md" 1 "replacement heading missing: Snapshots and resume"
}
TestLocalhostLinkFails() {
  good_fixture "$tmp/e.md"; echo 'See [dash](http://localhost:8080/map).' >>"$tmp/e.md"
  expect TestLocalhostLinkFails "$tmp/e.md" 1 "localhost"
  good_fixture "$tmp/e2.md"; echo 'See http://127.0.0.1:8080/map.' >>"$tmp/e2.md"
  expect TestLocalhostLinkFails-127 "$tmp/e2.md" 1 "localhost"
}
TestGoodFixturePasses() {
  good_fixture "$tmp/g.md"; echo 'See [dash](http://111.1.2.27:8080/map).' >>"$tmp/g.md"
  expect TestGoodFixturePasses "$tmp/g.md" 0 -
}

TestMissingFileFails; TestMissingStandingHeadingFails; TestYieldInstructionFails
TestSwapInstructionFails; TestMissingReplacementHeadingFails; TestLocalhostLinkFails
TestGoodFixturePasses
exit "$fail"
