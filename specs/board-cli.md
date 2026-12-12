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
  into place atomically), print `<REF> … queued (<id>) <link>` and exit 0.
  plane-bridge's syncer delivers it. `--sync` (or `JARVIS_BOARD_SYNC=1`)
  keeps the old blocking call for a caller that needs Plane's answer.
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
