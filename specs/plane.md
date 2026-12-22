---
id: plane
name: Plane (work board)
summary: Self-hosted Plane CE on the NAS (111.1.2.222:8088) — one project per epic; the board the agent updates.
group: external
kind: external
status: external
ports: ["8088 (111.1.2.222)"]
docs: [docs/work-board/NOTES.md, docs/plane-to-queue.md]
depends_on:
  - to: plane-bridge
    why: "sends webhooks for board changes"
---

## Purpose

The work board (workspace `jarvis`). Standard since 2026-10-31: one
project per epic, created only with `plane-epic create`. The only other
writer of projects is the repo's live test suite, which makes a throwaway
project and deletes it; those tests are opt-in (`JARVIS_PLANE_LIVE=1`) so
a normal `go test ./...` leaves the board alone. Leftovers are removed
with `plane-sweep` (see specs/board-cli.md).

## Ownership split — who writes Plane

Two writers, two disjoint sets of items. Verified 2026-12-21 against the
board, both services' logs and the RabbitMQ queues.

| writer | items it writes | what it writes |
| --- | --- | --- |
| `plane-sync` (compose service, container) | only the `job <id>` items **it created itself**, recorded in `PLANE_SYNC_MAP` → `items` (427 entries on 2026-12-21; the 100 of them that could be matched against the board were all in the default project `AAB` — an epic record's item is the exception, it lives in the epic's project) | create (`task.submitted`); a summary comment then a state move (`task.done`); a prefixed comment (`user.message`) |
| plane-bridge's outbox syncer | only the items an agent names by ref (`ELR-69`, `QDB-27`, …) in that ref's project | the comments and state moves `jarvis-board comment\|state\|done`, boardnote and the mailbox mirror queue |

The sets do not meet: `plane-sync` never writes an item it did not
create, and the outbox never writes anything but an agent-named ref. On
the 20 most recently updated items (2026-12-21) neither path wrote
twice — every one was a `plane-sync`-created item with zero comments
that the outbox had never touched. No duplicate comment and no
competing state move was found. The bridge's four-layer echo guard
(specs/plane-bridge.md) is the backstop for the case where they would
meet: a hand-made card the listener mirrors, or an agent commenting on
one of those mirrored items.

Neither writer is on a hot path and neither owns data: Plane is a view
of the job store (ELR-69), the job store is the source of truth, and a
lost board write changes no job.

Gaps in this split, found 2026-12-21 and filed as proposals (not fixed
here — they are service changes):

- **`task.ready` has no publisher.** `queue.EvTaskReady` appears only as
  a constant and in the syncer's handler, so the "move the item to In
  Progress" line of specs/plane-sync.md can never fire.
- **A finished job leaves its item in `Backlog`.** Of the 427 mapped
  items, 11 had a second event applied and all 11 are `Blocked` (the
  failure path); the 20 most recently updated are all `Backlog` with no
  comment, including items whose job finished hours earlier. The board
  therefore never shows work as done. Re-measured 2026-12-22: 428
  mapped, 12 with a second event, still all `Blocked`, none `Done`.
  Root cause: `task.done` has one publisher — `runtime/loop`'s
  `acceptancePass` (runtime/loop/loop.go:846) — so a job settled by
  `internal/errq`, `runtime/loop/tick.go` or the queue's own settle
  path publishes nothing (specs/plane-sync.md, `task.done`).
- **Dead board writes are silent.** `outbox_dead=4` on 2026-12-21: two
  are "no work item RVB-1 in project …" where the project recorded is
  `AAB` — a ref no project claims falls back to the default project and
  dead-letters — one is `QDB-27`, which does not exist, and one is an
  old connection reset. Nothing tells the agent its board note never
  landed.

## Interfaces

- API v1 with `X-Api-Key`; the session API (pages, webhooks) needs a bot
  sign-in. Browse links: `http://111.1.2.222:8088/jarvis/browse/<REF>`.

## Configuration

- `PLANE_URL`, `PLANE_API_KEY`, bot credentials in `agent.env`.
- The handoff file `/home/agent/planekey.txt` (Nathan's admin key) is 5
  blank lines + the key on the last line — read it with
  `scripts/plane-key` (last non-empty line, trimmed); never `cat` the raw
  contents. `scripts/plane-key --check` verifies a key live via
  `GET $PLANE_URL/api/v1/users/me/`.

## Data

- On the NAS.

## Deploy

Not deployed from this repo (Nathan runs it on the NAS).

## Verify live

    jarvis-board item <REF>

## Failure modes

- 429 rate limits on bulk writes.
- A plain member add grants viewer; editors need role 20.
