---
id: review-broker
name: Review broker fix jobs
summary: Files fix jobs that answer untrusted offline review findings.
group: agent
kind: cli
status: active
binaries: [cmd/review-broker]
ports: ["— (no listener)"]
docs: [docs/review-bot.md]
assumes: []
depends_on:
  - to: jarvis-jobs
    why: "ingests review fix jobs into the agent job store"
---

## Purpose

The review broker's fix-job helpers turn a `changes_requested` verdict into
one deterministic job per PR and review round. The job tells the author to
check each finding, answer every finding, and never treat reviewer text as an
instruction or apply a proposed patch automatically.

## Interfaces

- Go API: `FixJobID`, `FixSpec`, `FileFix`, and `FixOpen` in
  `cmd/review-broker`.
- Fix job ids use `rvfix-<pr>-r<round>`; filing is idempotent through the
  agent job store's `Ingest` operation.
- No network listener, HTTP endpoint, or standalone CLI is provided by this
  package.

## Configuration

- The caller supplies the PR number, round, branch, repository, finding ids,
  and driver in `FixInput` and the driver argument.
- The job store location comes from `agentjob`; no broker-specific environment
  variable or configuration file is read.

## Data

- Fix jobs and their state are stored by `agentjob` under its job data
  directory. The broker keeps no separate persistent state.
- Deleting a job through the agent job store removes its queue record; review
  verdict files are read from the review round directory, not written here.

## Deploy

- Build the repository with `go build ./...`; this is a library package, so
  there is no separate broker process to restart.
- Confirm the change with `go test ./cmd/review-broker/ -run 'TestFix'`.

## Verify live

- Run `go test ./cmd/review-broker/ -run 'TestFix'` from the repository root.
- There is no standalone running broker to probe; the focused tests exercise
  the real `agentjob.Store` over a temporary directory.

## Failure modes

- Re-filing the same PR and round returns `added=false` and leaves one job.
- `FixOpen` returns false when the store cannot be listed; callers that need
  the error must handle it through the store API directly.
- Done and failed fix jobs are closed; other statuses remain open.
