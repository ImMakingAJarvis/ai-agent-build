---
id: jarvis-mq
name: jarvis-mq (event CLI)
summary: The round's door into the event system — submit capabilities, listen/yield, results, mailboxes, sync call, message board, queue tools.
group: plumbing
kind: cli
status: active
binaries: [cmd/jarvis-mq, scripts/jarvis-review.sh, scripts/e2e-cap-echo.sh, scripts/e2e-event-flow.sh]
ports: ["— (CLI)"]
docs: [docs/event-driven.md]
depends_on:
  - to: rabbitmq
    why: "every subcommand talks to the broker"
  - to: switchboard
    why: "listen/unlisten write the switchboard's listener store"
  - to: postgres
    why: "job store (dual/db mode)"
---

## Purpose

- Capability loop: `caps`, `submit <cap>`, `listen`, `unlisten`,
  `listeners`, `results`, `call` (sync RPC; refuses `needs_brain_out`).
- Mailboxes: `ask`, `tell`, `answer`, `inbox`, `take`.
- Message board (`board <sub>`, gated on `plugins.message-board.enabled`;
  docs/event-driven.md "Message board", docs/work-board/plugins-plan.md):
  `post` (kinds post/question/answer/result, `--to`, `--reply-to`),
  `read`, `unread`, `who`, `join`, `leave`, `brief` (prompt injection —
  the round prompt's BOARD section; silent when the board is empty),
  `hook` (Claude Code PreToolUse/Stop JSON on stdin: unread posts as
  additionalContext, Edit/Write claim check + implicit claim, Stop
  blocked once on an unanswered question — fails open, exit 2 only to
  block), and the claim commands `check`, `claim`, `release`,
  `check-staged` (git pre-commit). Posts and claim/release notices go to
  the broker as `board.<channel>.<kind>` events; the message-board plugin
  is the only JSONL writer. Claims, cursors, presence and membership are
  read straight from the Redis read model (internal/msgboard) because the
  claimer needs the answer synchronously. Job id from
  `--job`/`$JARVIS_JOB_ID`, identity from the job's driver
  (`MailboxIdentityFor`), channels `task-<job>` (+ `epic-<group>` unless
  the group is a `solo_groups` value). Every sub takes
  `--job`/`--channel`/`--driver`.
- Queue tools: `publish`, `consume`, `peek`, `depth`, `queues`, `purge`,
  `delete`, `event`, `tail`.
- `event <routing-key>` publishes one lifecycle event. Accepted kinds:
  `job`, `agent`, `window`, `lease`, `worker`, `sched`, `stream`,
  `plugin`, `board` and `github` (the `plugin.<id>.<pattern>` and
  `board.<channel>.<action>` families, plus the two-segment
  `github.<event>`). `--body-file F` (or `--body`) publishes F's bytes as
  a complete event body instead of building one from `--data` — for
  replaying a recorded payload, e.g.
  `jarvis-mq event github.pull_request --body-file
  internal/githubevent/testdata/pr-merged.json`.
- `jarvis-review request <PR>` hands a PR to a reviewer's inbox.

## Interfaces

- Publishes to `cap.*`, `flow.*`, `agent.*.inbox`, the `events` exchange
  (board posts as `board.<channel>.<kind>`).
- `board` reads and writes the Redis read model (`jarvis:board:*`:
  streams, cursors, presence, claims) directly via `internal/msgboard`.

## Configuration

- `RABBITMQ_URL`, then the shared settings' RabbitMQ endpoint
  (`internal/infra`, pgq-3) — resolved by `queue.ResolveURL()`, the same
  source `NewConn` dials. **There is no built-in default** (JDB t6): with
  neither source naming a broker every subcommand fails with the
  resolver's message. `CAPABILITIES_FILE`.
- `jarvis-mq help` carries a `broker:` section (JDB t10) naming both
  endpoints: what a box-local command dials (`queue.ResolveURL()`) and
  what remote/LAN clients are advertised `111.1.2.27:5671, tls on`
  (`settings.AdvertisedRabbitMQ()`, the same string the dashboard serves
  at `GET /api/infra`). Advertising only — no subcommand's dial changes.
- `board`: `JARVIS_JOB_ID`, `JARVIS_REDIS`, `JARVIS_MODEL`; the gate is
  `plugins.message-board.enabled` in the settings file
  (`errq.SettingsPath()`) — off means every subcommand prints one line
  and exits 0 (`brief`/`hook` stay silent).

## Data

- Listener records under `~/.local/share/jarvis/listeners/`.
- Board read model in Redis (`jarvis:board:*`); the durable JSONL log
  under `~/.local/share/jarvis/board/` is written only by the
  message-board plugin.

## Deploy

    go build -o /tmp/jarvis-mq ./cmd/jarvis-mq && sudo install -m 755 /tmp/jarvis-mq /usr/local/bin/jarvis-mq

## Verify live

    jarvis-mq caps
    jarvis-mq call echo --input msg=ok      # round trip through cap-echo
    jarvis-mq event plugin.echo.ping --data a=1        # exits 0
    jarvis-mq board who                            # channels + who is here
    jarvis-mq board brief                   # with the plugin enabled
    jarvis-mq board post --job $JARVIS_JOB_ID "hello board"   # lands via the plugin

## Failure modes

- Flags after the subject were swallowed into it (fixed 2026-11-13).
- `answer` has no `--body`; findings land in the subject (2026-11-15).
- The installed binary printed the stub catalog until rebuilt (2026-11-13).
- `board post` publishes fire-and-forget semantics but returns the broker
  error; a dead broker fails the command loudly (the log only gets the
  post when the plugin consumes it).
- `board hook` fails open on everything — dead Redis, no job id, plugin
  off, malformed stdin — printing nothing and exiting 0.
