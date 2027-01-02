---
id: review-offline
name: Offline review loop
summary: Polls review inbox bundles and writes reviewer verdicts through the offline tool set.
group: agent
kind: cli
status: optional
compose: []
units: []
binaries: [cmd/review-offline]
ports: ["— (CLI; Unix-socket client)"]
docs: []
assumes: [planner.default]
depends_on:
  - to: review-broker
    why: "provides the fixed engine Unix socket"
  - to: engine-tandem-planner
    why: "serves the local review model"
---

## Purpose

Runs one bounded local-review conversation for each pending PR round. The
inbox tree is read-only; proposed files and the verdict go to the matching
outbox directory.

## Interfaces

- No TCP listener. The client sends `POST /v1/chat/completions` through
  `sock/engine.sock` under the review I/O directory.
- Reads `inbox/pr-<n>-r<r>/request.json`, `change.patch`, and `tree/`.
- Writes `outbox/pr-<n>-r<r>/verdict.json` and proposed files below `files/`.

## Configuration

- `REVIEW_IO_DIR` — review I/O root; default `/var/lib/jarvis/review-io`.
- `REVIEW_MODEL` — local reviewer model; default `deepseek-v4.1-flash-1214-q2`.
- `REVIEW_PROMPT_FILE` — reviewer rules file; default `/prompts/review-offline.md`.
- Polling, turn, and token limits have defaults in `cmd/review-offline/loop.go`.

## Data

- Inbox bundles are immutable inputs. The runner never writes into `tree/`.
- Outbox verdicts and proposed files are retained for the review consumer;
  the runner does not apply proposals to the repository.

## Deploy

This change adds a CLI package, not a compose service or host unit. Build and
test from `main` with:

    go build ./...
    go test ./cmd/review-offline/ -run TestRunOnce

There is no live install or restart step claimed by this change.

## Verify live

NOT VERIFIED LIVE: no deployed `review-offline` process is included in this
change. The Unix-socket conversation, verdict writing, engine errors, and turn
limit are covered by the package tests; no running-service check is claimed.

## Failure modes

- A missing inbox, malformed `request.json`, unreadable prompt, or unavailable
  engine socket is reported without writing a verdict.
- Engine errors and tool errors are returned to the runner; the run loop logs
  and retries rather than exiting.
- A conversation that does not save `write_verdict` within `MaxTurns` returns
  an explicit turn-limit error.
