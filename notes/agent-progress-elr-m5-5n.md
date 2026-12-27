# elr-m5-5n progress (2026-12-07)

Worktree /home/agent/ai-agent-build/.wt-elr-m5-5n (detached, = origin/epics/ELR-1).
Push with: git push origin HEAD:refs/heads/epics/ELR-1 (local branch checked out elsewhere).

DONE:
- scripts/audit-engine-callers.sh: runtime-first rows for reply/chat/voice (verified 7-row output)
- scripts/audit-engine-callers_test.sh: status case pinned|unpinned|runtime-first
- docs/runtime/engine-callers.md: intro sentence + regenerated table + 3 caller paragraphs
- docs/runtime/chat.md: created (endpoint shapes, curls w/ 111.1.2.27 + loopback note, slots,
  preemption, callers/fallbacks, config keys, metrics, chat.preempt)

TODO (in this order):
1. specs/loopd.md — Interfaces: add POST /v1/chat bullet (anchor: memory_search bullet ends
   "the op never panics or hangs." before "## Configuration"). Configuration: add 4 chat keys
   (chat_slot 1, chat_wait_ms 15000, chat_max_tokens 1024, chat_max_prompt_bytes 262144) after
   the sched.* bullet (anchor "- No compose profile since ELR-100"). Verify live: add a
   /v1/chat curl in the spec's existing 127.0.0.1 + $(cat /run/loopd/token) style. Failure
   modes: 503 chat is busy + Retry-After: 2 (chat_wait_ms), 502 engine down, preempted build
   resumes from warm slot or snapshot.
2. specs/voice.md — depends_on add loopd (why: brain-route turns go to the runtime first);
   Configuration add RUNTIME_URL=http://jarvis-loopd:9110, RUNTIME_TOKEN_FILE=/run/secrets/loopd-token,
   ro mount ~/.local/share/jarvis/secrets/loopd-token, fallback fact (any failure -> engine
   id_slot; iGPU route via resolve_llm stays direct).
3. specs/chat.md — depends_on add loopd; Configuration add LOOPD_URL, LOOPD_TOKEN_FILE, same
   mount, fallback fact (engine id_slot pin, CHAT_SLOT_ID default 1).
4. Acceptance: bash -n scripts/audit-engine-callers.sh && bash scripts/audit-engine-callers_test.sh
   && go test ./specs/ -count=1
5. Commit (Co-Authored-By: Claude Code <noreply@anthropic.com>), push HEAD:refs/heads/epics/ELR-1
6. Notes section in MAIN tree notes/conversations/agent-2026-12-07.md (append only, never commit)
7. jarvis-jobs finish elr-m5-5n-docs-callers-spec 0

Note for finish line: card asked for 111.1.2.27 curls; port is published 127.0.0.1:9110 only —
chat.md uses 111.1.2.27 as told and states the loopback-only fact.
