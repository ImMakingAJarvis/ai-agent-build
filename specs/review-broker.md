---
id: review-broker
name: Review broker
summary: Review-only Unix-socket proxy, fix jobs, and ready-review queue snapshots.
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

The ready-list helpers classify open PRs from GitHub and the local review
round records, then write the ready count and PR rows that the planner
controller reads.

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
- Go API for ready queues: `States`, `Ready`, `QueuePath`, `WriteQueue` and
  `ReadQueue`. The snapshot is `review/queue.json` below the Jarvis share dir,
  with `updated`, `ready`, `batch_size` and `prs` fields.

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
- Ready queues take the share dir and `reviewcfg.Config` from the caller;
  author allowlisting and `max_rounds` come from that config.

## Data

- Reads the planner's `state.json` and the review round records below the share
  dir. The ready-list snapshot is written to `review/queue.json` there.
- Fix jobs live in the `agentjob` store; verdicts and coder responses are read
  from the review round directory, not written here.
- The Unix socket file is removed before listening and closed with the
  listener; it is safe to remove when the broker is stopped.

## Deploy

No compose service, host unit, or process entrypoint is included in this file
set, so there is no live install or restart step to claim. Build and test with:

    go build ./...
    go test ./cmd/review-broker/
    go test ./cmd/review-broker/ -run 'TestReady|TestQueue'

A future command entrypoint must define its own deploy and restart procedure.

## Verify live

NOT VERIFIED LIVE: no broker process is deployed by this change. The Unix
socket and fixed-upstream behavior are covered by `TestEngineSocket`, the fix
jobs by `TestFix*` over a temporary store, and ready queues by `TestReady` and
`TestQueue`; no running-service check or live queue snapshot is claimed.

## Failure modes

- Missing, unreadable, malformed, or non-review state fails closed with 503
  and makes no upstream call.
- Disallowed routes and methods fail with 403 before the upstream call.
- An unreachable upstream returns 502 `engine unreachable`.
- An existing socket path is removed before `net.Listen`; cancellation closes
  the listener and stops serving.
- `FixOpen` returns false when the job store cannot be listed. Done and failed
  fix jobs are closed; every other status counts as open.
