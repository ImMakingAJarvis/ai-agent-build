# Compose image freshness — the audit and what it found

`jarvis-image-freshness` (spec: [specs/jarvis-image-freshness.md](../specs/jarvis-image-freshness.md))
answers one question per built compose service: **is the image the container
runs newer than the code it is built from?**

    jarvis-image-freshness                 # every service with a build: block
    jarvis-image-freshness -stale-only    # only what needs a rebuild
    jarvis-image-freshness -json          # for a dashboard or a timer

It is read-only. It never builds, starts or restarts anything; the rebuild
command it prints is for a human or `jarvis-deploy-apply` to run.

## Why it exists

A `jarvis/*:local` image is only as new as the last `docker compose build`
for that service. `jarvis-deploy-apply` rebuilds what a merge touches, but a
merge it **failed** on, a service its planner never saw, or a build that
errored leaves the running container on an older image — and nothing on the
box says so. The 2026-12-14 audit found images from October still running
alongside December ones, with no signal that anything was wrong.

## The audit, run on 2026-12-14

`jarvis-image-freshness -tree /home/agent/deploy/ai-agent-build`, deploy tree
at `2cd2b7f` (the merge of PR #464, 2026-12-14T03:20Z). 33 services audited:
**4 STALE, 4 RUNTIME-ONLY, 2 NO-CONTAINER, the rest FRESH.**

| service | image built | source changed | verdict |
|---|---|---|---|
| engine-lan | 2026-12-12 03:10 | 2026-12-12 03:14 | STALE |
| kafka-exporter | 2026-12-12 03:14* | 2026-12-12 03:14 | STALE (deploy-apply asked for a manual restart, nobody did it) |
| nvidia-exporter | 2026-10-27 18:31 | 2026-10-27 18:33 | STALE |
| plane-sync | 2026-12-12 12:49 | 2026-12-13 18:59 | STALE |
| art, voice, engine-igpu, memory | — | — | RUNTIME-ONLY |
| voicechat, wake-queue | — | — | NO-CONTAINER (never started) |

\* same minute as its source commit, but the image predates it by seconds —
the margin is too thin to call fresh; `jarvis-deploy-apply` logged
`MANUAL kafka-exporter — internal/models changed (dependency)` and the
manual restart never happened.

Three of the four stale images are days-to-weeks behind and are services
deploy-apply deliberately leaves alone or that failed a rebuild:
`kafka-exporter` and `nvidia-exporter` are monitoring-side, `plane-sync`
rebuilds only when its own plan says so.

### What is *not* stale, and looks like it is

The 2026-12-14 audit brief said the dashboard image (2026-12-13 19:22)
predated the merges of #461/#463/#464. It does not: **19:22 -0800 is
03:22Z, two minutes after #464 merged at 03:20Z.** The last deploy run
(`journalctl -t jarvis-deploy-apply`, 2026-12-13 19:25) rebuilt and
restarted dashboard, chat, worker, switchboard, ha, engine-lan, kshadow,
sched-audit, sched-tick, token-ledger, cap-echo, image-gen-worker and
plane-bridge/resourced/task-runner. Those images are current.

Times in this repo are stored and printed in the box's local offset
(`docker images` shows `-0800`); compare them in one zone before calling
anything stale.

### The services whose image date means nothing

`memory`, `art`, `voice` and `engine-igpu` build a plain runtime — their
Dockerfiles copy no repo code, and the code arrives by bind mount
(`/opt/jarvis-memory`, `/opt/jarvis-art`, …). The audit marks these
`RUNTIME-ONLY` and names the mounted path. For those the question is not
"when was the image built" but "does the mounted code match main".

**It does not, for memory.** `/opt/jarvis-memory/memory_service.py` (on the
box since 2026-12-13 17:19) carries a `DEPLOYED_FROM` marker reading
`branch jarvis/mem-index-lock, PR mem-index-lock`, and PR #465 is still
**open**. The running vector service is on unmerged code; `main`'s
`scripts/memory_service.py` last changed 2026-11-12. That is deploy drift,
not image staleness, and it is invisible to both the image date and
deploy-apply.

## Why images go stale: the deploy path

`jarvis-repo-refresh` (every 5 min) moves the deploy tree, then runs
`jarvis-deploy-apply -old <sha> -new <sha>`. Two failure modes were live on
this box:

1. **`go` not on PATH** — a 2026-12-12 run died on
   `go list -m: exec: "go": executable file not found in $PATH`. (Fixed:
   `ensureGoOnPath` in `cmd/jarvis-deploy-apply/main.go`.)
2. **The deploying binary older than the specs it deploys** — two
   2026-12-13 runs (15:43, 15:51) aborted on
   `field assumes not found in type specs.Spec`: the running
   `jarvis-deploy-apply` predates the `assumes` front-matter field, so it
   cannot parse the tree's specs and refuses to plan at all. Nothing is
   rebuilt in that window.

The second is structural: deploy-apply parses the tree's specs with **its
own** compiled-in specs package, before it rebuilds anything, so a change to
the spec format can only be deployed by a binary that already knows it. The
gap is bounded — the failed range is kept in `pending_old` and the next run
plans from it (the 19:22 run logged `earlier deploy failed; planning from
c86fb68`) — but during the gap the box runs old images, and the only trace
is a failed `systemd-run` unit.

## What should trigger a rebuild (proposal)

Filed with `jarvis-improve add` for approval; none of it is implemented:

1. **A freshness sweep on a timer** — `jarvis-image-freshness -stale-only
   -json` hourly; Discord-notify when a Go service image is more than 24 h
   behind its source, naming the rebuild command. Today a stale image is
   silent forever.
2. **Report the catch-up** — when a deploy run plans from `pending_old`,
   the Discord note should say which merges it covered, so a multi-hour gap
   is visible instead of implicit.
3. **Bootstrapping fix for deploy-apply** — build and install
   `jarvis-deploy-apply` from the new tree *before* planning with it, or
   fall back to planning without the specs package when parsing fails, so a
   spec-format change cannot stall every deploy.
4. **A check for mounted code** — compare each bind-mounted service's code
   with `main` and flag a `DEPLOYED_FROM` marker that names an unmerged
   branch (memory, today).

## Verifying this doc

    jarvis-image-freshness -stale-only          # the table above, reproduced
    journalctl -t jarvis-deploy-apply -n 20     # the last deploy run
    cat /opt/jarvis-memory/DEPLOYED_FROM        # where the memory code came from