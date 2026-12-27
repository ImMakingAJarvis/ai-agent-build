# elr-m5-5o-chat-gate-script progress (2026-12-07)

Job: M5.5o Gate script — `scripts/gate-chat-check.sh` + `scripts/gate-chat-check_test.sh`.
Worktree: /home/agent/ai-agent-build/.wt-elr-m5-5o, branch elr-m5-5o-chat-gate-script
(= origin/epics/ELR-1 @ d58b5ea). No PR — push to origin/epics/ELR-1.

Done:
- Wrote scripts/gate-chat-check.sh (set -euo pipefail): POST /v1/tasks (build task,
  1..300 instructions verbatim, scratch workspace), busy-slot wait on /v1/overview
  (120s), POST /v1/chat stream with curl -w ttfb/total, pong check (case-insens),
  poll /v1/tasks/<id> 5s / 5min cap, /messages note check + assistant count
  (build_ticks), /metrics before/after for preempt delta, final table + 4 criteria
  (pong, ttfb < chat_wait_ms/1000+5, status done, no preemption note), exit 0 only
  when all pass. Defaults: LOOPD_URL http://127.0.0.1:9110 (spec-documented,
  loopback-only), LOOPD_TOKEN_FILE ~/.local/share/jarvis/secrets/loopd-token,
  chat_wait_ms from $LOOPD_CONFIG else ~/.config/jarvis/loopd.yaml else 15000.
  EXIT trap: best-effort cancel of the task (no-op when finished) + tmp cleanup.
  NOTE: card's exit-0 list names 3 criteria; the note check (card step 4) is a 4th
  required criterion — deliberate, say so in the commit message.

Next (exact steps):
1. Write scripts/gate-chat-check_test.sh: embedded python3 -I stub (heredoc to
   $tmp/stub.py), scenarios pass|no-pong|build-failed|preempt-note; free port via
   python socket; run gate with LOOPD_URL/LOOPD_TOKEN_FILE/CHAT_WAIT_MS=15000;
   want exit 0 / 1 / 1 / 1; also assert PASS verdict + build_ticks 3 on pass,
   wrong-token and missing-token-file cases. Pattern: gate-b-check_test.sh
   (set -u, ok/bad, "$pass passed, $fail failed").
2. chmod +x both; acceptance: bash -n scripts/gate-chat-check.sh && bash scripts/gate-chat-check_test.sh
3. git add the two files only (NEVER notes/**); commit
   "reel? no — gate: M5.5 chat-during-a-build check script" style, message notes
   the loopback default + 4th criterion; Co-Authored-By: Claude Code line.
4. git push origin elr-m5-5o-chat-gate-script:epics/ELR-1
5. Append note to /home/agent/ai-agent-build/notes/conversations/agent-2026-12-07.md
   (main tree, not committed).
6. jarvis-jobs finish elr-m5-5o-chat-gate-script 0 (1 only if blocked)
