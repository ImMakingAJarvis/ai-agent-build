---
id: jarvis-repo-refresh
name: Repo refresh timer
summary: Every 5 minutes, keeps each shared mainline mirror in /var/lib/jarvis/repos current.
group: agent
kind: timer
status: active
units: [jarvis-repo-refresh.service, jarvis-repo-refresh.timer]
binaries: [scripts/jarvis-repo-refresh, scripts/install_repo_refresh.sh]
docs: [docs/shared-mainline-workers.md]
depends_on:
  - to: jarvis-worktree
    why: "the service runs jarvis-worktree ensure per slug from the store config"
---

## Purpose

Keeps the shared mainline store current so every worker instance (J3–J5)
starts from a fresh mainline without fetching from scratch. A oneshot
service runs every 5 minutes; each run does `jarvis-worktree ensure <slug>`
for every slug in the store config. `ensure` is flock'd and idempotent, so
the timer and on-demand ensures from workers serialize per slug and never
collide. After the fetches the same run moves the deploy tree
(`DEPLOY_TREE`, default `/home/agent/deploy/ai-agent-build`) to the new
`origin/main` (detached checkout, BOX-11) so running services read config
only from there, and hands the old..new range to `jarvis-deploy-apply`
(BOX-16) when it is installed. Plan: `docs/shared-mainline-workers.md` §1
(job J2); the store itself is spec'd in `specs/jarvis-worktree.md` (J1).

**This timer is the deploy cadence and stays at 5 minutes** (Nathan,
2026-12-14): one run deploys everything merged since the last run, so a
burst of merges is built and restarted once. Five minutes is short
enough to wait for and long enough to batch several merges. Do not
disable it or stretch it.

