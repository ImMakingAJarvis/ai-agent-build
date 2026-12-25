---
id: board-cli
name: Board CLIs (jarvis-board, plane-epic, jarvis-kanban, migrations)
summary: CLIs the agent uses on the boards — Plane item comment/state/done (queued in the board outbox), new epic projects, local kanban show/comment.
group: board
kind: cli
status: active
binaries: [cmd/jarvis-board, cmd/plane-epic, cmd/plane-sweep, cmd/jarvis-kanban, cmd/board-migrate, cmd/plane-migrate-projects, scripts/plane-setup.sh, scripts/install_kanban_cli.sh]
ports: ["— (CLI)"]
docs: [docs/work-board/NOTES.md, docs/plane-to-queue.md]
depends_on:
  - to: plane-bridge
    why: "jarvis-board comment/state/done queue in the board outbox; the bridge's syncer delivers them"
  - to: plane
    why: "reads (item, link), assign, describe, --sync writes, projects"
  - to: dashboard
    why: "jarvis-kanban reads and writes the kanban store the dashboard serves"
---

## Purpose

- `jarvis-board item|link|comment|state|done <REF>` — model-prefixed
  Plane comments and state moves (`$JARVIS_MODEL`).
- Plane is a view and assignment UI, not the source of truth (ELR-69,
  2026-11-30): `comment`, `state` and `done` make no Plane call. They
  append the write to the board outbox (one JSON file per write, renamed
  into place atomically), print `<REF> … queued <link>` — `state`/`done`
  add the outbox id, `comment` does not, since it queues through
  `internal/boardout` — and exit 0. plane-bridge's syncer delivers it.
  `--sync` (or `JARVIS_BOARD_SYNC=1`) keeps the old blocking call for a
  caller that needs Plane's answer.
- `internal/boardout` is the one writer of a comment write:
  `boardout.Comment(ref, text, model)` builds the `OpComment` write
  (model-prefixed HTML, `source: jarvis-board`, project from `--project` /
  `$PLANE_PROJECT` / `AAB`) and appends it to the outbox. The `comment`
  subcommand and the MCP `board_comment` tool both call it, so a comment
  queued from a round and one from the CLI cannot drift in shape.
  `state`/`done` still build their writes in the CLI (`buildWrites`).
- `jarvis-board outbox` lists pending and dead-lettered writes with their
  last error; `jarvis-board outbox requeue` moves the dead ones back to
  pending; `jarvis-board outbox drain` runs one delivery pass from the
  CLI (for when plane-bridge is down). It takes the same `syncer.lock`
  flock as the bridge, so it refuses to run while the bridge drains.
- `item`, `link`, `assign` and `describe` still call Plane, but with a
  20 s timeout (45 s for assign/describe) and no 429 retry loop, so a
  rate-limited Plane fails them fast instead of hanging a round. `link`
  for a display id (`ELR-69`) is built from `PLANE_URL` with no call.
- `internal/boardnote` (yield/wake comments from jarvis-jobs and
  switchboard, jarvis-mq mailbox mirroring) queues through the same
  outbox.
- `plane-epic create "<title>" --identifier XXX` — the only supported way
  to add a Plane project (one project per epic); updates `PLANE_PROJECTS`
  and restarts plane-bridge.
- `jarvis-kanban show|comment|comments <id>` — the local kanban.
- `board-migrate`, `plane-migrate-projects` — one-time migrations
  (2026-10-31); `scripts/plane-setup.sh` — idempotent board setup.
- `plane-sweep` — deletes the scratch projects the live Plane tests leave
  behind (`p3_test_*`, `p4_live_*`, `p6b_test_*`, `planlabels_test_*`).
  Dry run by default; `-yes` deletes. See "Failure modes".

## Interfaces

- Board outbox (`internal/boardoutbox`): `pending/<id>.json`, `dead/`,
  `tmp/` under `$JARVIS_BOARD_OUTBOX` or `$JARVIS_DATA_DIR/board-outbox`
  (default `~/.local/share/jarvis/board-outbox`; jarvis-loopd and
  switchboard mount that tree at the same path).
- Comment writer (`internal/boardout`): `Comment(ref, text, model)` and
  `CommentHTML(model, msg)`; no ports, no Plane call.
- Plane API v1 (`X-Api-Key`) and session API (pages, webhooks).
- Kanban file store `~/.local/share/jarvis/kanban/`.

