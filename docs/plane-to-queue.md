# Plane → Queue: how board work reaches the agent

Step-by-step guide for getting work from the Plane board
(`http://111.1.2.222:8088`, workspace `jarvis`) into the job queue and
out the other end as merged code. One project per epic (E2E, TST, NBR,
MOE, QDB, VCH, T2I, WBD, GLM — see `docs/work-board/NOTES.md`).

## The short answer to "do I need to do anything to trigger it?"

**No, once the epic is planned and approved.** The only states and
labels that matter:

| You do this on the board | What happens |
| --- | --- |
| Epic in **Backlog** gets a `plan:<model>` label | A `plan_epic` job is queued at the front of the background queue; the epic moves to **Planning** |
| You move the epic to **Plan approved** | Every sub-item moves to **Ready** and each one is queued as a `run_task` job. Nothing else to do — tasks run one at a time in dependency order |
| You move **one task card** to **Ready** | That single card is queued as a `run_task` job immediately (this is the manual single-task path) |
| You move an epic back to **Planning** with a comment | Re-plan: the comments are folded into the new planning prompt |

There is no "start" button and no per-task tagging. A card in **Ready**
*is* the trigger. A card in Backlog/Plan review does nothing until it
reaches Ready (by approval or by hand).

## Labels, and which ones are triggers

- `epic` — marks the parent item. Planning only fires on epics.
- `plan:<model id>` — **the planning trigger**, and the model that writes
  the plan (e.g. `plan:claude-sonnet-4-5`). Add it to an epic that is in
  Backlog. The labels are kept in sync with `config/models.yaml`
  (enabled models with the `planner` role only).
- `model:<model id>` — the **executor** model for a task card. The
  planner sets this on every task it creates; you can change it on the
  board before approval. Placement (which queue it runs on) follows the
  registry's `home_location` for that model.
- `run:gpu` / `run:cpu` / `run:igpu` — optional **placement override**.
  Add one when you want a task somewhere other than its model's home
  (e.g. force CPU to keep the 4090 free). An override that can't work
  (the 27B on `run:igpu`) moves the card to **Blocked** with a comment
  explaining why.
- `effort:low` / `effort:medium` — optional, planning depth. Default high.

## The full lifecycle of one epic

1. **Create the epic.** `plane-epic create "<title>" --identifier XXX`
   scaffolds the project (states, labels, editors), creates the epic
   work item, and registers the project with the bridge. Add the epic's
   description there — it is the planner's brief.
2. **Kick off planning.** Add `plan:<model>` to the epic while it is in
   Backlog. The bridge queues `plan_epic`, the epic moves to Planning,
   and you get a comment with its queue position.
3. **Plan lands.** The chosen model runs Plan → Decompose → Review
   (fresh context each). Output: a Plane **page** with the plan,
   linked from the epic, plus one **sub-item per task** in **Plan
   review** — each with a description, an acceptance check, `blocked by`
   relations, and a `model:` label. The epic moves to Plan review.
4. **Approve.** Edit, delete or reorder the sub-items if you want, then
   move the epic to **Plan approved**. All sub-items go to Ready and the
   execution starts. To change your mind later, comment on the epic and
   move it back to Planning (re-plan).
5. **Execution.** `task-runner` (the host service) consumes the location
   queues (`jobs.gpu` / `jobs.cpu` / `jobs.igpu`). Per card: worktree +
   branch `epic-<code>/task-<n>`, context build (plan page, NOTES.md,
   the card), the executor model edits via a loopd runtime task (the old
   edit harness is gone), then the
   card's acceptance check plus `go build` / `go vet`. Up to 3 attempts
   with the errors fed back.
   - **Pass** → commit, merge into the epic branch, card → **Done**, a
     line in `docs/work-board/NOTES.md`.
   - **Fail 3×** → card → **Blocked** with a comment. (The Discord ping
     for this path is C2, next in the queue.)
   - **Dependency not Done** → the card waits; it runs as soon as its
     blockers are Done.
6. **One draft PR per epic, updated per task.** After the first task
   is merged and pushed, the runner opens a draft PR from `epics/<code>`
   to `main` and links it on the epic. Every later task lands on it as
   one more pushed commit, so finished parts are visible on GitHub while
   the rest runs. When every sub-item is Done the PR is marked ready for
   review (C3). A failed push is commented on the card.

## Running a single task by hand (no planning)

Create a sub-item under any epic in the Plane UI (or have the planner do
it), give it:

- a `model:<id>` label (which model executes it),
- a description that ends with `Acceptance check: <command>`,

then **move it to Ready**. That is the entire trigger. If the model
label is missing or unknown, the card goes to Blocked with a comment
instead of being queued.

## What the queue actually is

