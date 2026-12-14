---
id: jarvis-impact
name: jarvis-impact (pre-PR impact check)
summary: CLI that lists, from a branch's diff, the specs, shared facts and grep hits a change may have left stale.
group: agent
kind: cli
status: active
binaries: [cmd/jarvis-impact, scripts/install_impact_cli.sh]
ports: ["— (CLI)"]
docs: []
depends_on: []
---

## Purpose

Changes kept landing in one place while other services repeating the same
fact went stale. `jarvis-impact [--base origin/main] [--repo DIR]` reads the
diff (merge-base with `--base` to the working tree) and prints a checklist:

1. specs claiming the changed files (by `binaries`, `units`, `docs`,
   `restart_on`, or the spec file itself);
2. facts in `config/facts.yaml` whose value changed, and every spec whose
   `assumes` lists them;
3. repo-wide `git grep` hits (max 50, `file:line`) for the old fact values
   and for removed string literals / Go declaration names of 6+ characters
   that no added line re-introduces. `notes/**` and `facts.yaml` are skipped.

It is a checklist, not a gate: it always exits 0 (the drift test in
`./specs` is the gate). Rule: run it before opening a PR; the PR body has an
`## Impact checked` section listing each hit as updated, or why not.

## Interfaces

- `jarvis-impact [--base REF] [--repo DIR]` — text on stdout.
- Reads `config/facts.yaml` (absent = no fact changes) and `specs/*.md`
  front matter from the working tree.

## Configuration

- No environment variables. `--base` defaults to `origin/main`.

## Data

- Nothing persistent; read-only on the repo.

## Deploy

    scripts/install_impact_cli.sh

Builds `cmd/jarvis-impact` and installs `/usr/local/bin/jarvis-impact`.

## Verify live

    jarvis-impact --base origin/main

Run in a branch worktree; it prints the three sections and exits 0.

## Failure modes

- No merge-base with `--base` (shallow clone, ref not fetched): prints the
  git error to stderr, still exits 0.
- Very large diffs cap at 200 needles and 50 hits; the output says
  "truncated".
