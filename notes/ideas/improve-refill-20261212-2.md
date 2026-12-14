# Improve refill 2026-12-12 (second run) — themes considered

Job `improve-refill-20261212-2`. The first refill today (PR #388) put 9
entries into the repo's `config/improve-backlog.md`; this round follows the
newer job spec: append to the **live** file
`~/.local/share/jarvis/improve/backlog.md` (created this round, 10 entries).
Ideas note suffixed `-2` because `improve-refill-20261212.md` already exists.

## What I inspected

- The 30 most recent merged PRs (a very heavy day: #357–#388, mostly
  dashboard page polish #381–#387, engine-lan #364/#365, brain vision #376,
  256K ctx #372, deploy-apply #379, github-bridge #366, Kafka halt #367,
  review settle #371).
- Recent failed jobs (three fresh Dec-12 incidents: swap-failure/queue-site
  honesty `chat-1796943260-1556`, gallery crash after generation
  `chat-1796943318-2928`, !opus job routed to the local model
  `chat-1796944447-43dc`; the rest of the 93 are old Nov-era photo/E2E jobs).
- The 8 live proposals on `/improvements` (titles only) — to not re-pitch.
- The improve machinery itself: `scripts/improve_topup.py` (deployed copy and
  repo copy), `systemd/jarvis-improve-topup.service`, the repo backlog's 19
  slugs, and the job store's 13 `improve-*` ids (the claim ledger).

## Themes and why I picked what I picked

1. **Verify what just shipped (Nathan's bar: some entries must be about
   completed projects).** 8 of my 10 target PRs merged *today* and none has a
   verification round yet: engine-lan live check, brain vision end-to-end,
   the 256K ctx raise vs the 128K still stated in CLAUDE.md/round prompts and
   the context-guard hook, deploy-apply vs today's ~10 merges, github-bridge
   webhook delivery, review settle after merges, /notes link resolution.
   These are bounded: one probe or one log read each, output = UI PR,
   proposal, or honest no-op.
2. **Decisions queued by shipped changes.** The Kafka migration halt (#367)
   left three Kafka containers running — a decommission-or-keep decision is
   Nathan's, so it is a proposal-shaped entry, not a UI one.
3. **Fresh failures as inspection targets.** The !opus routing failure and the
   swap-failure incident are Dec-12 and map to concrete inspection targets
   (cloud-driver-routing, swap-failure-postmortem). The gallery-crash failure
   was **skipped**: `art-bench-ui` was consumed today and PR #385 just
   polished that UI — overlap risk.
4. **The improve loop itself → proposal, not backlog line.** Reading
   `improve_topup.py` for this job showed the deployed timer reads only
   `config/improve-backlog.md`; nothing in the repo references the live file
   this job appends to. That gap would kill the loop exactly when the repo
   file runs dry, and fixing it needs a decision on which file is canonical —
   posted as proposal `imp-20261212-04d34e` instead of a backlog line.
5. **Skipped as already covered:** worktree cleanup (`worktree-cleanup-proposal`
   unconsumed in the repo file), specs completeness (`specs-completeness`),
   dashboard /health (`dashboard-health-endpoint`), voice stage timing (backlog
   entry + live proposal), docs staleness (two live proposals), morning digest
   (just shipped #387 + consumed entry), /improvements page audit
   (`improve-proposal-ui`), loopd placement (live proposal), Plane ODO-20
   overview (external service; local driver can't verify it as well as the
   in-repo targets).

## Slug hygiene

All 10 slugs checked kebab-case and unique against: the live file (new), the
repo file's 19 entries, and every `improve-*` id in the job store (13, any
status). Closest calls: `kafka-decommission-proposal` vs the unconsumed
`kafka-shadow-ui` (page data vs stack decommission — different targets),
`engine-lan-live-check` vs `engine-health-verdict` (gateway reachability vs
VRAM arithmetic — different targets).