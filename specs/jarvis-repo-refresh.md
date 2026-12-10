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
collide. Plan: `docs/shared-mainline-workers.md` §1 (job J2); the store
itself is spec'd in `specs/jarvis-worktree.md` (J1).

## Interfaces

- `jarvis-repo-refresh.timer` — `OnBootSec=2min`, `OnUnitActiveSec=5min`,
  `Persistent=true`, `AccuracySec=30s`; the only thing to enable.
- `jarvis-repo-refresh.service` — oneshot, `User=agent`, `HOME=/home/agent`,
  `TimeoutStartSec=10min`, runs `/usr/local/bin/jarvis-repo-refresh`.
- `/usr/local/bin/jarvis-repo-refresh` — reads the config, loops the slugs,
  prints `jarvis-repo-refresh: <slug> ok (origin/main <sha>)` per success and
  `... FAILED (exit n)` to stderr; exits non-zero if any slug failed (a
  failed run shows in the journal and `systemctl --failed`, the timer still
  fires next tick).

## Configuration

- `/var/lib/jarvis/repos/config` — slug → origin URL, one `slug url` per
  line (`#` comments, blanks skipped). Add a line and the next tick refreshes
  the new slug (the installer bootstraps its mirror on first run).
  Default slugs: `ai-agent-build`, `odo`.
- `JARVIS_REPOS_ROOT` — overrides the store root for the refresh script
  (default `/var/lib/jarvis/repos`); passed to `jarvis-worktree --repos-root`.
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
- **Store grows unbounded** — mirrors only append fetched objects; git auto-gc
  runs on fetch. If `/` (97% used at deploy time) gets tight, the J6 sweeper
  reports tree/store usage; do not delete mirrors by hand — they are the
  shared mainline every worker cuts trees from.
- **Timer disabled accidentally** — mirrors go stale silently; workers'
  on-demand `ensure` still works (slower first tree, same result).