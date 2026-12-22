# Improve refill 2026-12-15 (job improve-refill-20261215-1)

## What I inspected

- Live backlog (`~/.local/share/jarvis/improve/backlog.md`, 97 entries before
  this run), repo `config/improve-backlog.md`, and the job store (131
  `improve-*` jobs) — collected 139 taken slugs, checked every candidate.
- Recently merged PRs (30): today was dominated by the jobs-db part-1 epic
  (t30–t63), the plugins plan (plg-12/15/16/17), Kafka retirement (#701,
  Nathan's call), loopd claim gate (#698), deploy-apply fixes (#695/#696),
  and the stacked-PR rule (#699) written after #683 auto-closed.
- Open PRs (~30): mostly jobs-db part-1 stacked cards plus three deploy fixes.
- Live box probes: `jarvis-pg-backup.timer` exists (daily 03:30);
  `jarvis-worktree-prune.timer` now exists too; jarvis-loopd recreated
  00:15Z but still logging re-trigger lines; postgres published on
  111.1.2.27:5432; 106 failed jobs, none of them `improve-*` (so the
  improve loop itself is not the failure source — dropped that candidate).

## Themes considered

1. **Finished-project verification (Nathan's standing ask).** Today's merges
   are fresh and mostly unverified live: kafka-retire-verify,
   loopd-claim-gate-deploy, review-bot-plugin-effectiveness,
   run-sink-visibility, transcript-prune-timer-verify,
   hooks-path-precommit-check, pg-backup-offbox. Picked 7 of these.
2. **The jobs-db epic's own PR hygiene.** #699's new stacked-PR rule exists
   because a base merge killed #683; ~20 open PRs are in that epic right
   now, so jobs-db-stacked-pr-bases is time-sensitive. Picked.
3. **Security/exposure of a just-deployed service.** Postgres went live on
   the LAN address today; postgres-lan-exposure is a bounded, decision-worthy
   check. Picked.
4. **Deploy pipeline honesty.** A 21-target deploy failure streak surfaced
   with no visible alert path; deploy-failure-notification. Picked.
5. **Dropped candidates:** improve-job-failure-rate (evidence showed 0
   improve failures), pg-backup-timer-verify (timer already exists — folded
   the real question into pg-backup-offbox), jobs-db-cutover-blockers
   (the t60/t62 gate PRs already document the blockers; derivative),
   ha-mcp-endpoint-verify (external dependency, weak bound),
   message-board-plugin-adoption (overlaps review-bot-plugin-effectiveness).

## Why these 10

Each is one inspection target, closable in one round (UI PR, proposal, or
honest no-op), and none duplicates a taken slug. Weighting follows Nathan's
2026-12-12 rule: 7 of 10 are about things that shipped in the last 24h.

## Output

10 entries appended to the live backlog under
"appended 2026-12-15 by improve-refill-20261215-1". No PR (operational
data). No `jarvis-improve add` proposal — every finding is already framed
as a closable backlog target, and the two decision-worthy ones
(postgres-lan-exposure, pg-backup-offbox) carry their decision in the entry.