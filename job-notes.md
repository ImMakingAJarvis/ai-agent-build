# chat-1798251681-3fcd — offline Deepseek reviewer

## Decisions

- Chose a plan-only handoff rather than an unsafe one-round reviewer rewrite.
- Proposed a local OpenAI-compatible backend, fixed worktree tools, and an
  explicit network allowlist; no generic shell, web tool, or cloud fallback.
- Kept GitHub credentials worker-side and merge owner-controlled.
- Reused the existing Deepseek planner and its planning window.

## Discoveries

- `review.local` is declared but refused by `cmd/review-worker`; no local PR
  consumer exists in compose.
- The `local` reviewer alias maps to Sonnet, so routing must use the full
  Deepseek model id.
- The planner engine is planning-window-only and cannot serve reviews beside
  the resident brain.
- The planner was enabled with Deepseek as default but initially idle.

## Gotchas

- The first run-now POST was refused while the planner still reported zero
  pending plans; retrying after its state refresh returned `{"ok":true}`.
- A local model alone does not prevent internet access; shell/web/HTTP tools
  must be removed or mediated.
- No code, compose, or spec changes were made in this round.

## Left

- Verify the planner window and actual Deepseek plan run.
- Implement the restricted reviewer, add tests/spec updates, and open its PR.
- Live reviewer and blocked-network checks are NOT VERIFIED LIVE.
