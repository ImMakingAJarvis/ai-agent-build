---
id: plane-bridge
name: Plane bridge
summary: Turns Plane board changes (webhooks + catch-up sync) into planetask events on the events exchange; syncs plan/model/run labels; drains the board-write outbox to Plane.
group: board
kind: host-service
status: active
units: [plane-bridge.service]
binaries: [cmd/plane-bridge]
ports: ["8102 (webhook receiver, /healthz, /metrics)"]
health: http://host.docker.internal:8102/healthz
docs: [docs/plane-to-queue.md, docs/work-board/NOTES.md, docs/work-board/PLAN.md]
assumes: [planner.default, planner.default_email, executor.local, executor.local_email]
depends_on:
  - to: plane
    why: "webhooks in, API calls out (bot session for webhook management)"
  - to: rabbitmq
    why: "every board effect is published as a planetask event (events exchange → plane.inbound, consumed by loopd)"
---

## Purpose

The board → events path (ELR M9.2: Plane is an event-synced UI, not the
source of truth and not on the hot path). Receives HMAC-verified Plane
webhooks for every project in `PLANE_PROJECTS`, runs a catch-up sync on
start, and turns every board effect into one **planetask event** on the
events exchange (`internal/planetask`): routing key
`plane.<item-or-plan>.<action>`, action `create|schedule|update|cancel`.
The bridge holds no job-store writer and no job queue — loopd's planein
consumer (queue `plane.inbound`, bound `plane.#`) applies the events:
`create`/`schedule` ingest the plan/run job and publish it to the plan
or location lane (a run card with no `model:` label falls back to the
registry's `default_split_executor`, owner knob, `config/models.yaml`),
`update` appends comments to the job's message log and wakes the job
(card C4 — a comment is the owner talking to it, so a job waiting on its
user comes back), `cancel` parks it.
UI-side moves — a card in Planning, approve to Ready, Blocked, comments
— remain direct Plane writes (the outbox syncer below), not events.
Keeps `plan:`/`model:`/`run:` labels in step with `config/models.yaml`
and posts fit-check comments.

Echo guard, four layers, so the loop's own writes never feed back: the
bridge drops webhooks authored by the bot (`isBot`), skips comments
carrying the shared `plane-sync: ` prefix (`planetask.CommentPrefix`),
skips items the outward listener mirrored from an internal job
(`internal/bridge/mirror.go`, pf-5 — see the loop guard below), and the
planein consumer dedupes on the stable job id
`plane-<trigger>-<item>`. A broker outage is non-fatal: publishes
retry, the connection is watched, and the catch-up sync republishes the
board effects missed while the bridge was down.

Loop guard (pf-5, docs/plane-to-queue.md): the job store is the source of
truth and `internal/plane-sync` mirrors internal jobs onto Plane, so
every mirrored write comes back as a webhook. `evaluate` skips an item
that is either (a) a value in the listener's job→item map
(`BRIDGE_MIRROR_MAP`, default `$PLANE_SYNC_MAP`, then
`~/.local/share/jarvis/plane-sync/map.json`; re-read when its mtime
changes, so no restart is needed) or (b) carrying the `jarvis-job: <id>`
marker in its description (`queue.JobMarkerPrefix`, which still holds
when the map is missing or rebuilt). A hand-made card — no map entry, no
marker — keeps today's path: Ready + a model assignee becomes an internal
job. A missing map file is the normal first state and is not logged; a
map that exists but cannot be read or parsed is logged once and the
bridge runs on the marker check alone.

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
- Publishes planetask events to the events exchange (topic), bound to
  the durable `plane.inbound` queue consumed by loopd's planein
  consumer; the bridge publishes no jobs and writes no store.

## Configuration

- `EnvironmentFile: ~/.config/jarvis/agent.env` — `PLANE_URL`,
  `PLANE_API_KEY`, `PLANE_BOT_EMAIL`/`PLANE_BOT_PASSWORD`,
  `PLANE_PROJECTS`, webhook secret file; `BRIDGE_LISTEN` (default
  `:8102`); `BRIDGE_MODELS_FILE` (set to
  `/home/agent/deploy/ai-agent-build/config/models.yaml` — the deploy tree
  `jarvis-repo-refresh` moves to origin/main after every fetch, BOX-11; the
  label sync only sees a merged executor once that tree is fresh).
- `JARVIS_BOARD_OUTBOX` (default `$JARVIS_DATA_DIR/board-outbox`);
  `BRIDGE_OUTBOX_SYNC=0` turns the syncer off.
- `BRIDGE_MIRROR_MAP` (pf-5 loop guard): the job→item map the listener
  keeps; defaults to `$PLANE_SYNC_MAP`, then
  `$JARVIS_DATA_DIR/plane-sync/map.json`. The bridge reads it read-only.
- Board-label sync starts after the startup catch-up or after 2 min, whichever comes first (BOX-11: the catch-up can sit in Plane rate-limit backoff for hours and starved the sync). The sync itself is rate-limited across ~26 projects and takes minutes, not 15 s.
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
- A mirrored item re-entering the trigger check would queue a second job
  for work the store already holds (pf-5 loop guard): the map read is
  non-fatal, the `jarvis-job:` description marker is the second signal,
  and a hand-made card is never skipped.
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
