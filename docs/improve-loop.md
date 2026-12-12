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
   kept by the think top-up. They only run when the improve queue is also
   empty — which is the "even the improvement runs came up with nothing"
   case: improve runs that find nothing close fast (a no-op finish), the
   improve backlog refills daily, and think jobs sit underneath until then.

Render / GPU-share work (aspirational, docs/render-network.md) slots between
1 and 2 when it exists.

## Improve runs

`scripts/improve_topup.py` (timer `jarvis-improve-topup.timer`, every
15 min, same pattern as the think top-up) keeps `IMPROVE_FLOOR` (default 2)
improve jobs ready, sourced from `config/improve-backlog.md` — one line per
inspection target (`- <slug>: <what to inspect>`). The slug becomes the job
id `improve-<slug>`; the job store is the claim ledger (a done job's id is
never re-queued). When the backlog runs out, one `improve-refill-<YYYYMMDD>`
job per UTC day inspects the stack broadly and appends fresh targets.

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

### Phase 2 — the approval page (scheduled, not yet built)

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