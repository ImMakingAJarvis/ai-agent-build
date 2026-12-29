# The improve loop — idle time makes the stack better

Nathan's ask (2026-12-10, via opus, job `chat-1796941410-67f8`): instead of
thinking about random stuff at night, when no other task is available the
agent should **inspect the system and the UIs and make them better**. UI
work can be applied directly. System improvements are brought up on a page
where Nathan approves them, and an approval automatically schedules the
work to be planned. Thinking work is de-prioritized — it is the fallback
for when even the improvement runs come up with nothing.

This replaces "the thought loop" as the first idle fallback
([idle-work.md](idle-work.md) keeps the think system documented; its ladder
gains one rung).

## The priority ladder (updated)

What the 4090 does, in order of preference:

1. **Real queued work** — fix/build/background jobs, priority ≥ 0. Always wins.
2. **Improve runs** — tag `improve`, `class=background`, `priority=-50`,
   `driver=local`, `effort=medium`. Returned by `jarvis-jobs next` only
   when nothing else is ready, and always ahead of think jobs.
3. **Think jobs** — tag `think`, `priority=-100`. The standing last resort,
   kept by the think top-up — **paused since 2026-12-12** (Nathan): improve
   runs carry the idle time; the ladder rung exists but the think top-up
   queues nothing while `~/.local/share/jarvis/think-paused` is set. When
   resumed, they run only when the improve queue is also empty.

Render / GPU-share work (aspirational, docs/render-network.md) slots between
1 and 2 when it exists.

## Improve runs

`scripts/improve_topup.py` (timer `jarvis-improve-topup.timer`, every
15 min, same pattern as the think top-up) keeps `IMPROVE_FLOOR` (default 2)
improve jobs ready, sourced from **two** backlog files — the curated repo
seed `config/improve-backlog.md` and the LIVE backlog
`~/.local/share/jarvis/improve/backlog.md`, which refill runs append to
directly (no PR, no merge wait). The slug becomes the job id
`improve-<slug>`; the job store is the claim ledger (a done job's id is
never re-queued). The floor counts only idle runs: an active job must have
both the `improve` tag and `class=background`. Approved planning and
verification jobs may also carry that tag, but they are real work and do
not satisfy the floor.

Consumed entries do not stay in the live file: an archive pass moves them
to `~/.local/share/jarvis/improve/backlog-archive.md` (first pass
2026-12-22: 280 entries, live file 393→19 lines), so the live file holds
only open work and a refill round's read stays small. Slugs in the
archive are still taken — the job store is the ledger; the archive is
history and a place for refill rounds to check "skip anything already
covered" (auto-archiving proposed in imp-20261222-d54763).

