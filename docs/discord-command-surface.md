# Discord command surface — audit

Audit of 2026-12-21 (job `improve-discord-command-surface-audit`): what
Nathan can actually type in Discord, reconciled three ways —
**implemented** (`cmd/jarvis-chat`), **documented** (`docs/discord.md`
§Commands and `docs/system-frame.md` §3.1), and **planned** (the D-series
cards in `docs/jobs/d-discord.md`, job-store ids `d1`…`d8-2`, all parked
since 2026-10-21). This doc is the reconciliation; the plan cards were
never closed or requeued after the command epic shipped piecemeal.

Scope note: the parked `d0`/`d0-2`/`d0-3` cards belong to
`docs/jobs/d0-dashboard.md`, not the Discord plan — out of scope here.

## 1. Implemented — code, tests, docs

All handlers live in `cmd/jarvis-chat`. Every command below has tests
(the `*_test.go` file named per row) — verified 2026-12-21.
"Docs" columns: **D** = `docs/discord.md` §Commands, **SF** =
`docs/system-frame.md` §3.1. Access per `bots.go` `ownerOnlyCommand`
(docs/multi-user.md §4: members get plain chat, `!build`/`!fix`,
`!photo*`; everything else is owner-only).

| Command | Handler | Tests | D | SF | Access |
|---|---|---|---|---|---|
| `!pause` | daemon.go, hermes_runner.go | daemon/hermes tests | ✓ | ✓ | owner |
| `!restart` | daemon.go, hermes_runner.go | daemon tests | ✓ | ✓ | owner |
| `!restart-service [now]` | daemon.go | daemon tests | ✓ | ✓ | owner |
| `!build <title…>` | schedule.go `cutBuildFix` | schedule_test.go | ✓ | ✓ | member |
| `!fix <title…>` | schedule.go `cutBuildFix` | schedule_test.go | ✓ | ✓ | member |
| `!fixnow <title…>` | schedule.go `cutBuildFix` | schedule_test.go | ✓ | ✓ | owner |
| `!igpu <task…>` | igpu.go | igpu_test.go | ✓ | ✓ | owner |
| `!opus <task…>` / `!opusfix <task…>` | opus.go | opus_test.go | ✓ | ✓ | owner |
| `!review <pr> <reviewer>` | review.go | review_test.go | ✗¹ | ✗¹ | owner |
| `!review-release <pr>` | review.go | review_test.go | ✗¹ | ✗¹ | owner |
| `!photo <prompt>` | main.go `handlePhoto` | images/main tests | ✓ | ✓ | member |
| `!photonow <prompt>` | main.go `handlePhoto` (now) | images/main tests | ✗² | ✗² | member |
| `!photoassist <prompt>` | main.go `handlePhoto` | images_test.go | ✓ | ✓ | member |
| `!photoassistnow <prompt>` | main.go `handlePhoto` | images_test.go | ✗² | ✗² | member |
| `!photocheck <prompt>` | main.go `handlePhoto` | images_test.go | ✓ | ✓ | member |
| `!automode on\|off` (+`!auto_mode`) | automode.go | automode_test.go | ✓³ | ✓ | owner |
| `!fullauto on\|off` (+`!full_auto`) | fullauto.go | fullauto_test.go | ✓³ | ✓ | owner |
| `!keepgoing on\|off` (+`!keep_going`) | keepgoing.go | keepgoing_test.go | ✓³ | ✓ | owner |

¹ `!review`/`!review-release` are documented in `docs/review-bot.md` and
the owner's CLAUDE.md, but had no line in either command list — **added
in this PR** (the gap the audit found).
² `!photonow`/`!photoassistnow` (the interrupt-the-window variants,
`preemptRound`) had no line — **added in this PR**.
³ The underscored spellings (`!auto_mode`, `!full_auto`, `!keep_going`)
work too (`cmdparse.go` exists for exactly that) but the docs named only
the short form — a note **added in this PR**.

Not commands, for completeness: plain language goes to the brain
(Hermes actions, `internal/hermes` — including `check_status`, which
answers "what are you working on?"), checkpoint questions are answered
by reply or button (`questions.go`), and the brain's system prompt
(`system_prompt.txt`) tells it to point at `!build`/`!fix`/`!igpu` and
the mode switches.

## 2. Planned but not shipped — D-card reconciliation

Every card below is **parked** in the job store (`jarvis-jobs show <id>`).
"Route" says where the card's need actually went.

