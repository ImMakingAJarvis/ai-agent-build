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
---

## Purpose

- Capability loop: `caps`, `submit <cap>`, `listen`, `unlisten`,
  `listeners`, `results`, `call` (sync RPC; refuses `needs_brain_out`).
- Mailboxes: `ask`, `tell`, `answer`, `inbox`, `take`.
- Message board (`board <sub>`, gated on `plugins.message-board.enabled`;
  docs/event-driven.md "Message board"): `post` (kinds post/question/
  answer/result, `--to`, `--reply-to`), `read`, `unread`, `who`, `join`,
  `leave`, `brief` (the round prompt's BOARD section; silent when empty),
  `hook` (Claude Code PreToolUse/Stop JSON on stdin: unread posts as
  additionalContext, Edit/Write claim check + implicit claim, Stop blocked
  once on an unanswered question — fails open), and the claim commands
  `check`, `claim`, `release`, `check-staged` (git pre-commit). Every
  sub takes `--job`/`--channel`/`--driver`; posts publish as
  `board.<channel>.<kind>` events, claims/cursors/presence go straight to
  the Redis read model (the claimer needs the answer synchronously).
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
  (board posts as `board.<channel>.<kind>`, with publisher confirms —
  unlike the fire-and-forget lifecycle events, a failed post fails loudly).
- `board` reads and writes the Redis read model (`jarvis:board:*`:
  streams, cursors, presence, claims) directly via `internal/msgboard`.

## Configuration

- `RABBITMQ_URL` (host default `127.0.0.1:5672`), `CAPABILITIES_FILE`.
- `board`: `JARVIS_JOB_ID`, `JARVIS_REDIS`, `JARVIS_MODEL`; the gate is
  `plugins.message-board.enabled` — off means every subcommand prints one
  line and exits 0 (`brief`/`hook` stay silent).

## Data

- Listener records under `~/.local/share/jarvis/listeners/`.
- Board read model in Redis; the durable JSONL log under the board's
  data dir is written only by the message-board plugin.

## Deploy

    go build -o /tmp/jarvis-mq ./cmd/jarvis-mq && sudo install -m 755 /tmp/jarvis-mq /usr/local/bin/jarvis-mq

## Verify live

    jarvis-mq caps
    jarvis-mq call echo --input msg=ok      # round trip through cap-echo
    jarvis-mq event plugin.echo.ping --data a=1        # exits 0
    jarvis-mq board who                            # channels + who is here

## Failure modes

- Flags after the subject were swallowed into it (fixed 2026-11-13).
- `answer` has no `--body`; findings land in the subject (2026-11-15).
- The installed binary printed the stub catalog until rebuilt (2026-11-13).
