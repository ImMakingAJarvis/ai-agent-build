---
id: jarvis-worktree
name: Jarvis worktree store
summary: Shared mainline store — one bare mirror per repo plus a git worktree per worker instance.
group: agent
kind: cli
status: active
binaries: [cmd/jarvis-worktree, scripts/jarvis-worktree-prune, scripts/legacy-worktree-report, scripts/install_worktree_prune.sh, scripts/test_worktree_prune.sh]
units: [jarvis-worktree-prune.service, jarvis-worktree-prune.timer]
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
install script are J2; agent-run and the other components wire the store in
J3–J5. Terminal agent-run rounds use `finish` to commit, push and ensure a PR
before release. J6 adds the weekly sweep
(`scripts/jarvis-worktree-prune` on `jarvis-worktree-prune.timer`) that
releases finished jobs' trees, and a read-only report of the legacy
pre-store worktrees.

## Interfaces

CLI (`/usr/local/bin/jarvis-worktree`):

- `jarvis-worktree ensure <slug> [--origin URL]` — create the bare mirror
  (first use) or `git fetch --prune` it; serialized per slug by a flock at
  `<repos-root>/<slug>.lock`. Pins `core.hooksPath scripts/git-hooks`
  idempotently (plan plg-17), so each worktree runs the repo's
  `scripts/git-hooks/pre-commit` (message-board claim check); a mirror
  whose `core.hooksPath` is already set to something else stops with
  `ErrHooksPathConflict` — record it on the Plane item, never overwrite.
- `jarvis-worktree get <slug> <instance-id> [--base REF] [--branch NAME]` —
  refresh the mirror's remote-tracking refs, then add (or re-attach) the
  instance tree; prints its path. Default base `origin/main`, default branch
  `jarvis/<instance-id>`. If `origin/<branch>` exists, the tree starts from
  that previous worker branch; a released local branch fast-forwards only
  when it is an ancestor of the remote ref. Diverged or local-only commits
  are re-attached, never reset. An explicit non-default `--base` remains
  authoritative. Exit 0, path on stdout.
