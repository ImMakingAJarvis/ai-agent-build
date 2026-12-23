# Shared mainline store + per-instance worktrees

Plan job: chat-1796933796-8d2b (Nathan, 2026-12-10). Goal: every worker
spins up with a **current mainline** of the repo it works on, in a
**non-destructive** copy, so **multiple instances of any worker** can run
at once — each with its own working tree — while **fetching repos from
scratch is minimized**: one current mainline per repo that all instances
pull from.

## Current state (evidence, 2026-12-10)

| Component | How it gets code today | Problem |
|---|---|---|
| loopd (ELR-103, `runtime/workspace`) | `git worktree add` per job from the LOOPD_REPO checkout, base `origin/main` (`config/runtime.yaml`); `install_loopd.sh` refreshes `origin/main` by hand before restarts | Closest to the goal already, but the mainline source is a **working checkout** (can be dirty / on a feature branch), refreshed only at install time, not kept current |
| task-runner (`internal/taskrunner`) | own copy of the worktree logic; trees under `<repo>/.worktrees/` **inside the live checkout** | Duplicated git code; trees pollute the shared checkout; mainline freshness = whatever the checkout last fetched |
| agent-run (claude rounds) | the round **runs in the live checkout** (`/home/agent/ai-agent-build`) | Destructive by default: uncommitted changes pile up on whatever branch the checkout sits on; ~60 ad-hoc `.wt-*` worktrees in the repo, ~30 `wt-*` dirs in `$HOME` — the symptom |
| review-worker | throwaway worktrees per process from `-repo` (default the checkout), temp base | Works, but per-process temp base = re-checkout every review; no shared store |
| capability workers (llm-small, bench, transcribe, image-*) | no repo code at all | n/a today; the container contract below is for any future code-bearing worker |

Disk reality: `/` is at **97% (34 GiB free)**. Every design decision here
is budgeted; no scheme that clones a full repo per instance.

## Design: one mirror per repo, one tree per instance

### 1. Shared object store — `/var/lib/jarvis/repos/<slug>.git`

A **bare mirror** per repo (`git clone --mirror <origin>` once, then
`git fetch --prune` forever). The store is the single current mainline
all workers pull from:

- Only `git fetch` ever writes to it (refs move forward; objects are
  appended). Nothing is ever checked out of it, nothing is committed to
  it — it cannot be made destructive by a worker.
- Worktrees/clones made from it share its objects: a new instance costs
  a checkout (seconds), **not** a network fetch.
- One refresher keeps it current: `jarvis-repo-refresh.timer` (systemd,
  every 5 min) runs `jarvis-worktree ensure <slug>` for each configured
  repo; `ensure` also runs on demand (idempotent) and serializes with
  `flock` so N workers never fetch the same store at once.

### 2. Per-instance trees — `jarvis-worktree` CLI

New CLI (and a `runtime/worktreestore` package that **reuses
`runtime/workspace`** — its per-job Create/branch-in-use/dangling-
registration logic is exactly right; this extends it, not replaces it):

```
jarvis-worktree ensure  <slug>                     # fetch the mirror (flock'd)
jarvis-worktree get     <slug> <instance-id> \
                        [--base origin/main] [--branch <name>]
                                                 # worktree at
                                                 # /var/lib/jarvis/trees/<slug>/<instance-id>
jarvis-worktree release <slug> <instance-id>      # worktree remove + prune
jarvis-worktree prune   <slug> [--older-than 48h] # sweep dead instances
```

- `<instance-id>` is anything unique per worker instance: job id,
  job-id+attempt, worker name+replica. Two instances of the same worker
  never share a tree (workspace manager already refuses a branch checked
  out twice).
- Non-destructive contract: the worker owns only its tree; the store is
  read-only to it; branches are **pushed to origin, never to the
  store**; `release` deletes just that tree.
- A tree carries the full repo (docs, scripts, `notes/`) at `origin/main`
  (+ the instance branch), so hooks and note-writing work unchanged
  inside it.

### 3. Container contract (any code-bearing worker)

A worker container that needs the repo gets:

```
-v /var/lib/jarvis/trees/<slug>/<instance>:/work:rw   # its own tree
-v /var/lib/jarvis/repos:/var/lib/jarvis/repos:ro     # store, for fetch/clone refs
```

If the container's git must write objects (it commits in its tree), the
tree's `.git` file points into the store — mount the store **rw for that
one path** or have the worker `git clone --reference <store> /work` into
an inside-container copy. Default: run git in the tree on the host side
or mount both; decide per worker at wiring time (task J4/J5).

### 4. Wiring per component (the scheduled jobs)

| Job | What changes |
|---|---|
| J1 | `runtime/worktreestore` + `jarvis-worktree` CLI: ensure/get/release/prune over the store; unit tests; `specs/jarvis-worktree.md` |
| J2 | deploy: bootstrap stores for `ai-agent-build` (+ `odo`; `reel` since 2026-12-22, when it moved to its own repo), install `jarvis-repo-refresh.timer`, spec it |
| J3 | loopd: `workspace.Manager.Repo` → the store (base stays `origin/main`); `install_loopd.sh` stops hand-refreshing the checkout |
| J4 | task-runner: delete its copied worktree logic, call the shared package (trees leave `<repo>/.worktrees`); review-worker: `-repo` default → store |
| J5 | agent-run: rounds start in a per-job tree (`get <slug> <job-id>`, kept across resume rounds, `release` on done/failed) — the biggest behaviour change; resume/continue and the notes Stop hook must be re-pointed into the tree; needs its own verification round |
| J6 | sweeper: `jarvis-worktree prune` timer + **report** (never auto-delete) the legacy `.wt-*` / `~/wt-*` mess for Nathan to clear by hand |

### 5. Disk budget & guards

- Store ≈ object size: ai-agent-build `.git` is 138 MiB; odo similar.
  One-time ~0.3 GiB, then incremental fetches only.
- Tree ≈ working copy (~0.1–0.3 GiB each incl. build output). Policy:
  trees released on job completion; `prune --older-than 48h` as the
  safety net; node-exporter disk alert on `/` already exists.
- Go build cache stays in the shared `~/.cache` (not per tree) so N
  trees don't multiply cache size.

### 6. Concurrency notes

- `git worktree add` from a bare mirror is safe with concurrent
  worktrees; the branch-in-use check in `runtime/workspace` already
  serializes the risky part.
- Fetches: one flock per store; refresher and on-demand `ensure` share
  it. A fetch during a worker's commit is harmless (different refs).
- `git worktree prune` on release avoids dangling registrations (the
  workspace manager already handles the dangling case).

## Acceptance for this plan job

- [x] Survey of every worker's code path today (table above, evidence
      from main @ 2a7d476).
- [x] Design that meets all four of Nathan's requirements: current
      mainline, non-destructive, multiple instances, minimal fetching.
- [x] Work scheduled as queue jobs J1–J6 with dependencies (see PR body).
- [ ] Implementation — deliberately **not** in this PR; J1–J6 carry it.

## Open questions for Nathan (non-blocking)

1. J5 changes where brain rounds run (live checkout → per-job tree).
   Scheduled last and gated on J1–J4 proving the store; say the word if
   you want agent-run left as-is for now.
2. Stores for repos beyond ai-agent-build + odo: the mechanism is
   slug-generic; add slugs to the refresher config as repos appear.