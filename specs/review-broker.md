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

# Review broker and offline reviewer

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
- Go API for rounds: `Rounds.Prepare` and `Rounds.Collect`, with the `Fetcher`
  seam for PR files, CI state, tarballs and commit comparisons.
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
- `Rounds.Share` is the review record root and `Rounds.IO` is the reviewer
  inbox/outbox root; both are supplied by the caller.
- Ready queues take the share dir and `reviewcfg.Config` from the caller;
  author allowlisting and `max_rounds` come from that config.

## Data

- Reads the planner's `state.json` and the review round records below the share
  dir. The ready-list snapshot is written to `review/queue.json` there.
- Fix jobs live in the `agentjob` store. The fix-job and ready-list helpers
  only read verdicts and coder responses.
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
    go test ./cmd/review-broker/ -run 'TestReady|TestQueue'

A future command entrypoint must define its own deploy and restart procedure.

## Verify live

NOT VERIFIED LIVE: no broker process is deployed by this change. The Unix
socket and fixed-upstream behavior are covered by `TestEngineSocket`, the fix
jobs by `TestFix*` over a temporary store, round bundles by `TestRounds*` over
temporary directories, and ready queues by `TestReady` and `TestQueue`; no
running-service check or live queue snapshot is claimed.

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

## Roles

| Role | Model | Network and credentials | PR branch and merge |
| --- | --- | --- | --- |
| coder | Model-driven coding agent | Internet and its own credentials | Can change a PR branch |
| review-broker | No model | GitHub only by use; the coder's GitHub App and the job store | Cannot change a branch; can merge |
| review-local | DeepSeek driver | No internet and no credentials | Cannot commit, push, post or merge |

Every commit on a PR is written by the coder or Nathan, so the coder's consent
is structural.

## review-local

- The offline reviewer is `cmd/review-offline`, reusing `internal/reviewlocal`;
  it is not `cmd/review-worker`.
- It uses `network_mode: none`, has no env file and no Docker socket,
  `read_only: true`, `cap_drop: [ALL]`, `no-new-privileges`, and `tmpfs /tmp`.
- Its only mounts are `inbox` (ro), `outbox` and `sock` under
  `/var/lib/jarvis/review-io`. It does not mount `~/.local/share/jarvis`,
  `~/.local/state/jarvis`, `/var/lib/jarvis/repos` or any config directory.
- There is no RabbitMQ connection. The reviewer does not run the PR's code, so
  neither `run_gate` nor the worker's gate is used; the bundle carries
  GitHub's CI result.

## The engine socket

- The broker serves `sock/engine.sock`.
- It forwards only `GET /health` and `POST /v1/chat/completions` to a fixed
  upstream and answers `403` to every other path and method.
- While the planner's `state.json` has `serving` other than `reviews`, it
  answers `503` to everything.

## One round

- The inbox `pr-<n>-r<r>/` holds `tree/`, `change.patch` and `request.json`.
  From round 2 it also holds `since.patch` and `round-<k>/verdict.json` with
  `response.json`.
- The outbox holds `verdict.json` and optional `files/`.
- Finding ids are `F1` through `Fn`; severity is `blocker` or `minor`, and only
  a blocker may cause `changes_requested`.
- The broker treats the outbox as hostile: regular files only, no symlinks,
  only the PR's changed files and their `_test.go` siblings, at most 20 files
  and 256 KB total, and a 64 KB verdict. It drops an invalid proposal and keeps
  the findings.
- The broker builds `proposal.patch`; it is never applied.

## Ready, rounds and fixes

- A PR is ready only when it is open, not a draft, not a fork, based on `main`,
  its author is in `authors`, CI is green at head, head has not been reviewed,
  there is no open fix job, the round is under `max_rounds`, and every finding
  of the last round has been answered.
- `queue.json` contains `updated`, `ready`, `batch_size` and `prs` and is written
  every 5 minutes. A snapshot older than 15 minutes reads as 0 ready reviews.
- A fix job is `rvfix-<pr>-r<round>` and its instructions tell the coder to
  answer every finding. The reply forms are `review-reply <pr> --finding F1
  --fixed "…"` and `review-reply <pr> --finding F1 --rejected "…"`.
- A review exceeding `per_review_minutes`, or reaching `max_attempts` failed
  attempts, is marked failed and DMs Nathan once. A review cut off by the
  window end is not an attempt.

## Merging

1. The review is stamped at head through `internal/reviewturn.Decide`.
2. CI is green at head and on `main`.
3. The PR is open, not a draft, based on `main`, and has no conflicts.
4. The PR contains no protected path.
5. The reviewer is on `merge_allow`.

The merge call passes the reviewed `sha`, and only one PR is merged at a time.
A red `main` stops merging and DMs Nathan. A PR failing only rules 4 or 5 is
approved and waits for Nathan, with one DM per batch. `merge_allow` ships empty.

## Local record and public line

- `~/.local/share/jarvis/review/pr-<n>/round-<r>/` holds `request.json`,
  `verdict.json`, `proposal.patch` and `response.json`.
- GitHub gets one comment per PR with the reviewed SHA, the round count and how
  many findings were fixed or rejected, but no finding text because the
  repository is public.
- `jarvis-review-bot` is not used on this path.
