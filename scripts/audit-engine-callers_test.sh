#!/usr/bin/env bash
# Tests for scripts/audit-engine-callers.sh (ELR-119, M4.6a).
#
#   bash scripts/audit-engine-callers_test.sh
#
# Three checks:
#   TestAllSevenCallersListed    one row per caller, all seven listed
#   TestEveryRowIsPinnedOrUnpinned  well-formed rows, valid status, real line
#   TestDocTableMatchesScript    the table embedded in
#                                docs/runtime/engine-callers.md equals the
#                                script's output, so the doc cannot drift
set -u
cd "$(dirname "$0")/.."

SCRIPT=scripts/audit-engine-callers.sh
DOC=docs/runtime/engine-callers.md
CALLERS="cmd/worker internal/planworker cmd/jarvis-ha scripts/voice_service.py cmd/jarvis-chat cmd/jarvis-reply cmd/superagent"

pass=0
fail=0
ok()  { pass=$((pass+1)); printf 'ok   - %s\n' "$1"; }
bad() { fail=$((fail+1)); printf 'FAIL - %s\n' "$1"; }

out=$(bash "$SCRIPT") || {
    bad "script exited non-zero"
    printf '%s\n' "$out"
    echo
    echo "0 passed, $fail failed"
    exit 1
}

TestAllSevenCallersListed() {
    local lines want
    lines=$(printf '%s\n' "$out" | wc -l)
    if [ "$lines" -eq 7 ]; then
        ok "exactly 7 rows"
    else
        bad "want 7 rows, got $lines"
    fi
    for want in $CALLERS; do
        if printf '%s\n' "$out" | cut -d'|' -f1 | grep -qx -- "$want"; then
            ok "listed: $want"
        else
            bad "caller missing from output: $want"
        fi
    done
}

TestEveryRowIsPinnedOrUnpinned() {
    local line caller rest loc status how file lineno
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        caller=${line%%|*}; rest=${line#*|}
        loc=${rest%%|*};    rest=${rest#*|}
        status=${rest%%|*}; how=${rest#*|}
        file=${loc%:*};    lineno=${loc##*:}
        if [ -z "$file" ] || [ "$file" = "$loc" ]; then
            bad "$caller: '$loc' is not file:line"; continue
        fi
        if ! printf '%s' "$lineno" | grep -qE '^[0-9]+$'; then
            bad "$caller: line '$lineno' is not numeric"; continue
        fi
        if [ ! -f "$file" ]; then
            bad "$caller: file $file does not exist"; continue
        fi
        if [ "$(wc -l < "$file")" -lt "$lineno" ]; then
            bad "$caller: $file has fewer than $lineno lines"; continue
        fi
        case $status in
            pinned | unpinned | runtime-first) : ;;
            *) bad "$caller: status '$status' is not pinned|unpinned|runtime-first"; continue ;;
        esac
        if [ -z "$how" ]; then
            bad "$caller: empty how"; continue
        fi
        ok "row: $caller ($status at $loc)"
    done <<< "$out"
}

TestDocTableMatchesScript() {
    if [ ! -f "$DOC" ]; then
        bad "doc missing: $DOC"
        return
    fi
    local doc_table
    doc_table=$(sed -n '/audit-table:begin/,/audit-table:end/p' "$DOC" | sed '1d;$d' | sed -e '/^[[:space:]]*```/d')
    if [ "$doc_table" = "$out" ]; then
        ok "doc table equals script output"
    else
        bad "doc table differs from script output:"
        diff <(printf '%s\n' "$out") <(printf '%s\n' "$doc_table") | head -n 20 || true
    fi
}

TestAllSevenCallersListed
TestEveryRowIsPinnedOrUnpinned
TestDocTableMatchesScript

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
