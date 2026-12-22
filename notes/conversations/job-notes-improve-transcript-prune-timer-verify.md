# job-notes — improve-transcript-prune-timer-verify (2026-12-15)

## Decisions
- Did NOT install the timer live: the improve-loop rules say system/deploy
  changes go through `jarvis-improve add` proposals, not this run. The fix is
  the missing installer (PR #708); installation is proposal
  imp-20261216-6cb567 part 1 (run `scripts/install_transcript_prune.sh`
  from /home/agent/deploy/ai-agent-build after #708 merges).
- Kept the unit files as shipped in #629 (no User=, root oneshot is fine —
  root can delete agent:nathan files; dir is drwx--S--- agent:nathan).

## Discoveries
- PR #629 (merged 2026-12-15) shipped script+units but NO installer, so the
  03:30 timer was never enabled. `systemctl list-timers` confirms only
  pg-backup + worktree-prune jarvis units.
- The job text conflates two stores: the prune script targets
  /var/lib/jarvis/transcripts (.jsonl round sidecars — currently only 32K,
  7 test files). The 22 GiB is ~/.local/share/jarvis/jobs: 1682 per-job
  transcript.txt files, 21.9 GiB total, 5.2 GiB older than 30d. The script
  would NOT shrink that; proposal imp-20261216-6cb567 covers it.
- scripts/git-hooks/pre-commit called `jarvis-mq claim check-staged` — no
  top-level `claim` subcommand exists in cmd/jarvis-mq/main.go (the check is
  `jarvis-mq board check-staged`). The hook failed EVERY commit when
  JARVIS_JOB_ID is set. Fixed in PR #708. Any worktree on an old branch keeps
  the broken hook until it rebases past the fix.

## Gotchas
- Pre-commit hook runs from the worktree's own scripts/git-hooks (relative
  core.hooksPath); fixing it requires committing the fix — the first commit
  attempt failed until the hook edit was staged in the same commit.
- "shrink verified" is not demonstrable yet: nothing in
  /var/lib/jarvis/transcripts is >30d old. Real pruning shows up once the
  jobs-store cleanup (proposal part 2) lands, or after 30 days of sidecars.

## What is left
- PR #708 open, MERGEABLE (gh-pr-wait exit 0), Discord notified.
- imp-20261216-6cb567 proposed: (1) install timer after merge, (2) extend
  pruning to jobs-store transcript.txt for terminal-state jobs.
- Nothing else; round done with code 0.