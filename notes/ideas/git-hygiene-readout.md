# git-hygiene-readout — 316 worktrees, 403 branches: 200 branches deletable today, and the pile doubled since the last readout

Measured 2026-12-09 from git itself (no estimation). Companion to
`notes/ideas/worktree-hygiene.md` (2026-11-26 policy note); this is the
inventory + safe-delete list that note asked for.

## What the numbers say

**Worktrees: 316 registered, all 316 directories still on disk.**

| Location | Count | Notes |
|---|---|---|
| `.wt-*` inside the repo | 172 | 9.7 GB total; largest 74 MB (`.wt-elr-m9-2i`) |
| `~/wt-*` and other outside-repo strays | 80 | 4.1 GB total |
| `~/.local/share/jarvis/workspaces/task-*` | 37 | loopd/task-runner job worktrees |
| `.worktrees/epic-*` | 15 | the sanctioned epic trees |
| main checkout | 1 | |

`git worktree prune --dry-run` is empty — every registration points at a
live directory. **125 of 316 are detached HEAD**; all 125 HEADs are
reachable from some branch (zero orphaned commits — checked with
`git branch --contains` per worktree).

**Branches: 403 local, 300 merged into `origin/main`, 103 unmerged.**
182 remote branches exist on origin (187 tracked locally → **5 stale**:
`chat-1796861454-kafka-queue-swap`, `epic-ODO-1/task-32`,
`fix-agent-run-driver-extract`, `nightly-logs-ui`, `phase-chromecast-audio`).
Only **6 open PRs**, all on unmerged branches.

**Uncommitted work at risk: 65 worktrees are dirty** (`git status` sweep):
- 41 on a branch — 18 on **merged** branches (the tree edits exist nowhere
  else; if the branch work shipped via a PR, these edits were either
  duplicated into the PR or lost — either way the working tree is dead
  weight), 23 on **unmerged** branches (genuinely at-risk work: `elr-31-loop`,
  `elr-l3-1-moe-adapter`, `elr-m5-6q`, `elr-m9-2c/2g`, …).
- 24 detached (101 of the 125 detached are clean).
- The main checkout itself is dirty (notes + in-flight edits) — expected.

**Trajectory.** The 11-26 note counted 52 worktrees / 257 branches /
2.8 GB and recommended a one-shot sweep + location convention + a
merge-done-gate cleanup. None of that landed: in 13 days the pile went
52 → 316 worktrees (2.8 → ~14 GB) and 257 → 403 branches. The loop is
creating worktrees faster than anything removes them.

## Safe-delete list (what can go with zero data loss)

1. **200 merged local branches, none checked out in any worktree** →
   `git branch -d` (only `-d`, never `-D`): by definition their commits
   are on main. Zero risk, no worktree interaction.
2. **5 stale remote-tracking refs** → `git fetch --prune`. Zero risk.
3. **101 clean detached worktrees** → `git worktree remove` (all HEADs
   reachable from a branch, no uncommitted edits). Zero risk.
4. **18 dirty worktrees on merged branches** — review-then-remove: the
   tree edits are uncommitted, but the branch content is on main. A 30-second
   `git -C <wt> diff` per tree confirms nothing unique before removal.
5. **168 remote branches merged into main** — deletable on origin, but
   they're PR history; GitHub-side cleanup is optional and cosmetic.

**Do NOT touch (yet):** the 24 dirty detached worktrees and 23
dirty-on-unmerged-branch worktrees (real uncommitted work), the 15 epic
trees, the 37 task workspaces (loopd owns their lifecycle), and the 6
open-PR branch heads.

## Options

- **A — One-shot sweep, this week (recommended).** A scripted pass doing
  items 1–3 above automatically (all provably zero-loss), then a printed
  report of items 4–5 for human review. ~30 lines of bash, dry-run mode
  first. Expected result: 403 → ~203 local branches, 316 → ~214
  worktrees, several GB back. The script doubles as the recurrence check.
- **B — Sweep + done-gate (fixes the regrowth).** A alone is the band-aid
  the 11-26 note already warned about — the pile doubled *because* nothing
  deletes at merge. Pair A with: when a job's PR merges (`gh-pr-wait`
  exit 0), the finishing round runs `git worktree remove` +
  `git branch -d` for that job's tree, and loopd's task-runner removes
  `task-*` worktrees when a job reaches done/failed. This is the only
  option that stops the pile regenerating.
- **C — Convention only (weakest).** Codify `.worktrees/<job-id>` as the
  one location in CLAUDE.md/docs. Helps legibility, deletes nothing; the
  11-26 note already recommended it and it did not stick alone.
- **D — Triage the at-risk 47.** Read the diffs of the 24 dirty detached +
  23 dirty unmerged worktrees, salvage anything unique into a branch or a
  note, then delete the rest. Worth doing *after* A/B, and only for the
  ones whose jobs are done in the queue.

## Recommendation

**A + B as one small job, not a think job.** The sweep script (A) is
mechanical and provably safe for items 1–3; the done-gate lines (B) are a
few commands in the finish path and loopd's task teardown. Skip C as a
standalone (it failed once already) but let the sweep script's report
enforce the convention by refusing to create worktrees outside
`.worktrees/<job-id>`. Keep D queued behind whichever at-risk trees the
sweep report shows are still referenced by live jobs.

If Nathan wants the sweep now, the zero-risk core is three commands:

    git branch --merged origin/main | grep -v -E 'main|master' | ...   # minus checked-out
    git fetch --prune
    git worktree list | ... clean detached ... | xargs git worktree remove

— all recoverable (branches are merged; refs live in the reflog for 90 days).