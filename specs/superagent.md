---
id: superagent
name: Super Agent
summary: A plan→act→verify agent loop on the local brain, usable as a job driver.
group: agent
kind: cli
status: active
binaries: [cmd/superagent]
ports: ["— (CLI)"]
docs: [docs/superagent.md]
depends_on:
  - to: engine
    why: "every plan/act/verify step is a brain call"
  - to: memory
    why: "memory_search tool"
  - to: rabbitmq
    why: "rabbitmq tool (caps, submit, listen, yield)"
  - to: board-cli
    why: "plane-board tool plugin (opt-in) reads and updates items through jarvis-board"
  - to: jarvis-jobs
    why: "--job mode reads the job and finishes it"
  - to: postgres
    why: "job store (dual/db mode)"
---

## Purpose

DeepSeek-style super agent (2026-11-04, PR #147): plans in JSON,
executes steps through a text `<ACTION>{tool,args}</ACTION>` protocol,
verifies, replans. A Guard blocks catastrophic commands and confines paths
to the work dir. Selected with `-driver superagent`.

## Interfaces

- `superagent "goal" | --prompt-file F | --job <id>`; exit 0 iff done.
- Tools: shell, read, write, list, memory_search, web_fetch, rabbitmq,
  board (opt-in tool plugin), step_done, replan, finish.

## Configuration

- `SUPERAGENT_MODEL` pins a different engine model (default: the brain).
- Step/turn/replan/timeout bounds are flags (docs/superagent.md).
- The opt-in `board` tool uses `board_bin`; empty uses `jarvis-board` on
  PATH. Its writes go through the CLI's board outbox.

- A `finish` with ok is verified, not trusted: the verifier runs first,
  and with `--job` it runs the job's acceptance commands
  (`agentjob.AcceptanceCommands`) itself through the shell tool, under
  the Guard. A failing command means not done; a rejected finish replans
  while replans last. The agentjob finish gate runs the same commands
  again after the process exits.

## Data

- Works inside its work dir; no state of its own. The `board` tool stores
  no state; `jarvis-board` queues its writes in the board outbox.

## Deploy

    go build -o /tmp/superagent ./cmd/superagent && sudo install -m 755 /tmp/superagent /usr/local/bin/superagent

## Verify live

    superagent "write the word ok to /tmp/sa-check.txt" && cat /tmp/sa-check.txt

## Failure modes

- None recorded since 2026-11-04.
- The `board` tool rejects malformed item refs and unknown ops; `describe`
  is unavailable from a round, and CLI errors are returned to the caller.