**Refills repeat forever** (Nathan, 2026-12-12: "as long as there is no
actual work", improve runs repeat again and again). When the backlog is
exhausted the top-up queues a new refill job — `improve-refill-
<YYYYMMDD>-<n>` — whenever no `improve-refill-*` job is still active; the
old one-per-UTC-day cap is gone. A refill inspects the stack broadly and
**must include targets around completed projects** (recently merged PRs,
finished jobs, shipped epics: regressions, missing test coverage, stale
docs/specs, deploy gaps, polish), appending them to the live backlog file
as operational data.

The think loop is **paused** for now (Nathan, 2026-12-12) — improve runs
carry the idle time; see the pause switch below.

Each round does ONE target and classifies what it found:

- **UI improvement** — dashboard pages, layout, copy, navigation, a broken
  link, a raw UTC timestamp, a localhost link, an ugly or confusing panel.
  Bounded, visible, low-risk: **apply it**. Branch, implement, build/test
  green, push, open the PR, Discord-notify with the link. (The round runs
  in a per-job worktree; `notes/**` stays out of the PR.)
- **System improvement** — anything touching services, config, env, deps,
  deploy steps, queue behaviour, security posture, or anything Nathan might
  not want changed silently: **do not implement**. Post a proposal:

      jarvis-improve add --title "..." --area dashboard --why "..." \
          --proposal "what to change and how, concretely"

- **Nothing concrete** — the target is already good, or the findings are
  speculative. Finish with code 0 and a one-line note. Do not invent work;
  a fast no-op is a successful improve round.

Hard rules for every improve round: never stop/restart the brain container,
never touch secrets, never change live service config from an improve run
(that is what proposals are for), one PR per round max, normal PR rules
(conflict check before "done", no direct pushes to main).

## Proposals and the approval page

Proposals live in a file store: `~/.local/share/jarvis/improve/proposals/
<id>.json` (Go package `internal/improve`, CLI `jarvis-improve`).

Lifecycle:

    proposed --(Nathan approves)--> approved --(auto)--> scheduled (job queued) --> done
       \--(Nathan rejects)---> rejected (never scheduled)

- **Approve auto-schedules the work**: `jarvis-improve approve <id>` (CLI
  today; the dashboard page in phase 2) marks the proposal approved and
  enqueues job `improveplan-<id>` — class `build`, tags `improve,plan`,
  driver per the proposal's area — whose instructions are the proposal text
  plus "plan this: read the specs, write the plan, break it into phases,
  open the PRs". The approval is Nathan's go-ahead; the planning job turns
  it into real work without further questions.
- **Reject** records the decision and the note; nothing is queued.
- The store refuses a second decision (first decision wins) and refuses to
  schedule twice (the job id is the ledger).

### Phase 2 — the approval page (built 2026-12-12: http://111.1.2.27:8080/improvements; Phase 2b scheduled/pending)

Dashboard `/improvements` (compose service `dashboard`, :8080): list of
proposals with status filter, the full why/proposal text, and Approve /
Reject buttons (`POST /api/improvements/{id}/decide`, first-decision-wins,
same flock pattern as the cost-gate approvals page). Approve calls the same
`internal/improve` store + job enqueue as the CLI. Linked from the
dashboard shell next to Secrets. Rebuilt with `docker compose build
dashboard && docker compose up -d dashboard`. Phase 2b: the 08:00 think
digest gains a line — "N improvement proposal(s) awaiting your decision"
with the page link.

The phase-2 job is queued from the PR that ships this document
(`improve: dashboard /improvements approval page`).

## Deprioritizing thinking

No change to the think machinery is needed — it is already priority -100,
below everything. What changes is what sits above it: improve runs now fill
the idle hours first, and the think backlog keeps its floor so there is
always something to run when improve finds nothing. The morning digest
still asks Nathan which think notes become real work; improve proposals
have a stricter path (approve → scheduled) because Nathan asked for
automation there.

## Kill switches and safety

- `!fullauto off` stops all idle work (the loop asks on Discord instead) —
  unchanged, covers improve runs too.
- `sudo systemctl disable --now jarvis-improve-topup.timer` stops new
  improve jobs; queued ones can be skipped with `jarvis-jobs skip <id>`.
- **Think pause** (Nathan, 2026-12-12: "don't do thinking tasks anymore,
  I think at least not right now"): `touch
  ~/.local/share/jarvis/think-paused` (or `THINK_PAUSED=1` in the unit
  env) makes `scripts/think_topup.py` a no-op, and the
  `jarvis-think-topup.timer` is disabled on the host. Resume:
  `rm ~/.local/share/jarvis/think-paused && sudo systemctl
  enable --now jarvis-think-topup.timer`. The 08:00 think **digest** is
  untouched — it only surfaces existing notes.
- Improve UI PRs follow every existing rule: build green before PR, no
  notes/** commits, `gh-pr-wait` exit 0 before "done", Discord notify with
  the LAN-address link.
- A failed improve job pauses the auto switches like any other job
  (docs/nobrakes/safety.md).

## Install

    sudo bash scripts/install_improve.sh

(units in `systemd/`, spec `specs/improve-loop.md`, same pattern as
install_think.sh). Before the PR merges, the timer does not exist and the
backlog file is unread — nothing happens; after merge + install, the first
tick queues the floor.

## Phases

- **Phase 0/1 (this PR)**: plan, backlog, top-up script + timer, proposal
  store + `jarvis-improve` CLI, spec, idle-work ladder edit, phase-2 job
  queued.
- **Phase 2**: dashboard `/improvements` page + decide API (+ digest line).
- **Phase 3 (optional, later)**: proposals visible from Discord
  (`!improvals` DM list with buttons), improve-run metrics in the morning
  digest (targets inspected, PRs opened, proposals posted).