- `plane-bridge` (systemd) receives Plane webhooks **and** runs a
  catch-up sync on every start, so a card moved while the box or the
  bridge was down still gets queued on the next start/restart.
- Job ids are deterministic (`plane-run_task-<item id>`), so a card
  never gets two jobs. A job that ends **failed/skipped** while its card
  is still Ready is re-triggered on the next catch-up — a dead broker
  publish self-heals. An in-flight job owns its card; repeated triggers
  are no-ops.
- Placement: the `model:` label → registry `home_location` (with
  fallback), overridable by a `run:` label. GPU-paused-by-game-watchdog
  is honored — the job waits in its queue lane, not on the board.

## Useful CLI

```
plane-epic create "<title>" --identifier XXX [--description "..."]
jarvis-board item <ref>            # one-line state of a card
jarvis-board comment <ref> "..."   # model-prefixed comment (queued)
jarvis-board state <ref> <State>   # move a card (queued; flags before args)
jarvis-board done <ref> "..."      # Done + comment (queued)
jarvis-board link <ref>            # browse URL
jarvis-board outbox [requeue]      # queued / dead-lettered board writes
```

comment, state and done queue the write in the board outbox and return
at once; plane-bridge delivers it (ELR-69). `--sync` waits for Plane.

## The current holdup (2026-11-06)

- **C1 — the execution loop itself — is this PR.** The code is built
  and the `task-runner` service is deployed and running; it just needs
  the branch merged. Until then, Ready cards queue but the merge path
  (epic branch → main) and the board state write-back are not in main.
- **C2 (Blocked → Discord ping), C3 (epic PR to main), C4 (per-job
  metrics)** are planned and already in the ready queue, as are
  **D1** (pull + benchmark the Flash Next MoE) and **D2**
  (`docs/adding-a-model.md`); they run after this round.
- **TST-3** (the toy "/health endpoint" card that exercises C1
  end-to-end) was stuck on stale git worktrees left by the C1 round;
  those are cleaned up and the job requeued.
- **Backlog epics** (NBR, MOE, VCH, T2I, GLM) hold ~35 tasks that will
  not enter the queue until each epic is approved (or individual cards
  are moved to Ready by hand). That is a go/no-go call, not a bug.
- Several **WBD** cards were left in Backlog although the work merged
  long ago (state write-back predates C1); they are being tidied to
  Done by hand.

## pf-6 end-to-end check (2026-12-12)

Ran on the live box against the deployed (main-era) code. The box's
dashboard/plane-sync images predate pf-3 (#421) and pf-5 (#422), so the
upload-side criteria could only be checked against the code, not the
upgraded flow; the Plane → queue side was checked live.

### Verified live (Plane → queue, on main)

- **Hand-made card → Ready → exactly one job.** A card made by hand on
  Plane and moved to **Ready** produced exactly one job,
  `plane-run_task-<item-id>` (deterministic id; `jarvis-jobs` store count
  = 1). The card needs the default split executor when it carries no
  `model:` label — the bridge logs "run card uses the default split
  executor" and queues it anyway.
- **A Ready card is only queued if it has a parent.** A standalone
  top-level Ready card is *not* queued — `bridge.go evaluate()` gates the
  schedule on `item.Parent != ""`. The hand-made-card recipe is a
  **sub-item under an epic**, not a top-level item. (First attempt used a
  top-level card and correctly produced no job; re-parenting it under an
  existing item queued it on the next catch-up.)
- **No duplicate after a `plane-bridge` restart.** Restarted the bridge
  (new PID, start-up catch-up ran); the job was **not** duplicated — the
  deterministic id makes the re-trigger a no-op. Store count stayed 1.
- **Loop guard (bot actor).** A card created with the bot API key is
  ignored by the bridge (`isBot()` drops events whose actor is the bot),
  so it never queues. The hand-made card must be created by a non-bot
  (admin) identity.
- **Cadence.** Catch-up runs every 5 min (`X9:55`); Plane webhooks are
  also live (real-time `published schedule event` lines observed). Both
  paths converge on the same deterministic job id, so neither double-books.

### Blocked on #421 + #422 (upload side, not deployed yet)

These are the pf-3 / pf-5 behaviours and cannot pass on the current box:

- *Upload creates the epic + plan job internally* (pf-5) — on main the
  upload only ingests the plan job; an LLM round files the epic on Plane.
- *Planner runs with the default planner* (pf-3) — on main the recipe
  hard-codes `jarvis-bot2`.
- *Tasks internal first, then on Plane with the policy's executor*
  (pf-5 + pf-4) — on main planworker creates Plane sub-items directly.
- *Live planner execution + task creation* additionally needs the plan
  job to run in a brain round; with "skip the test jobs" that is left to
  a follow-up round once the above are deployed.

Nathan was asked (Discord) whether to merge #421+#422 and run the full
check, or document on main; the check above is the main-side result.
