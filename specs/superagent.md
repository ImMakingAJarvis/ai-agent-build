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
- `superagent --guard-check -workdir DIR < fixtures` checks `block|allow <command>`
  lines without executing them and exits nonzero on any mismatch.
- Tools: shell, read, write, list, memory_search, web_fetch, rabbitmq,
  step_done, replan, finish.

## Configuration

- `SUPERAGENT_MODEL` pins a different engine model (default: the brain).
- Step/turn/replan/timeout bounds are flags (docs/superagent.md).
- `-guard-check` always uses a fresh Guard; `-no-guard` is ignored in this mode.
- Tool plugins are an internal extension API (`internal/superagent/toolplugin.go`):
  `ToolManifest` declares the tool and its settings; `ValidateToolManifest`
  checks the declaration and shared field rules.
- Stored `plugin.PluginConfig` entries are keyed by manifest ID. A non-nil
  stored `Enabled` switch overrides `DefaultEnabled`; stored values overlay
  non-nil field defaults. Stored-value validation is `plugin.ValidateValues`.
- The helpers do not add CLI flags, dashboard controls or ACTION dispatch;
  runtime registration is separate (see docs/superagent.md).

- A `finish` with ok is verified, not trusted: the verifier runs first,
  and with `--job` it runs the job's acceptance commands
  (`agentjob.AcceptanceCommands`) itself through the shell tool, under
  the Guard. A failing command means not done; a rejected finish replans
  while replans last. The agentjob finish gate runs the same commands
  again after the process exits.

## Data

- Works inside its work dir; no state of its own.
- A job-backed `rabbitmq` `yield` writes `continuation.md` and
  `continuation.json` under the job's data directory. The Markdown file's
  `In flight (corr ids)` and `Next steps` sections must be filled.

## Deploy

    go build -o /tmp/superagent ./cmd/superagent && sudo install -m 755 /tmp/superagent /usr/local/bin/superagent

## Verify live

    superagent "write the word ok to /tmp/sa-check.txt" && cat /tmp/sa-check.txt
    scripts/superagent-guard-check

## Failure modes

- `rabbitmq yield` refuses to park the job when either mandatory continuation
  section is empty (invariant 8); the job stays `running` so the round can
  retry with `in-flight` and `next-steps`.
- File-tool paths are confined after symlink resolution, including paths with
  `..` and new files with missing parents. The job-store write guard covers
  literal path fields; it does not parse shell command substitution or quoted
  paths containing whitespace.
