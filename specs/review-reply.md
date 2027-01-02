---
id: review-reply
name: Review reply CLI
summary: Records a coder's fixed or rejected answer for one finding in a local PR review round.
group: plumbing
kind: cli
status: active
compose: []
units: []
binaries: [cmd/review-reply]
ports: ["— (CLI)"]
docs: []
depends_on: []
---

## Purpose

`review-reply` lets a coder answer one finding from a reviewer's verdict without editing the shared review record by hand. It appends or replaces the finding's answer in the round's `response.json`.

## Interfaces

- `review-reply <pr> --finding F1 --fixed "what"`
- `review-reply <pr> --finding F1 --rejected "why"`
- `--round <n>` selects a round; `--round 0` selects the newest round on disk.
- Success prints `answered <finding>: <outcome>`; failures go to stderr and exit 1.

## Configuration

- `JARVIS_SHARE` overrides the share directory; otherwise `$HOME/.local/share/jarvis` is used.

## Data

- Reads `review/pr-<n>/round-<r>/verdict.json` and `request.json`.
- Reads an existing `response.json` when present and writes the updated response in the same round directory.
- Replaces the response through a same-directory temporary file and rename, so readers see the previous or new complete JSON, never a partially written destination.

## Deploy

Build from a checkout of `main` with `go build ./cmd/review-reply`. There is no long-running service to restart.

## Verify live

Run `go test ./cmd/review-reply/ -run TestReply`, then invoke the CLI against a temporary `JARVIS_SHARE` containing a review round and check that its `response.json` contains the answer.

## Failure modes

- Missing or invalid PR number, missing finding, or both/neither of `--fixed` and `--rejected` are usage errors.
- An unknown finding, a missing round, or unreadable round JSON is reported as an error without writing a response.
