#!/usr/bin/env bash
# Tests for scripts/gate-b-check.sh (ELR-123, M4.7a).
#
#   bash scripts/gate-b-check_test.sh
set -u
cd "$(dirname "$0")/.."

SCRIPT=scripts/gate-b-check.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
fail=0
ok()  { pass=$((pass+1)); printf 'ok   - %s\n' "$1"; }
bad() { fail=$((fail+1)); printf 'FAIL - %s\n' "$1"; }

# good [verdict] -> writes a good fixture to $tmp/f
good() {
    cat > "$tmp/f" <<EOT
# Gate B record
Job: elr-m4-7-gate-b
PR: https://github.com/ImMakingAJarvis/ai-agent-build/pull/310
Ticks: 42
Idle-while-ready: 8%
Wall time: 1h12m5s
Shell call over 10 s: op-17 14.5s
Approval: appr-3 discord
Brain slot: 1
${1:-Gate B: PASS}
EOT
}

# without FIELD -> fixture lacking that line; set FIELD VALUE -> replaced line
without() { good; grep -v "^$1:" "$tmp/f" > "$tmp/g"; # keep verdict last
    mv "$tmp/g" "$tmp/f"; }
setf() { good; sed -i "s|^$1:.*|$1: $2|" "$tmp/f"; }

wantfail() { # name; runs checker on $tmp/f
    local out
    if out=$(bash "$SCRIPT" "$tmp/f" 2>&1); then bad "$1 (exit 0)"; else ok "$1"; fi
    LAST=$out
}
wantpass() {
    local out
    if out=$(bash "$SCRIPT" "$tmp/f" 2>&1); then ok "$1"; else bad "$1: $out"; fi
}

TestMissingFileFails() {
    if bash "$SCRIPT" "$tmp/nope" >/dev/null 2>&1; then bad "missing file passed"; else ok "missing file fails"; fi
}

TestMissingFieldFails() {
    local f
    for f in 'Job' 'PR' 'Ticks' 'Idle-while-ready' 'Wall time' 'Shell call over 10 s' 'Approval' 'Brain slot'; do
        without "$f"
        wantfail "missing $f fails"
        case "$LAST" in *"$f"*) ok "  names $f" ;; *) bad "  message does not name $f: $LAST" ;; esac
    done
    good "Gate B: maybe"
    wantfail "bad last line fails"
    good; sed -i '$d' "$tmp/f"
    wantfail "missing verdict line fails"
}

TestPrUrlMustBeGithubPull() {
    setf PR 'https://gitlab.com/a/b/pull/3'; wantfail "non-github PR fails"
    setf PR 'https://github.com/a/b/issues/3'; wantfail "github issue URL fails"
    setf PR '#310'; wantfail "bare PR number fails"
}

TestShellCallUnder10sFails() {
    setf 'Shell call over 10 s' 'op-17 9.9s'; wantfail "9.9s fails"
    setf 'Shell call over 10 s' 'op-17 10s'; wantpass "10s passes"
    setf 'Shell call over 10 s' '14.5s'; wantfail "no op id fails"
}

TestApprovalMustBeDiscord() {
    setf Approval 'appr-3 terminal'; wantfail "non-discord approval fails"
    setf Approval 'discord'; wantfail "approval without id fails"
}

TestPassWithHighIdleFails() {
    setf Idle-while-ready '20.5%'; wantfail "PASS at 20.5% idle fails"
    setf Idle-while-ready '20%'; wantpass "PASS at 20% idle passes"
    setf Idle-while-ready '140%'; wantfail "idle above 100 fails"
}

TestFailVerdictWithReasonPasses() {
    good "Gate B: FAIL idle 35% while ready"; setf Idle-while-ready '35%'
    echo "Gate B: FAIL idle 35% while ready" >> "$tmp/f"; sed -i '0,/^Gate B: PASS$/{/^Gate B: PASS$/d}' "$tmp/f"
    wantpass "FAIL with reason passes"
    good "Gate B: FAIL"; wantfail "FAIL without reason fails"
}

TestGoodFixturePasses() {
    good; wantpass "good fixture passes"
}

TestMissingFileFails
TestMissingFieldFails
TestPrUrlMustBeGithubPull
TestShellCallUnder10sFails
TestApprovalMustBeDiscord
TestPassWithHighIdleFails
TestFailVerdictWithReasonPasses
TestGoodFixturePasses

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
