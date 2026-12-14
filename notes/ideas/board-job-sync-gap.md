# board-job-sync-gap — job store says "done", Plane says otherwise: 8 truly stale items, and the sync rule that's supposed to prevent it is a sentence, not a mechanism

**2026-11-26 (THINK round, note only — no items moved).** Companion to
`board-hygiene-readout.md` (2026-11-25), which inventoried the 50 projects.
This note joins job-store outcomes against live Plane states for every job
that carries a board ref.

## Method

101 jobs carry a board ref (65 title-prefix, 33 `instructions.board/item`
UUIDs, 3 plane-epic). Joined against all 351 work items in 50 projects via
the Plane v1 API (`X-Api-Key`, bot key; display id built as
`PREFIX-sequence_id` since the list endpoint omits it).

## The standing rule

`docs/work-board/NOTES.md`, "P6+" (2026-11-04): **the worker owns the
transitions** — after PR + Discord, `jarvis-board done <ref>` (Done +
model-prefixed comment); failed/stuck → `Blocked` with the reason. It ends:
"*The worker owns these transitions until C1 writes states back
automatically.*" That is the entire enforcement: a sentence in the agent's
context. C1 — automatic writeback — is card **WBD-18**, which is itself
stuck `Blocked` ("no model: label on the card"). The only code that moves
Plane states is `taskrunner/runner.go` `finish()`/`blockCard()` (best-effort,
3 retries, failures only logged) and it covers only the task-runner's own
epic cards.

## Result: 101 jobs → 55 in sync, 24 skipped, 4 in flight, 16 out of sync

| bucket | n | meaning |
|---|---|---|
| sync | 55 | item Done (or epic item mid-flight) |
| skipped | 24 | job skipped, item in Backlog — expected, not a violation |
| in flight | 4 | ELR-79/85/92, CTX-4 — running/ready/waiting |
| **stale** | **16** | see below |

The 16 "stale" rows split four ways — only 8 are actual board errors:

1. **Board wrong — move was skipped after real completion (6):**
   ELR-80, ELR-81, ELR-82, ELR-83, ELR-84 (cards B3–B7, finished 11-26,
   left in Blocked/Backlog) and RAC-6 (finished 11-23, still Backlog).
   Job summaries document *why*: `jarvis-board` timed out / hung mid-round.
   13 job summaries total document the same hang (ELR-9, ELR-19, ELR-23,
   ELR-32, ELR-81, ELR-84, ELR-86, RAC-2, RAC-3, …).
2. **Job store wrong — board is right (6):** CTX-2 (×2 jobs), ODO-2,
   WBD-18, WBD-19, WBD-20. The loop records `done` whenever the agent
   process exits cleanly, even when its final summary says
   "blocked: model not enabled / failed after 3 attempts / no model: label".
   The items sit in `Blocked` — the honest state. (ELR-84's summary,
   "jarvis-board timed out", shows the same gap in the other direction:
   round work done, finish step lost.)
3. **Epic-item close policy missing (2):** BWT-1 (`Plan review`), CTX-1
   (`Ready`). Epic scaffold jobs finish, nobody moves the epic card.
   CTX-1 is legitimately open (child CTX-4 still running); BWT's children
   look finished — the epic should be closable.
4. **Stale-failed (2):** GLM-2, GLM-7 — jobs failed 11-10 (triton
   autotuner crash), items never moved to `Blocked` with a reason.

Unresolvable: TST-3 (failed), TST-5 (done) — the TST project now has
**zero** work items via every read endpoint (see below).

## Root cause of the skipped moves: a 429 storm owned by plane-bridge

Live-verified this round: `plane-bridge`'s Watcher polls every 15 s and
retries a failing label sync. `placement.Sync` (internal/placement) has no
409 tolerance (planlabels does — planlabels.go:94), so one stuck label,
`model:qwen3.8-27b` in project **TST**, retried **8,985 times since
2026-11-19** and kept Plane's rate limiter hot for the shared bot token —
every `jarvis-board` CLI call in every round 429s or hangs. Stopping
plane-bridge cleared the storm immediately; restarting it (done 00:56 UTC
after data collection) resumes the retry loop until fixed.

Why TST is stuck: its label store is inconsistent server-side — POST a
label → 201 + object, but list `total_count=0`, GET/DELETE/search by id →
404, re-POST → 409 "already exists". A Plane bug in that one (test,
archived) project. A diagnostic orphan label left in TST during this
investigation is invisible to every read endpoint and undeletable;
harmless.

So the causal chain is: one broken test project → one retry loop → a
workspace-wide 429 storm → the `jarvis-board done` step times out in
rounds → items go stale → and the only thing that could catch it is the
agent remembering the P6+ sentence in the same round.

## Options

1. **Fix the storm at the source (code, small).** Tolerate 409 in
   `placement.Sync` (list-then-create, like planlabels), and give the
   Watcher backoff/a circuit break so one bad label can't poll Plane every
   15 s. Unblocks the board CLI for every round.
2. **Remove the poison pill (config, one line).** Drop TST from
   `PLANE_PROJECTS` in `~/.config/jarvis/agent.env` and restart
   plane-bridge — the Watcher stops syncing it. Pairs with the
   board-hygiene sweep (archive the 31 test projects; TST is the worst of
   them: archived, broken label store, zero items).
3. **Add a reconciler (the missing checker).** A scheduled job — or a
   section in the 08:00 digest — that re-runs this join (job store ×
   Plane) and surfaces the stale table. Until C1 exists, this is the only
   way a skipped move gets caught instead of trusted.
4. **Make the job store honest (code, small).** `jarvis-jobs finish`
   already takes an exit code; the loop should not record `done` for a
   round whose summary reports blocked/failed (or the finish step should
   be required for board-ref jobs). Fixes 6 of the 16 false "stale" rows.
5. **Epic close policy (rule + reconciler).** When an epic's last child
   leaves Backlog/Blocked, move the epic item to Done (BWT-1 case); keep
   in-flight epics (CTX-1) alone.

One-off catch-up (separate small job, not this round): move ELR-80…84 and
RAC-6 to Done with model-prefixed comments, GLM-2/7 to Blocked with the
triton-crash reason, close BWT-1 if its children are all done.

## Recommendation

**1 + 2 now, 3 next, 4 after.** The storm is actively breaking the board
CLI in every round (13 documented hangs), so fix the retry (1) and pull TST
out of the watched set (2) before anything else — 2 is a one-liner and
stops the bleeding even if 1 slips. The reconciler (3) is the durable
answer to "the rule is a sentence": it turns the standing rule into a
checked invariant without building all of C1. 4 closes the job-store gap
that made half the "stale" rows a false alarm. 5 and the catch-up move are
cheap follow-ups.

**Ops note:** plane-bridge was stopped ~16:41 PST for data collection and
restarted 00:56 UTC (17:56 PST); it is active. Until 1 or 2 lands, expect
the TST label-sync retry (and 429 pressure on the shared bot token) to
continue.
