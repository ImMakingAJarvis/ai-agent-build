# improve-refill-20261214-8 — what I looked at and what I picked

Round 8 of the refill series on 2026-12-14. The live backlog already had 72
entries from refills 1-7, so the bar was "genuinely new subject", not "new
angle on an old one". I read every existing slug first and dropped ideas that
collided.

## What I inspected

- The live backlog (`~/.local/share/jarvis/improve/backlog.md`, 72 entries)
  and the proposal pile (now 74, all still `proposed`).
- The last 30 merged PRs (#433-#466) and the 37 open PRs.
- Live stack: dashboard routes, `/api/map`, RabbitMQ-adjacent services, the
  four review-worker containers, task-runner and agent-run journals.
- Disk and store sizes: `/` at 75%, `/mnt/ssd1t` at 79%, job store 19 GB,
  memory.db 849 MB, 37 job worktrees (2.1 GB).
- systemd timers (backup coverage, worktree prune), the secrets store, the
  kanban store, and the deploy tree's freshness.

## Ideas I considered and dropped

- **System map completeness** — `/map` looked empty in the HTML (0 `jarvis-`
  strings) which suggested services were missing. It is JS-rendered off
  `/api/map`: 73 nodes vs 75 specs (minus README and _template), sim-racetrack
  included. Honest no-op, nothing to file.
- **Review workers idle against a 37-PR pile** — real, but `open-pr-pile-triage`
  and `review-settle-audit` already own the triage and the settle paths. I kept
  only the narrow piece neither covers: nobody appears to *post* the request.
- **Deploy tree freshness** — checked, it is level with main (0 commits
  behind) and the containers were rebuilt at 03:24-03:26Z, after the last
  merge. `compose-image-freshness-audit` owns this; my entry is the *env* half
  (`docker restart` keeps the old env), which that entry does not cover.
- **Journal/log growth and disk pressure** — folded into the backup entry
  rather than a separate line; `job-store-retention` owns the 19 GB.
- **Voice/LiveKit** — five entries already exist plus four open PRs. Left
  alone deliberately; the pile is the problem there, not new targets.
- **Worktree pruning** — the earlier entry claims the prune timer is missing;
  `jarvis-worktree-prune.timer` does exist (last ran 2026-12-13 04:30). That
  entry is queued and will find this out itself; I did not duplicate it.

## What I picked, and why

Nine entries, chosen so each has evidence I actually measured this round:

| slug | the measurement behind it |
|---|---|
| state-backup-coverage | no backup timer, no backup script, 19 GB + 849 MB + 133 tasks + secrets |
| secrets-store-hygiene | 11 secrets incl. five plane-*-bot tokens and two Claude keys |
| compose-env-drift-check | 42 containers, env frozen at container-create time |
| improve-duplicate-targets | #478 and #496 add the same Grafana nav link |
| mobile-viewport-dashboard | the owner reads on a phone; no existing entry does |
| kanban-comments-roundtrip | 133 tasks, 0 comment files, API unexercised |
| planerun-dep-wait-stall | 504 picked up, 504 waiting, 0 completed in 24 h |
| deploy-build-abort-regression | #458 fixed abort 134 with no live check |
| review-request-automation-gap | review workers idle 10 h against 37 open PRs |

Three of these are about recently shipped work, per Nathan's standing ask:
`deploy-build-abort-regression` (#458, merged blind),
`kanban-comments-roundtrip` (the comment channel the multi-user/board work
documents but nothing has exercised), and `review-request-automation-gap`
(the reviewer flow EVB-36 shipped).

## One proposal instead of a backlog line

`imp-20261214-37cd16` — back up the agent's state. It is the one finding here
that is a decision (destination, whether secrets are in scope, retention)
rather than an inspection a round can settle alone, so it went to
`jarvis-improve add` as well as the backlog. I deliberately did **not** add
proposals for the other eight: the pile is already 74 deep with nothing
triaged, and an entry the top-up will actually run is worth more than a tenth
unreviewed proposal.

## For the next refill

The backlog is 81 entries and the top-up keeps two ready, so supply is fine
for a while. What is *not* fine is throughput out: 37 open PRs, 74 proposals,
all unreviewed. The next refill should probably spend its rounds on the
output side (what blocks a PR from being reviewed and merged) rather than on
more targets.