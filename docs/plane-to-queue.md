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

## Internal-first epics (pf-5, 2026-12-12)

The job store is the source of truth; Plane mirrors. Two things were
wrong before pf-5. A plan file reached the board only through an LLM
filing round (the upload queued a job whose instructions told a model to
run `plane-epic create` and file the cards by hand). And the plan's
tasks never reached Plane at all: the pipeline's per-task `create`
events carried the *epic's* plan id, so loopd's planein consumer
deduped them away against the plan job that already existed.

pf-5 removes the filing round and makes the mirror one-directional —
internal jobs first, Plane items second.

### Upload (dashboard)

`POST /api/plans` (internal/dashboard/plans.go) stores the plan file as
before, then ingests **two internal jobs** and publishes **one loop
event**. No LLM round:

| job | id | what it is |
| --- | --- | --- |
| epic record | `epic-<slug>-<unix>` | the board's epic: ingested, tagged `epic-record` and **held** so the runner never claims it. Instructions are the plan's own text. |
| plan job | `plan-<slug>-<unix>` | the planning run. Instructions are the `planworker.Job` JSON (trigger `plan_epic`, `store_id`, `epic_job`, item = the epic's title and the plan's text, `model_id`). `board` stays empty: the project and the epic item do not exist yet — the mirror creates them. |

The planner and the effort are `settings.default_planner` /
`settings.planner_effort` (pf-1, `<dataDir>/settings.json`) — never
hardcoded. The plan's text rides in the prompt capped at 64 KB (the
planner has no file access; the file on disk keeps all of it). The
dashboard publishes `task.submitted` for the **epic record**
(`payload.epic_record: true`, `payload.project.name`), and that one event
is what makes the board side happen. The project identifier is not
chosen by the sender: `planeepic.EnsureProjectFor` derives it from the
name and de-collides it. A publish failure answers 502 and parks the plan
job — nothing is queued against an epic the board never saw.

### Mirror (plane-sync)

plane-sync already consumes `plane.sync` (bound `loop.events.#`). Its
`task.submitted` handler grows two shapes:

- **epic record** (`payload.epic_record`) — `planeepic.EnsureProjectFor`
  (find by name or wanted identifier, else create), `EnsureBoard` (the
  standard states, the epic label), `EnsureAllMembers` (best effort — a
  failure is logged, the item is still created), then the epic work item
  (label `epic`, created in `Planning`; `payload.state` is ignored). The
  job → project mapping is recorded next to the job → item one, so that
  epic's lifecycle writes name its own project, not `PLANE_PROJECT`.
- **task job** — a sub-item of the epic: `parent` = the item mapped to
  `payload.parent_job` (the epic record's job id), else the old
  `payload.epic`, else `PLANE_EPIC_ITEM`. Initial state from
  `payload.state` (`Plan review` by default).

Every mirrored item's description ends with `<p>jarvis-job: <job id></p>`
— the portable half of the loop guard. The job→item map stays the
authoritative half and is still saved before the delivery is acked.

### Planning (planworker)

The pipeline is unchanged (Plan → Decompose → Review). The deliverer no
longer publishes planetask `create` events per task — it **ingests each
task as an internal job first**, then emits the event that makes the
mirror happen:

- job id `<plan job id>-t<n>`, `parent_id`/`root_id` = the epic record's
  job id, `depends_on` = the task's blocked-by list mapped through the
  same numbering, `want_model` = the executor the policy chose
  (validated against the registry, as before); the instructions carry the
  acceptance check and the task's files.
- then `task.submitted` on `loop.events` (title, summary = the card text,
  `parent_job` = the epic record), which plane-sync turns into the
  sub-item.

Ingest-first means the store entry exists before the board does: a Plane
outage delays the mirror, never the work.

### Loop guard

A mirrored item must not feed back into the queue. plane-bridge checks,
before it evaluates a webhook or a start-up catch-up item:

1. the item id is a value in the planesync job→item map (the bridge
   reloads `map.json` when its mtime changes);
2. the item's description carries `jarvis-job: <id>`;
3. the actor is the bot (`isBot`, unchanged).

(1) and (2) are new in pf-5 and cover what (3) misses — the bot key
answering as another actor, and the catch-up re-evaluating items the
syncer already mirrored.

### Approval, and hand-made cards

Approval stays possible on the dashboard and on Plane. The dashboard
lists every task job the plan produced — deps, executor, acceptance check
— and the existing job controls hold, release and park it. On Plane the
epic and its sub-items are visible and commentable.

A card the owner makes by hand has no map entry and no `jarvis-job:`
marker, so plane-bridge evaluates it exactly as before: Ready + model
assignee → planetask `create`/`schedule` → planein → internal job → map
entry. Nothing in this design touches that path.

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
