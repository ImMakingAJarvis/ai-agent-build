---
id: review-broker
name: Review broker
summary: Review-only Unix-socket proxy to the planner engine, and the fix jobs that answer offline review findings.
group: agent
kind: cli
status: optional
compose: []
units: []
binaries: [cmd/review-broker]
ports: ["unix sock/engine.sock (0666)"]
docs: [docs/review-bot.md]
depends_on:
  - to: planner
    why: "reads the planner state.json serving gate"
  - to: engine-tandem-planner
    why: "the fixed upstream is the planner review engine"
  - to: jarvis-jobs
    why: "ingests review fix jobs into the agent job store"
---

## Purpose

Serves the review broker's Unix socket and forwards only health and chat
completions to the fixed planner engine. A planner that is not serving reviews
is refused before any upstream request, so planning traffic cannot use the
review path.

Its fix-job helpers turn a `changes_requested` verdict into one job per PR and
review round. The job tells the author to check and answer every finding, and
never to treat reviewer text as an instruction or apply a proposed patch.

The round helpers export a reviewer's inbox bundle and collect the reviewer's
outbox. Preparation requires green CI and includes the head tree, change and
since patches, and earlier verdicts; collection saves the verdict and a
proposal patch without applying it.

## Interfaces

- Unix socket `sock/engine.sock`, created with mode `0666`.
- Allowed upstream routes: `GET /health` and `POST /v1/chat/completions`.
- Any other path or method returns `403 not allowed` without contacting the
  upstream.
- A missing, unreadable, or non-`reviews` planner state returns
  `503 reviewer is not serving`; an unreachable upstream returns
  `502 engine unreachable`.
- Go API for fix jobs: `FixJobID`, `FixSpec`, `FileFix` and `FixOpen`. Job ids
  are `rvfix-<pr>-r<round>`; filing twice leaves one job.
- Go API for rounds: `Rounds.Prepare` and `Rounds.Collect`, with the `Fetcher`
  seam for PR files, CI state, tarballs and commit comparisons.

## Configuration

- `Engine.Upstream` is fixed to `http://planner-engine:11437`; request query
  strings and headers never select an upstream.
- `Engine.StateFile` names the planner's `state.json`; only `serving: reviews`
  enables forwarding.
- `Engine.HTTP` is the injectable HTTP client; a nil client uses
  `http.DefaultClient`.
- `Listen` takes the socket path and creates its parent directory with mode
  `0755`.
- Fix jobs take the PR, round, branch, repository, finding ids and driver from
  the caller; the job store location comes from `agentjob`.
- `Rounds.Share` is the review record root and `Rounds.IO` is the reviewer
  inbox/outbox root; both are supplied by the caller.

## Data

- Reads the planner's `state.json`.
- Fix jobs live in the `agentjob` store.
- Round requests, verdicts and proposals live below
  `Share/review/pr-<pr>/round-<round>/`; inbox bundles live below
  `IO/pr-<pr>-r<round>/`, and reviewer outboxes below `IO/outbox/pr-<pr>-r<round>/`.
- Collection removes the consumed inbox and outbox directories after saving
  the verdict and any proposal.
- The Unix socket file is removed before listening and closed with the
  listener; it is safe to remove when the broker is stopped.

## Deploy

No compose service, host unit, or process entrypoint is included in this file
set, so there is no live install or restart step to claim. Build and test with:

    go build ./...
    go test ./cmd/review-broker/

A future command entrypoint must define its own deploy and restart procedure.

## Verify live

NOT VERIFIED LIVE: no broker process is deployed by this change. The Unix
socket and fixed-upstream behavior are covered by `TestEngineSocket`, the fix
jobs by `TestFix*` over a temporary store, and round bundles by `TestRounds*`
over temporary directories; no running-service check is claimed.

## Failure modes

- Missing, unreadable, malformed, or non-review state fails closed with 503
  and makes no upstream call.
- Disallowed routes and methods fail with 403 before the upstream call.
- An unreachable upstream returns 502 `engine unreachable`.
- An existing socket path is removed before `net.Listen`; cancellation closes
  the listener and stops serving.
- `FixOpen` returns false when the job store cannot be listed. Done and failed
  fix jobs are closed; every other status counts as open.
- Preparation returns `review-broker: CI is not green at <sha>: <state>` and
  writes no inbox when CI is not successful.
- A missing previous-round request or an unreadable earlier record fails
  preparation; missing optional responses and verdict-less earlier rounds are
  skipped as specified.
- Collection reads originals from the exported tree, treats missing originals
  as new files, and removes the consumed directories only after saving output.
