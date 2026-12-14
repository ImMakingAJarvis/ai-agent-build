# Improve refill — 2026-12-13 (job improve-refill-20261214-1)

The backlog ran out again, so this round inspected the stack broadly and
appended 8 new targets to the live backlog
(`~/.local/share/jarvis/improve/backlog.md`). No PR — the append is
operational data, not repo work.

## What I looked at

- `jarvis-stack-status` snapshot (42 containers, 2 engines, queue 108 parked
  / 6 waiting / 104 failed / 86 dep-blocked) instead of re-discovering it.
- The last 40 merged PRs — the shape of what just shipped.
- The failed and parked bands, and the waiting band's preconditions.
- Live dashboard probes: `/` (plan view), `/settings`, `/users`, `/health`.
- The live backlog + `config/improve-backlog.md` + the job store, to make the
  new slugs unique across all three.

## The dominant theme: nine PRs shipped, none of them verified live

The merge log for the last day is almost entirely *build* work on five
fresh epics — multi-user (`mu-2`..`mu-9`), LiveKit voice (`livekit-1`..`7`,
`vc-3`..`6`), the parallel queue (`pq-3`..`5`), local workers (`lw-5`), the
error queue (`eq-2`..`5`) — plus the resource scheduler (`pf-6`..`8`). The
only verification-shaped entries in the whole log are `pq-5`, `pq-6` and
`pf-6`, i.e. the parallel queue and one resource-scheduler card.

That matters more than usual because the voice epic needed three *fix* PRs
right after it shipped — #455 ("use tts-1 so the voice agent actually
speaks"), #458 ("exits without interpreter finalization, deploy build abort
134") and #462 ("page URL fallback + wrong example IP"). Three blind fixes
in a row is the signature of a stack that was never seen working. Probing
`jarvis-livekit-agent` confirmed it: the worker registered with
`"agent_name": ""` and its logs since 00:32 are registration lines only —
no call has ever been placed. So `livekit-agent-call-verify` is the top
entry by value.

The same gap shows up as a *process* hole rather than a product one: the
verify job for PR #466 (`verify-local-planner-466`) is **parked** even though
that PR merged an hour ago. A merged PR whose verify job parks is exactly
the "called done without being seen working" failure the owner's own
definition-of-done complains about, so `verify-job-lifecycle` is aimed at the
handoff, not at one PR.

## Why these 8

Six are about just-completed work, as Nathan asked:

| slug | shipped work it audits |
|---|---|
| `livekit-agent-call-verify` | #430–#435, #439, #455, #458, #462 |
| `multi-user-live-check` | #440–#446 (mu-2..mu-9) |
| `errq-settings-verify` | #447, #448 (eq-2, eq-5) |
| `verify-job-lifecycle` | #466 (merged, verify parked) |
| `plan-pr-followthrough` | #461, #463, #464 (plan-only) |
| `review-request-empty-subject` | the EVB-36 reviewer flow |

Two are about the queue's own health, found by reading the parked band rather
than the code:

- `dep-blocked-cascade-ui` — 86 dep-blocked cards, and the parked band shows
  single failures cascading into chains (`plan-epic-planner-…-18` failed →
  five descendants parked behind it). The `/` plan view has Running /
  Runnable now / Waiting but names no blocked card, so an operator cannot see
  what is stuck or what would unblock it.
- `stale-waiting-jobs` — `voice-tts-verify` has been `waiting` since
  2026-11-12 on an unanswered Discord ask (SSH to the HA box). A waiting job
  whose precondition can never be met is invisible: nothing marks its age or
  expires it.

`plan-pr-followthrough` is deliberately a *maybe-no-op*: MAC, DSA and PLG are
all already in `PLANE_PROJECTS`, so the plans did produce projects — the open
question is only whether the cards they name exist.

## What I rejected, and why

- **`/health` on :8080 is still 404** — real, but `dashboard-health-endpoint`
  already claims it. Skipped.
- **A "settings page is stale" target** — I probed it first and it was wrong:
  `/settings` does carry GPU priority and the planner role picker (pf-7/pf-8,
  eq-2). Dropped rather than queue a target that would close as a no-op.
- **`/users` and `/api/users` answer 200 with no auth** — looked like a
  security hole, but `internal/dashboard/auth.go` documents `DASHBOARD_AUTH=off`
  as the deliberate LAN bypass where every request runs as nathan/owner. Not a
  bug; folded into `multi-user-live-check` as a thing to confirm rather than
  a finding.
- **More UI polish targets** (map, kanban, secrets) — all already in
  `config/improve-backlog.md`.

## No new proposal this round — deliberately

I did not post a `jarvis-improve add`. There are already **18 proposals
pending and none approved**, so an nineteenth would add to a pile nobody is
triaging rather than surface a decision. The one thing that genuinely wants
Nathan's call — what to do with the 86 dead dep-blocked cards (replan the
chain, fail it, or abandon it) — is captured inside
`dep-blocked-cascade-ui`, which is the round that can show him the shape of
the problem. I flagged the proposal pile-up in the Discord note instead.

## One thing I checked because it would have silently voided this job

A pending proposal (`imp-20261212-04d34e`) said `improve_topup.py` reads only
the repo's `config/improve-backlog.md`, which would mean every append by every
refill run feeds nothing and the loop dies anyway. I verified it rather than
assuming: the deployed copy the timer actually runs
(`/home/agent/deploy/ai-agent-build/scripts/improve_topup.py`) now reads
**both** files, and importing its `backlog_entries()` returns 37 entries with
all 8 new slugs present and none deduped away. The appends will be consumed.
(The agent checkout at `/home/agent/ai-agent-build` does *not* have the fix —
harmless, the timer does not run from there, but worth knowing.)