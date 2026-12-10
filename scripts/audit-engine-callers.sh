#!/usr/bin/env bash
# audit-engine-callers.sh — audit table of every brain caller (ELR-119).
#
# Prints one line per caller of the brain engine (llama.cpp, :11434):
#
#   <caller>|<file>:<line>|<pinned|unpinned|runtime-first>|<how>
#
# A caller is pinned when its file reaches the engine through
# models.Client.ChatSlot / hermes ChatSlot or sends id_slot; it is
# unpinned otherwise. A caller is runtime-first (card m5-5n) when its
# file carries the loop-runtime path — loopd's POST /v1/chat is asked
# first and the engine call is the fallback; the row is at the first
# hit of the caller's runtime pattern and the how names the fallback.
# The line is the first grep hit of the caller's runtime pattern
# (runtime-first rows), pin pattern (pinned rows) or reach pattern
# (unpinned rows), so the table tracks the code: drop the runtime
# path and the row flips back to pinned|unpinned at the pin or reach
# line, drop a pin and the row flips to unpinned at the reach line,
# and if a reach pattern vanishes the script exits 1.
#
# docs/runtime/engine-callers.md embeds this output between the
# audit-table:begin/end markers and must equal it —
# scripts/audit-engine-callers_test.sh (TestDocTableMatchesScript)
# fails otherwise, so the doc cannot drift from the code.
set -euo pipefail
cd "$(dirname "$0")/.."

# first_hit PATTERN FILE prints "FILE:LINE" of the first grep hit.
# Fails when the file or the pattern is gone — the caller no longer
# reaches the engine this way and the table must be re-derived.
first_hit() {
    local pat=$1 file=$2 hit
    if [ ! -f "$file" ]; then
        echo "audit-engine-callers: missing $file" >&2
        exit 1
    fi
    hit=$(grep -nFm1 -- "$pat" "$file" || true)
    if [ -z "$hit" ]; then
        echo "audit-engine-callers: pattern '$pat' not found in $file" >&2
        exit 1
    fi
    printf '%s:%s\n' "$file" "${hit%%:*}"
}

# Rows: caller|file|pin-pattern|reach-pattern|how
#   pin-pattern   fixed string proving the pin (ChatSlot / id_slot);
#                 empty when the caller has no pin to check.
#   reach-pattern fixed string proving the caller still reaches the
#                 engine (one of the audit words: ChatSlot, id_slot,
#                 /v1/chat/completions, :11434 — or the chat call for
#                 callers that reach through models.Client).
#   how           short description of what the caller sends; must not
#                 contain '|'.
while IFS='|' read -r caller file pin_pat reach_pat how; do
    [ -n "$caller" ] || continue
    # Runtime path (card m5-5n): when the caller's file carries it, the
    # loop runtime's POST /v1/chat is asked first and the engine call is
    # the fallback — the row is runtime-first at the first hit of the
    # runtime pattern. The patterns are the card's: reply is the
    # '/v1/chat' string + RuntimeFromEnv, chat is withRuntime, voice is
    # RUNTIME_URL. When a pattern vanishes the row falls back to its
    # pinned|unpinned line below.
    case $caller in
        cmd/jarvis-reply)
            if grep -qF -- '/v1/chat' "$file" && grep -qF -- 'RuntimeFromEnv' "$file"; then
                printf '%s|%s|runtime-first|POST /v1/chat at chat priority; engine id_slot fallback (id_slot = CHAT_SLOT_ID or --slot, default 1)\n' \
                    "$caller" "$(first_hit 'RuntimeFromEnv' "$file")"
                continue
            fi ;;
        cmd/jarvis-chat)
            if grep -qF -- 'withRuntime' "$file"; then
                printf '%s|%s|runtime-first|hermes chats through the runtime; engine id_slot fallback (hermes ChatSlot, CHAT_SLOT_ID default 1)\n' \
                    "$caller" "$(first_hit 'withRuntime' "$file")"
                continue
            fi ;;
        scripts/voice_service.py)
            if grep -qF -- 'RUNTIME_URL' "$file"; then
                printf '%s|%s|runtime-first|brain-route turns POST /v1/chat at voice priority; engine id_slot fallback (id_slot = CHAT_SLOT_ID, default 0) or the iGPU engine via resolve_llm\n' \
                    "$caller" "$(first_hit 'RUNTIME_URL' "$file")"
                continue
            fi ;;
    esac
    if [ -n "$pin_pat" ] && grep -qF -- "$pin_pat" "$file"; then
        printf '%s|%s|pinned|%s\n' "$caller" "$(first_hit "$pin_pat" "$file")" "$how"
    else
        printf '%s|%s|unpinned|%s\n' "$caller" "$(first_hit "$reach_pat" "$file")" "$how"
    fi
done <<'EOF'
cmd/worker|cmd/worker/main.go|CHAT_SLOT_ID|11434|planworker.NewClientEngine -> models.Client.ChatSlot (id_slot = CHAT_SLOT_ID)
internal/planworker|internal/planworker/engine.go|ChatSlot(|C.Chat(|models.Client.ChatSlot via ClientEngine (id_slot = CHAT_SLOT_ID)
cmd/jarvis-ha|cmd/jarvis-ha/main.go||11434|GET /v1/models model poll only (no chat)
scripts/voice_service.py|scripts/voice_service.py|id_slot|/v1/chat/completions|chat_payload pins the /v1/chat/completions body (id_slot = CHAT_SLOT_ID, default 0)
cmd/jarvis-chat|cmd/jarvis-chat/main.go|ChatSlot:|SetOllamaClient|hermes ChatSlot: models.ChatSlotFromEnv() (CHAT_SLOT_ID, default 1)
cmd/jarvis-reply|cmd/jarvis-reply/main.go|json:"id_slot"|/v1/chat/completions|id_slot in the /v1/chat/completions body (CHAT_SLOT_ID or --slot, default 1)
cmd/superagent|internal/superagent/model.go|ChatSlotFromEnv|C.Chat|superagent.OllamaModel -> models.Client.ChatSlot (id_slot = CHAT_SLOT_ID)
EOF