| Card | Promise | Shipped? | Where it went / what's missing | Disposition |
|---|---|---|---|---|
| d1 (D1.1) | owner-only intake daemon | ✅ other route | `jarvis-chat` (C1.x) + multi-user gating; the card itself says "extend jarvis-chat" | **close** |
| d1-2 (D1.2) | `jarvis-bot.service` unit | ✅ other route | compose service `jarvis-chat` (container, `restart: always`) | **close** |
| d1-3 (D1.3) | optional guild channel | ❌ | no `DISCORD_CHANNEL_ID` anywhere in code; DM-only is the live design | **close** unless Nathan wants a guild |
| d2 (D2.1) | answers routed over bot.sock | ✅ other route | `questions.go` polls the agentjob store — no socket, same function | **close** |
| d2-2 (D2.2) | `ask` via socket + fallback | ✅ other route | `ask` keeps its gateway path; checkpoints work through the store loop | **close** |
| d3 (D3.1) | unified parser + `!help` | ⚠️ partial | per-command parsers exist (`cutCmdPrefix`, `cutBuildFix`, word boundaries); **no `!help`**, unknown `!` falls through to the brain | **requeue slimmed**: a `!help` listing the table above |
| d3-2 (D3.2) | `!pause jobs` | ❌ | no worker-level pause; covered by dashboard hold/skip + jobs MCP `job_hold` | **close** |
| d3-3 (D3.3) | `!pause build` (paused file) | ❌ | no `~/.config/jarvis/paused`; `!pause` (round interrupt) covers the urgent case | **close** |
| d3-4 (D3.4) | confirm buttons | ✅ other route | checkpoint questions carry choices/buttons; no risky commands exist to confirm | **close** (fold requirement into any future command card) |
| d4 (D4.1) | `internal/status` package | ❌ | no consumer now that `!status` isn't planned for chat | **close** |
| d4-2 (D4.2) | `!status` | ✅ other route | dashboard `:8080` (/queue, /map) + `jarvis-stack-status` + round-prompt snapshot | **close** |
| d4-3 (D4.3) | `!queue` `!jobs` `!failures` `!prs` | ✅ other route | dashboard queue page, `gh`, `jarvis-jobs list` | **close** |
| d5 (D5.1) | `!add <kind> <text>` | ✅ other route | `!build`/`!fix`/`!igpu`/`!opus`/`!fixnow`/`!review` all enqueue the agentjob store (the card's own note predicted this); voice/coding/background queues unreachable from Discord — and superseded by cap workers | **close** |
| d5-2 (D5.2) | results DM'd back | ✅ other route | agent-run rounds DM results; PR completion notifies | **close** |
| d5-3 (D5.3) | `!cancel <id>` | ✅ other route | dashboard queue actions, jobs MCP `job_stop`/`job_skip`, `jarvis-jobs` on the box | **close** |
| d5-4 (D5.4) | `!move <id>` | ✅ other route | dashboard band order + priority, jobs MCP, `jarvis-jobs requeue` | **close** |
| d6 (D6.1) | chat → brain as a voice job | ✅ other route | `jarvis-chat` talks to the brain directly (Hermes), no queue hop | **close** |
| d6-2 (D6.2) | status-aware prompt + busy handling | ✅ other route | busy notice at 20 s (`main.go busyTimeout`) shipped; "what are you working on?" is answered by the `check_status` Hermes action (`internal/hermes/hoststatus.go`), not a prompt snapshot | **close** |
| d7 (D7.1) | conversation store, survives restart | ⚠️ partial | `history.go` is per-owner and word-budgeted but **in-memory** — a restart forgets the conversation | **owner call**: requeue persistence, or accept in-memory and close |
| d7-2 (D7.2) | rolling summary | ❌ | depends on d7 | **close for now** (revive only if d7 is requeued) |
| d7-3 (D7.3) | `!reset` `!forget` `!context` | ❌ | none exist; with in-memory history `!reset` would be trivial | bundle with the d7 decision |
| d8 (D8.1) | `docs/discord-bot.md` + smoke script | ⚠️ partial | docs exist under different names (`docs/discord.md`, `docs/system-frame.md` §3); no `scripts/discord_smoke.sh` — `jarvis-stack-status` covers the health side | **close** |
| d8-2 (D8.2) | live checklist with Nathan | ✅ effectively | the commands have been in daily use for two months (discord logs) | **close** |

## 3. Proposal

- **Close 19 cards** as superseded/other-route: d1, d1-2, d2, d2-2,
  d3-2, d3-3, d3-4, d4, d4-2, d4-3, d5, d5-2, d5-3, d5-4, d6, d6-2,
  d8, d8-2, and d7-2 (dormant with d7).
- **Requeue 1 slimmed card**: `!help` (from d3) — a table-driven
  `!help` listing the §1 table. Small, testable, and the one planned
  command Nathan would actually type from his phone.
- **Owner call**: d7 (persist chat history across restarts?) and with
  it d7-3 (`!reset`/`!forget`/`!context`) and d1-3 (guild channel).
- Queue changes are the owner's: this audit proposes, `jarvis-improve`
  schedules the disposition job after approval.