**Current state (2026-12-14, imp-20261214-62b510; owner decision 2026-12-21):
this timer is the ONLY refresh path, and it STAYS at 5 minutes.** The
event-driven path (`github-bridge` → `repo-refresh-listener`, specs for both)
is installed, running and locally verified, but the GitHub webhook was never
registered on the repo (the app token gets 403 on the hooks API — a manual
step for a human with repo admin) and zero deliveries arrived across 6+
merged PRs (2026-12-15 → 12-20). **The owner decided on 2026-12-21 to DROP
the webhook leg — "we're not opening our system"** — so this timer is not a
safety net, it is the permanent path: keep `OnUnitActiveSec=5min`, do NOT
disable it, and do NOT stretch it. The earlier note here ("stretch to ~30
min once a real delivery is proven") is RETIRED — a delivery will never
arrive (the throwaway test merges of 2026-12-14/15, PRs #580 and #592,
confirmed the leg dead with the host side clean).

## Interfaces

- `jarvis-repo-refresh.timer` — `OnBootSec=2min`, `OnUnitActiveSec=5min`,
  `Persistent=true`, `AccuracySec=30s`; the only thing to enable.
- `jarvis-repo-refresh.service` — oneshot, `User=agent`, `HOME=/home/agent`,
  `TimeoutStartSec=10min`, runs `/usr/local/bin/jarvis-repo-refresh`.
- `/usr/local/bin/jarvis-repo-refresh` — reads the config, loops the slugs,
  prints `jarvis-repo-refresh: <slug> ok (origin/main <sha>)` per success and
  `... FAILED (exit n)` to stderr; then refreshes the deploy tree
  (`deploy tree <old> -> <new>`, or `already at <sha>`); exits non-zero if
  any slug failed or the deploy tree refresh failed (a failed run shows in
  the journal and `systemctl --failed`, the timer still fires next tick).
- `jarvis-deploy-apply` (BOX-16, `cmd/jarvis-deploy-apply`, spec'd in
  `specs/jarvis-deploy-apply.md`) — launched in a transient
  `systemd-run` unit when the deploy tree moved and the binary is on PATH;
  rebuilds and restarts what the merge touched. Its failure never fails the
  refresh run.

## Configuration

- `/var/lib/jarvis/repos/config` — slug → origin URL, one `slug url` per
  line (`#` comments, blanks skipped). Add a line and the next tick refreshes
  the new slug (the installer bootstraps its mirror on first run).
  Default slugs: `ai-agent-build`, `odo`, `reel`.
- `JARVIS_REPOS_ROOT` — overrides the store root for the refresh script
  (default `/var/lib/jarvis/repos`); passed to `jarvis-worktree --repos-root`.
- `DEPLOY_TREE` — the deploy tree the script moves to `origin/main` after
  the fetches (default `/home/agent/deploy/ai-agent-build`; BOX-11).
  `DEPLOY_SLUG` names its mirror in the store (default `ai-agent-build`).
- `JARVIS_DEPLOY_APPLY=0` — skip the `jarvis-deploy-apply` handoff after a
  deploy tree move (default: run it when the binary is on PATH).
- Fetch auth: the mirror remote is HTTPS; `git` picks up the agent user's
  credential helper (`ghapp-token`) when the repo needs it — both default
  slugs are readable anonymously today.

## Data

- Writes only inside the mirrors: `/var/lib/jarvis/repos/<slug>.git`
  (`refs/remotes/origin/*` move forward, `FETCH_HEAD` refreshes, objects
  appended). Nothing is checked out; worker branches under
  `refs/heads/jarvis/*` are untouched (the store is not `--mirror`, so
  `fetch --prune` only ever prunes `refs/remotes/origin/*`).
- Growth is incremental fetches only (~138 MiB base for ai-agent-build,
  odo similar); git's automatic gc reaps unreachable loose objects.

## Deploy

`scripts/install_repo_refresh.sh` from a checkout: builds and installs
`jarvis-worktree` (this checkout's `cmd/jarvis-worktree`), installs the
refresh script, installs both units, creates the store/trees dirs, adds the
default slug lines to the config idempotently, bootstraps/refreshes each
mirror, then `systemctl enable --now jarvis-repo-refresh.timer`. It ends by
printing the timer entry, per-mirror `du -sh` and `df -h /` (disk budget:
`docs/shared-mainline-workers.md` §5).

Undo: `sudo systemctl disable --now jarvis-repo-refresh.timer` (the store
and mirrors stay; workers can still `ensure` on demand).

## Verify live

    systemctl is-active jarvis-repo-refresh.timer        # active
    systemctl list-timers jarvis-repo-refresh.timer      # LEFT/next in ~5 min
    sudo systemctl start jarvis-repo-refresh.service     # on-demand run
    journalctl -u jarvis-repo-refresh.service -n 20      # one "ok" line per slug
    git -C /var/lib/jarvis/repos/ai-agent-build.git rev-parse origin/main
    git -C /var/lib/jarvis/repos/ai-agent-build.git ls-remote origin main  # same SHA
    stat -c %y /var/lib/jarvis/repos/ai-agent-build.git/FETCH_HEAD
    git -C /home/agent/deploy/ai-agent-build rev-parse HEAD               # deploy tree at the same SHA

Across two ticks (≥10 min) `FETCH_HEAD`'s mtime advances and `origin/main`
matches `git ls-remote origin main` on GitHub; the service exits 0.

## Failure modes

- **Fetch fails (network/auth)** — that slug logs `FAILED`, the service
  exits non-zero, other slugs still refresh; the timer retries next tick.
  Repeated failures show in `systemctl --failed` and the journal.
- **A worker holds the flock** (long on-demand ensure) — the timer's run
  waits for it (flock serializes); `TimeoutStartSec=10min` bounds the wait,
  and a killed service releases the flock (kernel).
- **Config missing/unreadable** — the script exits 0 with a warning (a
  fresh box with no store must not alarm); the installer creates the config.
- **Deploy tree missing** (`DEPLOY_TREE/.git` absent) — the deploy step
  logs `deploy tree ... missing`, the run exits non-zero; mirrors still
  refreshed. Create the tree (a detached clone of the store) or set
  `DEPLOY_TREE` to where services read config from.
- **Deploy-apply fails or is absent** — logged (`deploy-apply launch
  failed` / `deploy-apply failed`) but never fails the refresh run; the
  deploy tree still moved. Absent binary = handoff skipped silently.
- **Store grows unbounded** — mirrors only append fetched objects; git auto-gc
  runs on fetch. If `/` (97% used at deploy time) gets tight, the J6 sweeper
  reports tree/store usage; do not delete mirrors by hand — they are the
  shared mainline every worker cuts trees from.
- **Timer disabled accidentally** — mirrors go stale silently; workers'
  on-demand `ensure` still works (slower first tree, same result).