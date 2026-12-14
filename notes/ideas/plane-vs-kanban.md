# plane-vs-kanban — Plane is already the board (de jure since 2026-11-01); kanban is a dormant double-entry that the plan flow still writes to

**2026-11-27 (THINK round).** Follows `board-job-sync-gap.md` (11-26) and
`board-hygiene-readout.md` (11-25). Question: two boards run (Plane,
one-project-per-epic; the task-runner kanban file store served on :8080) —
which is authoritative for what, is either still written, and what is the
single-source rule?

## What I found (all verified this round)

**Plane is the live board; the execution loop is Plane-native.**
`plane-bridge` (internal/bridge) watches Plane and queues jobs from item
transitions: epic items → `Plane: plan epic REF` jobs, task items →
`Plane: run task REF` jobs (bridge.go:1172–1187). The newest job on the
machine (11-27 17:23) is `Plane: run task CTX-4`. Of the 241 job state
files modified since 11-20, **zero** carry a `kanban_task_id` or an
`instructions.board/item` ref — every board link in current work is a Plane
ref in the title. The written decision is old: **P5 (2026-11-01) migrated
the old kanban board into Plane and retired the old board** ("old board
migrated to Plane, old tool retired", docs/work-board/NOTES.md); the kanban
files were kept on disk for history only.

**Kanban is dormant but still gets double-written.** 133 task files, last
write **2026-11-19 18:15** — the REV plan breakdown (epic
`PR review queues` + 13 cards, one per planned agent job). Those 13 agent
jobs all ran and are `completed` in the job store; the 13 kanban cards are
still `backlog`/`in-progress`. Comments: **zero ever posted** (the
CLAUDE.md "post your question as a comment" thread has no traffic in its
whole life). So the plan flow currently records each breakdown twice:
Plane (the `REV seed the Plane board` job created the project via
`plane-epic`) and kanban (agent-written via the dashboard API). The kanban
copy never moves again.

**The write path back to Plane is broken right now, and that is the real
gap.** The P6+ rule ("the worker owns the transitions", NOTES.md) is a
sentence in the agent's context; automatic writeback (C1 = WBD-18) is
itself Blocked. And the manual path is actively failing: the 429 storm
found on 11-26 (plane-bridge's `placement.Sync` retrying a stuck label in
project TST ~every 15 s) was still live this round — my raw v1 API calls
got repeated 429s (one project-list call squeaked through, the work-item
calls did not). Every `jarvis-board done` step in a round can 429/hang
until that is fixed (board-job-sync-gap options 1+2).

**Legacy consumers of the kanban store remain wired up:** the NoBrakes
nightly gate resolves linked jobs against it (45 historical jobs carry
`kanban_task_id`, 0 recent); the dashboard still serves the kanban UI and
comment API (internal/dashboard/kanban.go, kanban.html); CLAUDE.md still
tells the worker to `jarvis-kanban show` and comment there.

## Where a task should live (the single-source rule)

- **Plane** — work items: what is being built, its state, epic grouping,
  comments. Created via `plane-epic` (the only supported project-creation
  path). Plan breakdowns belong here (the REV job -1 already did this).
- **Job store (jarvis-jobs)** — execution: queue states, running/done/
  failed, summaries, artifacts. It is the source of truth for *what
  happened*, not for *what should happen*.
- **Kanban** — nothing new. History. Read-only.

One board, one job store, no third copy. The join key already exists
(Plane ref in the job title / bridge `board` field in instructions).

## Options

1. **Write the rule down (docs, ~10 lines).** A paragraph in
   docs/work-board/NOTES.md + the kanban section of CLAUDE.md: Plane is
   the authoritative work board, the job store is execution, kanban is
   frozen history — plan breakdowns use `plane-epic`, never kanban;
   retire the "check the board / post a comment" kanban worker rules.
2. **Stop the double-write at the source (rule, no code).** The 11-19
   kanban writes were agent-driven (dashboard API), not a code path — no
   internal package besides the dashboard API writes kanban. The rule in 1
   plus a line in the plan template is sufficient.
3. **Fix the Plane write path (code, small — the precondition).**
   board-job-sync-gap options 1+2: 409-tolerant `placement.Sync` +
   backoff, drop TST from `PLANE_PROJECTS`. Until `jarvis-board done`
   works, "Plane is authoritative" is nominal — the authoritative board
   cannot be written to, and every skipped move becomes another stale item.
   Then the reconciler (that note's option 3) makes the P6+ rule a checked
   invariant instead of a sentence.
4. **Freeze the kanban store visibly (small).** Retire the kanban UI from
   the dashboard or mark it "archive, read-only"; leave the files for
   history (P5 already decided they stay on disk). Optional: mark or
   delete the 13 stale REV cards — the jobs they describe are done.

## Recommendation

**3 first, then 1+2, then 4.** The single-source rule is easy to state
and hard to enforce while the write path 429s — the 11-26 round found 16
out-of-sync rows and 13 documented hangs, all downstream of the same
storm. Fix the storm (3) so the rule has a working write path, write the
rule (1) so the next plan breakdown lands on Plane only, and freeze the
kanban UI (4) so nobody drifts back. 4's card cleanup is optional and can
wait for the board-hygiene sweep (11-25 note: 31 test projects to archive;
TST is the worst of them).
