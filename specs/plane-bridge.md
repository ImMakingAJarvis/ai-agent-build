---
id: plane-bridge
name: Plane bridge
summary: Turns Plane board changes (webhooks + catch-up sync) into agent jobs and plan/run_task messages; syncs plan/model/run labels; drains the board-write outbox to Plane.
group: board
kind: host-service
status: active
units: [plane-bridge.service]
binaries: [cmd/plane-bridge]
ports: ["8102 (webhook receiver, /healthz, /metrics)"]
health: http://host.docker.internal:8102/healthz
docs: [docs/plane-to-queue.md, docs/work-board/NOTES.md, docs/work-board/PLAN.md]
depends_on:
  - to: plane
    why: "webhooks in, API calls out (bot session for webhook management)"
  - to: rabbitmq
    why: "publishes plan_epic and run_task jobs (jobs.gpu/cpu/igpu)"
  - to: jarvis-jobs
    why: "ingests board jobs into the agentjob store"
---

## Purpose

The board → queue path. Receives HMAC-verified Plane webhooks for every
project in `PLANE_PROJECTS`, runs a catch-up sync on start, and turns
board changes into work: a `plan:<model>` label queues planning, Plan
approved moves sub-items to Ready, a Ready card queues a `run_task` —
a run card with no `model:` label falls back to the registry's
`default_split_executor` (owner knob, `config/models.yaml`) instead of
Blocking.
Keeps `plan:`/`model:`/`run:` labels in step with `config/models.yaml`
and posts fit-check comments.

Plane is a view and assignment UI, not the source of truth (ELR-69,
2026-11-30): the local job store is. Inbound (assign, move to Ready)
still arrives through webhooks and catch-up. Outbound board writes from
agent rounds (`jarvis-board comment|state|done`, boardnote yield/wake
comments, jarvis-mq mailbox mirroring) are queued in the board outbox
and delivered by the one syncer goroutine here:
- in order per item;
- a 429 pauses every write until Retry-After (30 s without the header);
- repeated state moves for one item coalesce to the last;
- a 4xx other than 429, or an unknown item/state, moves the write to
  `dead/` with the error and it is never retried;
- other failures stay in `pending/` with the error, retried with backoff
  (5 s doubling, 10 min cap) and dead-lettered after 72 h;
- 250 ms between writes, so a backlog does not trip the rate limit.

The syncer's Plane client returns a 429 at once (`MaxRateAttempts: 1`)
rather than sleeping inside the call. The syncer holds an exclusive flock
on `board-outbox/syncer.lock`, so only one drainer runs (a manual
`jarvis-board outbox drain` waits for the bridge's to stop, and the
other way round).

## Interfaces

- `POST /webhook/plane` (Plane), `GET /healthz`, `GET /metrics` on :8102.
- `/healthz`: `ok` on line 1, then `outbox_pending=`, `outbox_dead=`,
  `outbox_oldest_pending_seconds=`, `outbox_sent_total=`, … lines.
  `/metrics`: `jarvis_board_outbox_{pending,dead,oldest_pending_seconds,
  rate_limited,sent_total,coalesced_total,dead_total}` (Prometheus text;
  not scraped yet).
- Board outbox `~/.local/share/jarvis/board-outbox/` (writers: the
  `jarvis-board` CLI, boardnote).
- Publishes to the plan queue and the location queues
  `jobs.gpu`/`jobs.cpu`/`jobs.igpu`.

## Configuration

- `EnvironmentFile: ~/.config/jarvis/agent.env` — `PLANE_URL`,
  `PLANE_API_KEY`, `PLANE_BOT_EMAIL`/`PLANE_BOT_PASSWORD`,
  `PLANE_PROJECTS`, webhook secret file; `BRIDGE_LISTEN` (default
  `:8102`); `BRIDGE_MODELS_FILE`.
- `JARVIS_BOARD_OUTBOX` (default `$JARVIS_DATA_DIR/board-outbox`);
  `BRIDGE_OUTBOX_SYNC=0` turns the syncer off.
- `plane-epic create` adds a project to `PLANE_PROJECTS` and restarts it.

## Data

- Event log `~/.local/share/jarvis/plane-bridge/events.jsonl`.
- Board outbox `~/.local/share/jarvis/board-outbox/{pending,dead,tmp}/`.
  `pending/` holds undelivered writes; do not delete it. `dead/` is safe
  to delete once read (`jarvis-board outbox` lists both).

## Deploy

    go build -o /tmp/plane-bridge ./cmd/plane-bridge && sudo install -m 755 /tmp/plane-bridge /usr/local/bin/plane-bridge && sudo systemctl restart plane-bridge

## Verify live

    curl -s 127.0.0.1:8102/healthz                  # ok + outbox_pending=0
    jarvis-board comment ELR-69 "outbox check" && sleep 5 && jarvis-board outbox
    journalctl -u plane-bridge -n 20 --no-pager     # "plan label sync done"

## Failure modes

- Agent rounds hung on Plane 429s (2026-11-30). All services share one
  bot API key with a per-key limit, so a 429 still shows up now and then.
  Board writes now go through the outbox and only the syncer waits
  (ELR-69).

- Kept the bot key over Plane's rate limit (2026-11-30): Plane answered
  409 to creating `model:qwen3.8-27b` in one project whose label list did
  not return it; executor-label sync treated the 409 as fatal, so the
  watcher re-ran the full label sync across every project each tick
  (~50/h, plus ~700 plan-label create attempts/h). Every other Plane
  caller (agent rounds' `jarvis-board`) then hung on 429. A 409 now
  counts as present. Open: why the label list misses existing labels.
- A stale binary rejected the whole `models.yaml` ("unknown engine
  whisper") and froze label sync for hours (2026-11-10).
- Silent 400 on every webhook: payload shape assumed wrong (2026-10-31).
- Kept dead publishers after a broker restart (fixed 2026-11-06, PR #173).
- Plane rate limits (429) on bulk calls — the client backs off.
- Read only the first page of a project's labels and states: a
  `plan:`/`model:` label past page 1 was dropped from cards ("no model:
  label on the card") and the label sync re-created it every 15 s (HTTP
  409), stopping at that project (2026-11-19 → 11-20). Lists now follow
  every cursor page; the sync handles each project on its own and counts a
  409 as present.
- BWT-1 sat in Planning for ~50 min: ~13 catch-ups evaluated it and
  queued nothing, with no log line (2026-11-20). The quiet paths were a
  card with no model-bot assignee, a bot that is not the *first* assignee
  (only `Assignees[0]` was read), and an earlier plan job for the card
  already in the store; which one hit BWT-1 was not confirmed. Every
  assignee is now checked; a card that still is not
  planned gets one `bridge: not planning — …` comment (no bot assignee,
  or its plan job failed) and a `planning card not queued` log line.
