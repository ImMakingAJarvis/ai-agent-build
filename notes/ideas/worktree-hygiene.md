# worktree-hygiene — 52 worktrees, 257 branches, no convention

## What I found (2026-11-26)

- **52 worktrees** across **5 locations**: `/home/agent/ai-agent-build/.wt-*` (4),
  `/home/agent/ai-agent-build/.worktrees/*` (10), `/home/agent/wt-*` (28),
  `/home/agent/worktrees/*` (4), plus strays in `/home/agent` (ktools,
  aab-moe150, plans-wt, ai-agent-build-mobile, .wt-moe128k) and `/tmp` (4).
  No doc or script defines where a worktree goes — each round invented a
  location.
- **257 local branches: 246 are already merged into `origin/main`**, 11
  unmerged. Only **1 open PR** (#303, `phase-voice-stream`). The pile is
  ~96% dead.
- Disk is **2.8 GB total** — cheap. The real costs are confusion: a
  `git worktree list` you can't trust at a glance, 257 branches to scan,
  and the risk of acting on a stale tree (e.g. `/tmp/notes-final` shows
  443 files deleted vs its branch).
- **Unmerged branches (11):**
  - keep — active: `phase-voice-stream` (PR #303 open), `epics/ELR-1`
    (today's commit, ELR jobs in queue), `elr-31-loop` (today),
    `epics/CTX-1` (Nov 22), `epics/TST-4` (Nov 8)
  - abandoned, **no PR ever opened**: `feat-dashboard-machine-panel-11-07`,
    `fix-brain-systemd-leftovers-11-07`, `phase-token-ledger` (Nov 7),
    `phase-pwa-mic-autostop` (Oct 27), `phase-worker-owner-messages`
    (Oct 26, 1 commit ahead), `phase-5-set-up-docker-nvidia-container-toolkit`
    (Oct 22)
- **Worktrees with real uncommitted content** (the only deletion risk):
  - `.worktrees/epic-ODO-1--task-2` — 15 files: uncommitted ODO code
    (`cmd/odo/`, `internal/api/`, …) on a base from PR #293. ODO Plane
    tasks are `skipped` in the queue, so this looks like an abandoned
    round's work. **Recover to a branch before removing.**
  - `.worktrees/epic-ELR-1` — 4 untracked: a built `loopctl` binary, bench
    results, notes (binary is junk; keep the tree, it's active).
  - `/home/agent/ktools` — one untracked notes file (harmless, notes never
    commit per policy).
  - Everything else "dirty" is only `notes/conversations/*` files, which
    are working-tree by policy — not a deletion blocker.

## Options / next steps

1. **One-shot sweep (safe set).** Remove worktrees whose branch is merged
   into `origin/main` (`git worktree remove`, `--force` only for the
   notes-only-dirty ones), then `git branch -d` the merged branches.
   Recover `epic-ODO-1--task-2` to a `salvage/odo-task-2-<date>` branch
   first. Delete the 4 `/tmp` worktrees outright (tmp is wiped on reboot;
   they're registration cruft). Expected result: ~52 → ~7 worktrees,
   257 → ~11 branches.
2. **Standing rule — one location, job-scoped.** All job worktrees go to
   `.worktrees/<job-id>/` in the main repo (the epic worktrees already do).
   Write this in `CLAUDE.md` / `docs/local-brain.md` so every round
   inherits it.
3. **Tie cleanup to the job lifecycle.** In the PR done-gate (after
   `gh-pr-wait` exit 0 → merge), add: `git worktree remove .worktrees/<job-id>`
   + `git branch -d` once the branch is merged. The work is pushed, so
   the checkout stops earning its keep at merge.
4. **Weekly sweep job / script.** `scripts/worktree-sweep.sh` (or a
   parked `think` job): for each worktree, if its branch is an ancestor
   of `origin/main` and no ready/waiting/running job references it →
   remove; for branches, same test + "older than 14 days" → delete.
   Print a report instead of acting on anything dirty.
5. **Epic worktrees are the exception, not the leak.** `epics/<ID>` trees
   stay for the life of the epic; retire them when the epic closes (a
   one-liner in the epic-close path).

## Recommendation

Do **1 + 2 + 3 now** (a small job, not a think job): the one-shot sweep
removes the 96% that is dead, and the convention + done-gate hook stops
the pile regenerating — otherwise the sweep is a one-time band-aid.
Option 4 is a nice-to-have if the sweep shows the pile regrows in a
month; option 5 just needs the epic-close ritual to mention it.
Nothing here is urgent on disk (2.8 GB); the payoff is that
`git worktree list` becomes a signal again.
