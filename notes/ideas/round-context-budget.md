# round-context-budget — 26K constant overhead; rotate long rounds at trim

## What the guard data says

`~/.local/state/jarvis/context-window.log` has 1,686 measurements over 44
sessions since the guard went live (2026-11-21 02:15Z, PR #282), all on the
128K brain window (the iGPU helper runs outside this harness):

- **Session start** (first tool call = round prompt + first turn):
  median **26.2K**, p90 29K, max 35.9K. 20–27% of the window is gone
  before any work happens.
- **Session peak**: median 73K, p90 99K, max **112.3K = 86%** — the single
  hard-tier hit (`sim-rac-demo-docs`, 117 tool calls in one round).
- **41% of sessions (18/44) reached warn (≥65%)**, 7 reached trim (≥75%),
  1 reached hard (≥85%). Median growth per session is 46.8K.
- By family (peak): jobs n=18 median 98K (median 50 calls) — the typical
  job round *ends* at the trim line; think n=18 median 58K; chat n=8
  median 76K. Long single-round jobs are the risk: `kafka-shadow-0`
  26K→99K over 200 calls, `kafka-tools-1` 26K→98.8K over 183.

So there are two separate costs: a **~26K constant** paid every round, and
**growth within long rounds** that approaches the 85% block line.

## Where the 26K start goes (measured bytes ÷ 4)

| part | size | ~tokens | controllable |
|---|---|---|---|
| Harness (system prompt, tool schemas, agent/skill/deferred lists) | — | **~14K** (26K minus the rest) | no |
| `~/.claude/CLAUDE.md` (agent personal) | 24.6KB | **6.2K** | yes |
| repo `CLAUDE.md` | 7.3KB | 1.8K | yes |
| memory index `MEMORY.md` | 5.6KB | 1.4K | yes |
| `stage3-local.txt` brief | 5.0KB | 1.3K | yes |
| machine snapshot | 4.0KB | 1.0K | yes |
| capability catalog | 1.4KB | 0.35K | yes (tiny) |
| job text + first turn | — | 1–3K | varies |

The agent-personal CLAUDE.md is the single largest controllable block —
almost as big as the whole harness — mostly because it inlines mechanics
(4-command event pattern, reviewer flow, brain-swap steps, HA REST/WS
details, secrets CLI, vector-graph endpoints) that only a minority of
rounds need.

## Options

1. **Rotate long rounds at trim (cheapest, biggest risk cut).** Each
   jarvis-jobs round already starts a *fresh* Claude session at ~26K; the
   hard tier is only reachable *inside* one long round. Change the trim
   message (context-guard-hook.sh) and the stage3 brief to say "past 75%,
   end the round with notes — the next round is fresh at ~26K" instead of
   "take only tiny steps until auto-compact". Pure message edits, zero
   code. Caps every session near ~80% and removes the class of 86% hit.
2. **Split the agent CLAUDE.md (6.2K → ~3K).** Keep: hard rules (never
   kill the brain, notes out of PRs, LAN-only links, yield-before-done,
   guard behaviour, one-line pointers). Move mechanics to the docs that
   already exist (`docs/event-driven.md`, `docs/brain-swap.md`,
   `docs/agent-notes.md`, `ha/README.md`). Saves ~3K/round (2.3% of the
   window) on every round. Risk: model forgets to follow pointers —
   mitigate with explicit "read X before doing Y" pointer lines.
3. **Slim the snapshot (~0.5K).** 33 container lines, ~15 of them stable
   for 10+ days (workers, sched, exporters, ledger). Print
   health-relevant containers + "plus N stable up". Small change in
   `jarvis-stack-status`.
4. **Budget the memory index (~0.4K).** 31 lines; a few are stale or now
   duplicated in CLAUDE.md (gh-auth, docker-only deployment). Prune and
   keep a soft cap (~25 lines) in the notes rule.
5. **Deferred MCP tool list (Nathan's call, outside repo).** ~20
   homeassistant tools + ~35 deferred names sit in every system prompt for
   ~1.5–2K tokens even on rounds that never touch the house. Register the
   HA MCP per-job or drop it from user scope.

## Recommendation

Do **1 first** (two message edits, removes the only observed hard-block
mode), then **2** (the one careful rewrite that pays ~3K on every round
forever). **3** and **4** are small follow-ups in the same PR or the next.
**5** goes to Nathan as a decision. Total effect of 1–4: round start
26K → ~22K and a +4K headroom to the 85% wall on every round — the next
200-call job round ends at ~95K instead of ~112K, i.e. below the block
line instead of inside it.