## Configuration

- `PLANE_URL`, `PLANE_API_KEY`, `PLANE_WORKSPACE`, `PLANE_PROJECT`,
  `PLANE_PROJECTS` from `agent.env`. Queued writes need none of them.
- `JARVIS_BOARD_OUTBOX`, `JARVIS_DATA_DIR` — outbox location.
- `JARVIS_BOARD_SYNC=1` — write to Plane directly (same as `--sync`).
- `JARVIS_PLANE_LIVE=1` — opts a test run into the live-board tests
  (`internal/plane`, `internal/bridge`, `internal/planlabels`,
  `cmd/jarvis-board`), which create a scratch project on the real board.
  Unset, they skip, so `go test ./...` never writes to Plane.

## Data

- Kanban: `~/.local/share/jarvis/kanban/{tasks,epics,comments}/`.
- Board outbox: `~/.local/share/jarvis/board-outbox/`. `pending/` is
  undelivered board writes; do not delete it. `dead/` holds writes Plane
  rejected, each with its error; safe to delete once read.

### The two board stores and which one wins

There are two task stores on this box and neither is the source of truth
for work (the loop's job queue is, ELR-69): the local kanban file store
above and Plane. `board-migrate` copied the kanban board into Plane
(2026-10-31, WBD P5) and the old board was to be retired then; it was
not. Measured 2026-12-14 (`improve-kanban-plane-authority-check`),
local store vs `111.1.2.222:8088`:

| | local kanban | Plane |
|---|---|---|
| items | 133 tasks, 12 epics, 0 comments, 0 subtasks | 475 issues in 38 projects |
| last write | 2026-11-20 (no write in 24 days) | same day as the measurement |
| comments | none, ever (`comments/` empty) | 1-2 on the sampled completed items |

- **Status: Plane wins.** Of the 46 kanban tasks that link to a Plane
  issue (42 by the `migrated-from: old-board task=<uuid>` marker
  `board-migrate` writes, 4 by exact title), 24 disagree on state and in
  every case Plane is ahead (`P3: Go plane client package`,
  `A1: config/models.yaml registry file`, `P5: migrate open items to
  Plane, retire old board` — Plane `Done`, kanban still `backlog`). The
  kanban copy stopped being updated the day the loop moved to events.
- **Titles: the link is by marker, not by title.** 60 further kanban
  tasks do have a Plane counterpart but under a renamed, prefixed title
  (`EVB: reviewer flow — …` → `EVB-36 (plan 36): reviewer flow — …`,
  `Reel: TMDB metadata + artwork cache` → `Reel -5: TMDB metadata +
  artwork cache`), so a title match misses them. Only 27 tasks have no
  Plane counterpart at all (Reel P0/Gates, the Queue dashboard 4-list
  set, the NoBrakes seeds).
- **Plane grows, the kanban does not.** 429 of Plane's 475 issues have no
  kanban task: they are `plane-sync`'s `job <id>` items and the items of
  the per-epic projects created after the migration. The local board is a
  frozen snapshot, not a mirror.

**Rule:** for a task present in both, Plane's state is the current one
and the kanban file is stale — do not read status off it, and never write
a state to it as the record of progress. For a task present only in the
kanban, the kanban file is the only record, so the store cannot be
deleted until those are reconciled (proposal `kanban-plane-authority-check`,
filed 2026-12-14). Readers today: the dashboard `/kanban` page,
`jarvis-kanban`, the hermes `kanban` builtin, and `internal/nobrakes`
nightly, which auto-enqueues on the kanban task's `nightly` tag — that
tag is one of the 27 unreconciled tasks, so retiring the store is not a
delete.

### Nothing writes a kanban task back (measured 2026-12-21)

The write-back question — who moves a task off `in-progress` when its job
ends — has no owner, because no code path writes the store at all. The
only caller of `kanban.Store.UpdateTaskStatus` is the dashboard's
`PATCH /api/kanban/tasks/{id}` handler (a human dragging a card);
`UpdateTaskBranch` has **zero** callers; `jarvis-kanban` has no status
verb (`show` / `comment` / `comments` only); task-runner, agent-run and
the job store never open the kanban store on a job's finish. A task that
starts work stays `in-progress` until Nathan moves it by hand.

The three tasks stuck there (of 133) are all orphans of that gap:

| task | last status change | why it never moved |
|---|---|---|
| `066c8a01` bench cache = vram-100MB | 2026-11-04 | no job link at all |
| `5db2f79d` … (GLM-2) | 2026-11-10 | `plan-glm53-flash-vram-sweep-…-2` **failed** (exit 143) |
| `937fdbe8` … (GLM-7) | 2026-11-10 | `plan-glm53-flash-vram-sweep-…-7` **failed** (killed) |

The two sweep jobs do carry a `kanban_task_id`; nothing read it on the
way out. The link is unused today regardless — 45 jobs in the store carry
a `kanban_task_id` and the newest was created 2026-11-10, so a write-back
wired now would have nothing to act on. That, and not a task-runner bug,
is why the answer is proposal `imp-20261214-4d82a8` (reconcile or retire)
rather than a fix in the runner.

**Update 2026-12-22 — the three orphans reconciled by hand** (improve round
`kanban-orphan-inprogress-reconcile`), so the board now has **0** in-progress
tasks (of 133: 124 backlog, 1 review, 8 done):

- `066c8a01` → `done`. Its job `moe-bench-100` finished 2026-11-04 and wrote
  the full result — a negative one (the engine cannot serve the standard
  prompt at ~100 MB free; final `--memory-ratio` 0.9825) — to
  `docs/benchmarks/qwen38-flash-next-vram-sweep-100mb.md` plus the sweep
  summary. The job carried no `kanban_task_id`, only the task id in its
  title, which is why nothing found it.
- `5db2f79d` and `937fdbe8` → `backlog`, matching their Plane items (GLM-2 /
  GLM-7 — the authoritative state per the rule above): both sweep jobs failed
  2026-11-10 and the work is **not** done — the GLM 100 MB doc's Benchmark
  section is still "to be filled in" and no 400 MB doc exists. Each task
  carries a comment with this evidence.

The write-back gap itself is unchanged — it still has no owner. Whether the
two GLM sweep points are worth re-dispatching is part of proposal
`imp-20261214-4d82a8`: their FreeToken premise predates the 2026-12-08
Strata brain cutover, and the shipped `jarvis-benchrun` recipes (cascade3,
nano-compact, nano-ultra, qwen4) do not cover FreeToken VRAM-cache sweeps.

## Deploy

    go build -o /tmp/jarvis-board ./cmd/jarvis-board && sudo install -m 755 /tmp/jarvis-board /usr/local/bin/jarvis-board
    go build -o /tmp/plane-sweep ./cmd/plane-sweep && sudo install -m 755 /tmp/plane-sweep /usr/local/bin/plane-sweep
    scripts/install_kanban_cli.sh

## Verify live

    jarvis-board item <REF>
    jarvis-board outbox              # pending should drain within seconds
    jarvis-kanban show <id>
    plane-sweep                      # dry run: lists scratch projects, writes nothing

## Failure modes

- Hung agent rounds on Plane 429s (2026-11-30): every `jarvis-board` call
  waited out 30 s pauses up to its 2-minute timeout, so cards were not
  marked Done and finished jobs re-ran. Writes now go through the
  outbox (ELR-69). An unknown state name is no longer an error at the
  CLI: the syncer dead-letters it, and `jarvis-board outbox` shows it.

- **Scratch projects piling up on the board** (found 2026-12-12, job
  chat-1796941674-cff3): 70 of the workspace's 102 projects were
  `p4_live_*` (56), `p3_test_*` (7) and `p6b_test_*` (7) — the throwaway
  projects the live tests create. The tests only skipped when credentials
  were missing, and `FromEnv` falls back to `agent.env`, which has them
  here, so *every* `go test ./...` wrote to the real board; each run whose
  process died before its `t.Cleanup` (a `go test` timeout, a round that
  ended mid-test) left its project behind. `cmd/jarvis-board`'s live test
  made it worse by deleting with the test's own context, already cancelled
  when the test returned. Fixed by gating the live tests behind
  `JARVIS_PLANE_LIVE=1` (`internal/plane.LiveEnabled`) and giving the
  cleanup its own context. `plane-sweep` removes what is left; it matches
  on the anchored scratch name shapes, so the epic projects are never
  candidates.

- Flags after positional args are ignored by Go flag parsing — flags go
  first (polluted AAB-61, 2026-10-31; `plane-epic` usage line, 2026-11-09).
- Board card numbers do not equal plan task numbers (offset +1, later +2)
  — target cards by title.
