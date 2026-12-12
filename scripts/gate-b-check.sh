#!/usr/bin/env bash
# Gate B result checker (ELR-123, M4.7a).
#
#   scripts/gate-b-check.sh [file]      default docs/runtime/gate-b.md
#
# Says what a passed Gate B record contains, so the verdict is not a
# feeling. Exit 0 when the record is complete and consistent; exit 1 with
# one line per failure otherwise. Required lines ("Key: value"):
#
#   Job:                 a job id
#   PR:                  a github pull URL
#   Ticks:               integer > 0
#   Idle-while-ready:    percentage 0-100
#   Wall time:           duration (1h2m3s, 12m, 90s or H:MM:SS)
#   Shell call over 10 s: op id and seconds, seconds >= 10
#   Approval:            approval id and the word discord
#   Brain slot:          integer
#   last line            "Gate B: PASS" or "Gate B: FAIL <reason>"
#
# A PASS with Idle-while-ready above 20% fails the check.
set -u
cd "$(dirname "$0")/.."

file=${1:-docs/runtime/gate-b.md}
if [ ! -f "$file" ]; then
    echo "gate-b-check: $file: no such file"
    exit 1
fi

fails=0
fail() { fails=$((fails+1)); printf 'gate-b-check: %s\n' "$1"; }

# field KEY -> value of the last "KEY:" line, trimmed
field() {
    grep -E "^$1:" "$file" | tail -n 1 | sed -E "s/^$1:[[:space:]]*//; s/[[:space:]]+\$//"
}
has() { grep -qE "^$1:" "$file"; }

num='[0-9]+(\.[0-9]+)?'

check() { # key, regex, description
    local v
    if ! has "$1"; then fail "missing field: $1"; return 1; fi
    v=$(field "$1")
    if ! printf '%s\n' "$v" | grep -qE "$2"; then
        fail "$1 must be $3 (got: ${v:-empty})"
        return 1
    fi
    return 0
}

check 'Job' '^[A-Za-z0-9][A-Za-z0-9._-]*$' 'a job id'
check 'PR' '^https://github\.com/[^/ ]+/[^/ ]+/pull/[0-9]+$' 'a github pull URL'

if check 'Ticks' '^[0-9]+$' 'an integer'; then
    [ "$(field 'Ticks')" -gt 0 ] 2>/dev/null || fail "Ticks must be > 0 (got: $(field 'Ticks'))"
fi

idle=""
if check 'Idle-while-ready' "^$num%\$" 'a percentage'; then
    idle=$(field 'Idle-while-ready' | tr -d '%')
    awk -v v="$idle" 'BEGIN{exit !(v<=100)}' || fail "Idle-while-ready must be 0-100% (got: ${idle}%)"
fi

check 'Wall time' "^(($num[hms])+|[0-9]+:[0-9]{2}(:[0-9]{2})?)\$" 'a duration'

key='Shell call over 10 s'
if check "$key" "^[^ ]+[[:space:]]+${num}s?\$" 'an op id and seconds'; then
    secs=$(field "$key" | awk '{s=$NF; sub(/s$/,"",s); print s}')
    awk -v v="$secs" 'BEGIN{exit !(v>=10)}' || fail "$key: seconds must be >= 10 (got: $secs)"
fi

check 'Approval' '^[^ ]+[[:space:]]+discord$' 'an approval id and discord'
check 'Brain slot' '^[0-9]+$' 'an integer'

last=$(grep -v '^[[:space:]]*$' "$file" | tail -n 1)
case "$last" in
    'Gate B: PASS')
        if [ -n "$idle" ] && awk -v v="$idle" 'BEGIN{exit !(v>20)}'; then
            fail "Gate B: PASS with Idle-while-ready ${idle}% (limit 20%)"
        fi
        ;;
    'Gate B: FAIL '?*) ;;
    *) fail "last line must be 'Gate B: PASS' or 'Gate B: FAIL <reason>' (got: $last)" ;;
esac

[ "$fails" -eq 0 ]