- `jarvis-worktree stack <slug> <instance-id> <branch>...` — merge the
  `origin/<branch>` of unmerged PRs into the tree, in order. Only a clean
  tree with no work of its own changes; a conflicting merge is undone.
  Stdout is one `<state> <value>` line each: `head <commit>` (where the
  worker's own work starts), `included`, `conflict` or `skipped <branch>`.
  Run `get` first, it refreshes the remote refs.
- `jarvis-worktree finish <slug> <instance-id>` with `--no-release`,
  `--no-pr`, `--pr-base`, `--message`, `--title` and `--body` — commit
  remaining repository changes, push the current worker branch without
  `--force`, and find or create its open PR; print the PR URL. The default
  also releases the tree after successful publication; `--no-release` leaves
  it for agent-run's separate release step. A clean tree with no commits
  ahead of `origin/main`, or with only stacked commits, creates no PR.
- `jarvis-worktree release <slug> <instance-id> [--force]` — remove the tree
  and prune; lenient when already gone; fails on a dirty tree unless `--force`.
  Exit 3 (`ErrNotWorktree`) when the directory exists but is not a registered
  worktree of the mirror — a leftover the caller must not treat as removed;
  `--force` removes it knowingly.
- `jarvis-worktree prune <slug> [--older-than DUR]` — remove trees idle
  longer than DUR (default 48h), print removed paths.
- Global: `--repos-root DIR` (default `/var/lib/jarvis/repos`),
  `--trees-root DIR` (default `/var/lib/jarvis/trees`).

Weekly sweep (`/usr/local/bin/jarvis-worktree-prune`, unit
`jarvis-worktree-prune.service` on `jarvis-worktree-prune.timer`,
Sun 04:30, Persistent): releases a tree only when **all** gates pass —
the instance-id matches a job in `~/.local/share/jarvis/jobs/<id>/state.json`,
that job's status is `done` or `failed`, the tree (and its git admin dir)
is idle longer than `OLDER_THAN_H` (default 48h), and the tree is clean.
Everything else is kept, one log line per decision to the journal, plus a
`sweep done: released=… kept=… no-job-state=… dirty-kept=… not-worktree=…
errors=…` summary. A directory that exists but is not a registered git
worktree (release exit 3) is kept as `not-worktree` for manual review — it
does **not** count toward `errors` and the sweep still exits 0 (five such
leftovers on 2026-12-20 had left the unit in `failed` for days). Env
overrides: `REPOS_ROOT`, `TREES_ROOT`, `JOBS_DIR`,
`OLDER_THAN_H`, `DRY=1` (name what would go, delete nothing). Sandboxed
test: `bash scripts/test_worktree_prune.sh` (builds a throwaway store
under mktemp; never touches /var/lib/jarvis).

`scripts/legacy-worktree-report` (J6, read-only): inventories the
pre-store ad-hoc worktrees — `<repo>/.wt-*`, `~/.wt-*`, `~/wt-*`, and the
kanban `~/.local/share/jarvis/workspaces/task-*` — with branch, last
commit date, uncommitted-change count and size, plus the count of dangling
registrations on the checkout. Markdown on stdout; deletes nothing.

Go API: `worktreestore.Store{ReposRoot, TreesRoot, Publisher}` with `Ensure`,
`Get`, `Stack`, `Finish`, `Release`, `ReleaseForce`, `DeleteBranch` (remove
`refs/heads/<branch>` from the store after a release; missing branch is a
no-op), `Prune`; `Publisher` is an optional `PRPublisher` test/in-process
override (nil uses `GHPRPublisher`). `Finish` does not release the tree.
`Get` reuses `runtime/workspace.Manager`
(idempotent create, branch-in-use via `workspace.ErrBranchInUse`, dangling
prune) and `runtime/lock` for the flock.

## Configuration

- `<repos-root>/config` — slug → origin URL mapping, one `slug url` per line,
  `#` comments and blanks skipped. Consulted by `ensure` when the mirror is
  missing and `--origin` was not given.
- `finish` uses `ghapp-token` for the GitHub App token and `gh`; the token is
  supplied to `gh` through `GH_TOKEN`, with `GH_PROMPT_DISABLED=1`. No token
  value is stored in the spec or printed.
- No ports or systemd/compose units in J1.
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
- `/var/lib/jarvis/repos/<slug>.git/jarvis-stack/<instance-id>.json` — the
  commit `stack` left the tree at. It is in the mirror so it outlives a
  released tree, as the branch does.
- `/var/lib/jarvis/repos/<slug>.lock` — flock holder file (pid + timestamp).

## Deploy

Formalized by J2: `scripts/install_repo_refresh.sh` builds and installs this
binary, installs the refresh script + `jarvis-repo-refresh.{service,timer}`
units, creates `/var/lib/jarvis/{repos,trees}`, seeds the config and
bootstraps the mirrors, and enables the 5-minute timer (spec:
`specs/jarvis-repo-refresh.md`). Manual install from a checkout of main:

    go build -o /usr/local/bin/jarvis-worktree ./cmd/jarvis-worktree
    sudo install -m 0755 -o root -g root /usr/local/bin/jarvis-worktree /usr/local/bin/jarvis-worktree

Host bootstrap (once, or the installer): `sudo mkdir -p /var/lib/jarvis/repos
/var/lib/jarvis/trees` and a `/var/lib/jarvis/repos/config` line per repo.

Weekly sweep (J6): `bash scripts/install_worktree_prune.sh` — installs the
script and both units, `daemon-reload`, `enable --now` the timer. Undo:
`sudo systemctl disable --now jarvis-worktree-prune.timer`.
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

Sweep (J6):

    systemctl list-timers 'jarvis-worktree-prune*'      # next fire listed
    sudo systemctl start jarvis-worktree-prune.service
    journalctl -u jarvis-worktree-prune.service -n 10 --no-pager
    # one line per kept tree + "sweep done: released=… kept=… errors=0"
    DRY=1 /usr/local/bin/jarvis-worktree-prune          # names, deletes nothing
    bash scripts/test_worktree_prune.sh                 # sandboxed, 13 asserts

The legacy report regenerates with `bash scripts/legacy-worktree-report`
(read-only; the 2026-12-12 run is `docs/legacy-worktrees-2026-12-12.md`).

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
- Unregistered directory on `release` (exists, never registered as a
  worktree — stray clone, pruned registration whose dir was recreated) —
  `git worktree remove` fails exit 128 ("is not a working tree"); the store
  now returns `ErrNotWorktree` (CLI exit 3) instead of that opaque failure
  and never deletes the directory automatically. The weekly sweep counts it
  `not-worktree` and exits 0; a human reviews and removes it
  (`release --force` or by hand). Fixed 2026-12-22 after the 2026-12-20
  sweep left the unit in `failed` (errors=5, all exit 128).
- `finish` never commits `notes/**` or `job-notes.md`: they stay uncommitted,
  the rest is published and the tree is kept. A note moved out of `notes/` is
  refused. `finish` also refuses obvious secret filenames
  (including `.env`, `.env.*`, `.envrc`, keys and tokens): it returns an error
  and keeps the tree. Python caches (`__pycache__`, `.pytest_cache`, `*.pyc`)
  are not work: tracked ones are restored, ignored ones go with the tree. Any
  other ignored file (a local `.env`, a built binary) does not block
  publishing, but `finish` and agent-run then keep the tree instead of
  releasing it; `release` and the weekly sweep still remove it.
- Push/PR failure after a commit returns an error; the local commit and tree
  remain for retry. `finish` never force-pushes, and refuses a `main` or
  `master` worker branch.
- `ErrBranchInUse` on `get` — another instance holds the branch; give the
  instance its own branch (the default `jarvis/<instance-id>` avoids this).
- `ensure` waits on the flock while another process refreshes the same slug;
  flock is kernel-released if the holder dies, so the wait ends on ctx
  cancellation at worst.
- `prune` is destructive by design: a tree idle past `--older-than` loses
  uncommitted work (`worktree remove --force`). Fresh trees are never
  touched; activity = newest mtime over the tree and its git admin dir.
  It is **not** wired to any timer — the weekly sweep is the job-state-aware
  one (J6); raw `prune` stays a manual safety net.
- The sweep's dirty check runs `git --no-optional-locks status`: a plain
  `git status` may rewrite the index in the tree's admin dir, making an
  idle tree look active and shielding it from every later sweep (found in
  testing 2026-12-12). A finished job's DIRTY tree is never auto-released
  — logged, left for a human. Trees with no job state (loopd/task-runner)
  are kept: the sweep only knows agent-job trees.
- `get` before `ensure` fails with a clear "run ensure first" error; a
  missing slug in `<repos-root>/config` fails `ensure` with the file path.
- `ErrHooksPathConflict` from `ensure` — the mirror's `core.hooksPath` is
  set to something other than `scripts/git-hooks` (someone pinned hooks by
  hand). Ensure stops without fetching or overwriting; the conflict goes on
  the repo's Plane item for a human to resolve (plan plg-17: the card
  stops, it is not forced).