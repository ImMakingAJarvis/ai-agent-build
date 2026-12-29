---
id: improve-loop
name: Improve loop (idle-time system/UI improvement)
summary: When the real queue drains, improve jobs inspect the system and UIs — UI fixes ship as PRs, system improvements become proposals that the owner approves and that auto-schedule planning jobs.
group: agent
kind: timer
status: active
units: [jarvis-improve-topup.service, jarvis-improve-topup.timer]
binaries: [cmd/jarvis-improve, scripts/improve_topup.py, scripts/install_improve.sh]
ports: ["— (timer + CLI)"]
docs: [docs/improve-loop.md]
depends_on:
  - to: jarvis-jobs
    why: "improve jobs are queued into and claimed from the agentjob store"
  - to: discord
    why: "improve runs notify PRs; the owner is the approver"
  - to: postgres
    why: "job store (dual/db mode)"
---

## Purpose

Nathan (2026-12-10): idle time should inspect the system and the UIs and
make them better, not think about random stuff. Improve jobs (tag
`improve`, class background, priority -50 — above the think jobs' -100,
below every real job) do one inspection target per round from the backlog.
Bounded UI fixes are applied directly (PR); system improvements are posted
as proposals for the owner's approval; nothing concrete found is a fast
no-op. Since 2026-12-12 (Nathan) the loop repeats forever while there is
no real work: refills are no longer capped per day, refills must seed
targets around completed projects (recent PRs, done jobs, shipped epics),
and the think fallback is paused (`think-paused` flag).

## Interfaces

- `jarvis-improve-topup.timer` (15 min) runs `scripts/improve_topup.py`,
  which keeps `IMPROVE_FLOOR` (default 2) idle improve jobs ready from the
  repo backlog plus the live backlog. The floor counts only active jobs
  with both the `improve` tag and `class=background`; tagged build or
  verification jobs are real work and do not satisfy it. When the backlog
  is exhausted it enqueues an `improve-refill-<YYYYMMDD>-<n>` job —
  repeatable, gated only on no `improve-refill-*` job being active (not
  one per day any more).
- `jarvis-improve` CLI: `add`, `list`, `show`, `approve`, `reject`,
  `schedule`. Approve records the decision and queues the planning job
  `improveplan-<proposal-id>` (class build, tags improve,plan); the first
  decision wins and a scheduled proposal is never re-queued.
- Dashboard (phase 2, live): `/improvements` page — proposals with a
  status filter, the why/proposal text and Approve/Reject buttons — and
  `POST /api/improvements/{id}/decide {approve, by, note}`. Both the CLI
  and the page go through `internal/improve.Schedule`, so the queued job
  and its instructions cannot drift between the two entry points.

## Configuration

- Env for the top-up: `JARVIS_REPO_DIR`, `JARVIS_DATA_DIR`,
  `IMPROVE_FLOOR` (2), `IMPROVE_PRIORITY` (-50).
- Env for the CLI: `JARVIS_DATA_DIR` (default `~/.local/share/jarvis`).
- Backlog, two sources merged (repo first): the curated seed
  `config/improve-backlog.md` and the LIVE file
  `<JARVIS_DATA_DIR>/improve/backlog.md`, appended by refill runs
  (operational data — never PR'd). One `- <slug>: <target>` line per
  entry; the slug becomes the job id `improve-<slug>`. Consumed entries
  (slug has a job in the store, any status) are moved out of the live
  file to `<JARVIS_DATA_DIR>/improve/backlog-archive.md` by an archive
  pass (first 2026-12-22); slugs there stay taken.

## Data

- Proposals: one JSON file per proposal under
  `<JARVIS_DATA_DIR>/improve/proposals/<id>.json` (id `imp-<YYYYMMDD>-
  <6hex>`; statuses proposed → approved → scheduled, or rejected). Go
  package `internal/improve`.
- Live-backlog archive: `<JARVIS_DATA_DIR>/improve/backlog-archive.md` —
  consumed entries moved out of the live file (manual passes for now;
  auto-archiving proposed in imp-20261222-d54763). The job store is
  still the claim ledger: archiving never re-opens a slug.
- Improve jobs and their transcripts in the agentjob store like any job.

## Deploy

    sudo bash scripts/install_improve.sh

(The CLI installs with the other `cmd/` binaries via the normal build;
the dashboard page in phase 2 ships with the dashboard image rebuild.)

## Verify live

    systemctl list-timers 'jarvis-improve*' --no-pager
    jarvis-jobs list | grep improve        # floor of improve jobs ready
    jarvis-improve list                   # proposals (empty until a run posts one)
    curl -s http://111.1.2.27:8080/improvements | head -c 300   # the page
    journalctl -u jarvis-improve-topup -n 20 --no-pager

## Failure modes

- New 2026-12-10; nothing recorded yet. A missing backlog or job store is
  a logged no-op, never a failed unit. An approve whose enqueue failed
  leaves the proposal `approved` — retry with `jarvis-improve schedule
  <id>`.