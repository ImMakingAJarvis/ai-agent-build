---
id: jarvis-worktree
name: Jarvis worktree store
summary: Shared mainline store — one bare mirror per repo plus a git worktree per worker instance.
group: agent
kind: cli
status: active
binaries: [cmd/jarvis-worktree]
docs: []
---

## Purpose

One up-to-date checkout source for every worker instance. `runtime/worktreestore`
keeps a bare mirror of each repo at `/var/lib/jarvis/repos/<slug>.git` and cuts
per-instance worktrees at `/var/lib/jarvis/trees/<slug>/<instance-id>` from it,
so parallel jobs (agent-run rounds, capability workers) never clone or fight
over one working copy. Non-destructive contract: the store is never checked
out, workers push their branches to origin (never to the store), and release
deletes just that instance's tree — the branch keeps its commits in the store.
Plan: `docs/shared-mainline-workers.md` (PR #347). The refresher timer and
install script are J2; the component wiring (agent-run, loopd, workers) is
J3–J5 and is deliberately absent here.

## Interfaces

CLI (`/usr/local/bin/jarvis-worktree`):

- `jarvis-worktree ensure <slug> [--origin URL]` — create the bare mirror
  (first use) or `git fetch --prune` it; serialized per slug by a flock at
  `<repos-root>/<slug>.lock`.
- `jarvis-worktree get <slug> <instance-id> [--base REF] [--branch NAME]` —
  add (or re-attach) the instance tree; prints its path. Default base
  `origin/main`, default branch `jarvis/<instance-id>`. Exit 0, path on
  stdout.
- `jarvis-worktree release <slug> <instance-id> [--force]` — remove the tree
  and prune; lenient when already gone; fails on a dirty tree unless `--force`.
- `jarvis-worktree prune <slug> [--older-than DUR]` — remove trees idle
  longer than DUR (default 48h), print removed paths.
- Global: `--repos-root DIR` (default `/var/lib/jarvis/repos`),
  `--trees-root DIR` (default `/var/lib/jarvis/trees`).

Go API: `worktreestore.Store{ReposRoot, TreesRoot}` with `Ensure`, `Get`,
`Release`, `ReleaseForce`, `DeleteBranch` (remove `refs/heads/<branch>`
from the store after a release; missing branch is a no-op),
`Prune`; `Get` reuses `runtime/workspace.Manager`
(idempotent create, branch-in-use via `workspace.ErrBranchInUse`, dangling
prune) and `runtime/lock` for the flock.

## Configuration

- `<repos-root>/config` — slug → origin URL mapping, one `slug url` per line,
  `#` comments and blanks skipped. Consulted by `ensure` when the mirror is
  missing and `--origin` was not given.
- No environment variables, no ports, no systemd/compose units in J1.
- Deploy tree (BOX-11): `/home/agent/deploy/ai-agent-build`, a detached
  checkout of origin/main that `jarvis-repo-refresh` moves after every
  fetch (`git fetch` from the bare mirror, `checkout --detach`; it never
  touches `/home/agent/ai-agent-build`). plane-bridge, task-runner and
  `jarvis-stack.service` read config only from it.

## Data

- `/var/lib/jarvis/repos/<slug>.git` — bare mirror. Refs:
  `refs/remotes/origin/*` (updated by ensure) and `refs/heads/jarvis/*`
  (worker branches, created by get, never rewritten by ensure). Admin dirs
  under `worktrees/`. ~138 MiB for ai-agent-build.
- `/var/lib/jarvis/trees/<slug>/<instance-id>` — the instance worktree
  (`.git` file pointing into the mirror). ~0.1–0.3 GiB each; build caches
  stay in the shared `~/.cache`, not in the tree.
- `/var/lib/jarvis/repos/<slug>.lock` — flock holder file (pid + timestamp).

## Deploy

No install script yet (J2 formalizes it). From a checkout of main:

    go build -o /usr/local/bin/jarvis-worktree ./cmd/jarvis-worktree
    sudo install -m 0755 -o root -g root /usr/local/bin/jarvis-worktree /usr/local/bin/jarvis-worktree

Host bootstrap (once, or J2's installer): `sudo mkdir -p /var/lib/jarvis/repos
/var/lib/jarvis/trees` and a `/var/lib/jarvis/repos/config` line per repo.
Confirm: `jarvis-worktree help` exits 0 and `jarvis-worktree ensure <slug>`
leaves `<repos-root>/<slug>.git/HEAD` present.

## Verify live

    jarvis-worktree ensure ai-agent-build          # mirror created/refreshed
    jarvis-worktree get ai-agent-build j1-test     # prints the tree path
    git -C /var/lib/jarvis/trees/ai-agent-build/j1-test rev-parse HEAD
    git -C /var/lib/jarvis/repos/ai-agent-build.git rev-parse origin/main   # equal
    git -C /var/lib/jarvis/repos/ai-agent-build.git rev-parse --is-bare-repository  # true
    jarvis-worktree release ai-agent-build j1-test
    jarvis-worktree prune ai-agent-build --older-than 48h   # prints nothing

The tree is gone after release, the mirror is still bare, and
`git -C <mirror> worktree list` shows no j1-test entry.

## Failure modes

- **`git clone --mirror` + `fetch --prune` deletes worker branches** — a
  mirror's refspec is `+refs/*:refs/*`, so prune removes local-only
  `refs/heads/jarvis/*` even while checked out in a worktree (verified
  empirically 2026-12-10; the unpushed commit became unreachable). That is
  why the store is `git init --bare` + `remote.origin.fetch
  +refs/heads/*:refs/remotes/origin/*` instead: prune only ever touches
  `refs/remotes/origin/*`. Do not "simplify" this back to `--mirror`.
- Dirty tree on `release` — git refuses; the error surfaces and the tree
  stays. Use `--force` knowingly (uncommitted work is lost; the branch and
  its commits survive).
- `ErrBranchInUse` on `get` — another instance holds the branch; give the
  instance its own branch (the default `jarvis/<instance-id>` avoids this).
- `ensure` waits on the flock while another process refreshes the same slug;
  flock is kernel-released if the holder dies, so the wait ends on ctx
  cancellation at worst.
- `prune` is destructive by design: a tree idle past `--older-than` loses
  uncommitted work (`worktree remove --force`). Fresh trees are never
  touched; activity = newest mtime over the tree and its git admin dir.
- `get` before `ensure` fails with a clear "run ensure first" error; a
  missing slug in `<repos-root>/config` fails `ensure` with the file path.