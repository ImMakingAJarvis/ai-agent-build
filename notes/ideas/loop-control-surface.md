# loop-control-surface — loopd is a real runtime deployed from the epic worktree, invisible to main and idle by design

## What is actually running

`jarvis-loopd` (:9110, up 5 days) is the **event-loop runtime daemon**
(`cmd/loopd` of epic ELR-1), not a skeleton. Container labels pin the
deploy: image `jarvis/loopd:local` built **2026-11-30 23:25 UTC** by
`docker compose` from `/home/agent/ai-agent-build/.worktrees/epic-ELR-1/`
(compose project `epic-elr-1`). The build matches the newest code on the
epic branch — last code commit `65ac61c` "loopd: recover only loop claims"
(author 11-30 14:53, ~30 min before the build); all ~109 commits since are
docs (card splits). So the image is current with the branch's code; nothing
loopd-side is undeployed.

It is **not on origin/main**: no compose service, no `specs/loopd.md`, no
`cmd/loopd`. Consequences: main's `go test ./specs` gate doesn't know it
exists, and the System map (drawn from main's specs in the dashboard
binary) doesn't show it. `jarvis-stack-status` lists it as a bare container.
It also sits on its own project network (`epic-elr-1_default`), so it
can't name-resolve main-stack services and the main dashboard can't reach
`loopd:9110` — only the host can, via `127.0.0.1:9110`.

What it serves (probed 2026-12-05): `/healthz` and `/metrics` (Prometheus,
open); the bearer-token `/v1/` runtime API — `state`, `tasks`, `queue`,
`chat`, approvals, `drain` (200 with the token from
`~/.local/share/jarvis/secrets/loopd-token`); and the `/ui/` web shell
(loopback-only; host curl 403 is the known bridge-IP proxy behaviour,
in-container it is 200).

**Is it ticking jobs? No.** `loopd_tick_seconds_count=0`,
`running_ops=0`, `draining=false`, over 5 days. It reads the *same*
agentjob store agent-run uses — its `/v1/state` mirrors the snapshot's
queue counts exactly (ready 6 / running 1 / waiting 3 / parked 87 / failed
67 / done 744) — but it only claims `driver: loop` jobs
(`Store.NextLoop`), and there are zero: every live job is `driver=local`
or `sonnet`. It is a warm, idle sibling: API + UI + approver up, scheduler
waiting for the first loop job.

The task's "skeleton behind the loop profile" is stale: that was
M1.1a/M1.1b. Since ELR-100 (M4.1h) loopd is a normal compose service (no
profile) and the worktree spec says `status: active`.

History that matters: the 11-29 build ran `Store.Recover` over the whole
store from inside its container and reset *running agent-run host rounds*
to ready (host PIDs invisible in-container), causing ~65 re-run rounds
(ELR-135). Fixed in `65ac61c` (`RecoverLoopClaims`, PR #309) — the fix the
deployed image contains. Bonus find: the main dashboard itself is deployed
from yet another worktree (`/home/agent/worktrees/kafka-cutover`); the
running stack is a patchwork of project networks (ai-agent-build_default,
epic-elr-1_default, wt-elr-140_default, wt-kafka0_default,
wt-rac-camera_default). loopd is an instance of that pattern, not an
anomaly.

## Who owns what today

- **agent-run** (systemd, main-tree checkout, `/usr/local/bin/agent-run`):
  the only active scheduler. Serial loop `jarvis-jobs next` → one Claude
  Code round per job (drivers local/igpu/sonnet/photo/superagent), one
  global NoBrakes marker. Audit 11-25→30 (docs/agent-lanes.md): 157 local
  rounds / 79.4 h, 208 sonnet rounds / 9.3 h, **zero overlap** — by design.
- **agent-cloud** (systemd, dormant): the sonnet/opus lane behind
  `AGENT_LANES=split` — not set in `agent.env`, so the split is off and
  cloud rounds serialize behind local ones in agent-run.
- **loopd**: the `driver: loop` lane — empty. It does participate in the
  GPU-slot protocol even while idle (ELR-116/117/118: loopd holds while it
  has unfinished work; `jarvis-jobs next` skips local jobs during a hold;
  loopd's Step idles while a live local job holds slot 0).

## The architecture that should exist when ELR lands

Per `docs/runtime/tasks.json`, loopd grows lanes, it does not absorb the
round loop: chat (M5.5, incl. Discord bot + voice), suspend/swap
integration (M6.2–6.3, `jarvis-swap` will call loopd suspend/resume),
capabilities (M6.4), devices (M6.5), subtasks (M8.1), **task-runner cards
run as runtime tasks, Aider removed (M9.3)**, router (M9.4), full web UI
(M9.6), plan→tasks chat (M9.7). The Claude Code round loop stays separate:
M4.5 explicitly keeps loopd and Claude Code rounds off slot 0 from each
other, and loopd only runs `driver: loop` jobs. So the end state is
**three schedulers with disjoint driver sets sharing one store** —
"one control surface" should mean one API/UI/status/spec surface, not one
merged loop.

## Options

1. **Let the epic PR carry service + spec to main (recommended).** The
   compose entry and `specs/loopd.md` already live on the epic branch, so
   they land atomically with the code on merge; the container then moves
   from project `epic-elr-1` into the main project with
   `docker compose up -d loopd`. In the meantime, document the gap: one
   line in `notes/agent/system.md` (what loopd is, that it is idle by
   design, and that deploying it =
   `cd .worktrees/epic-ELR-1 && docker compose up -d --build loopd`) and a
   "neighbors" line in `docs/agent-run.md`.
2. **Promote `specs/loopd.md` to main now.** The spec tests do not fail on
   a spec whose `compose:` entry is absent from main's compose (checked
   `specs/specs_test.go` — the check is one-directional), so this would
   get the gate and the map to know about loopd pre-merge. But the map's
   health probe can't resolve `loopd:9110` across project networks, and a
   main spec naming a compose service main doesn't run stretches the
   "facts only" rule. Only worth it if the map gap hurts before the epic
   merges.
3. **Stop the container until the first loop job** (the ELR pilot/gate
   work). Removes the idle-but-mysterious entry from stack status;
   restart is one compose command. Costs the `/ui/` shell and the live
   approver meanwhile. Optional, only if the idle container is noise.
4. **Defer the merge decision to M9.3/M9.4.** Once task-runner cards run
   as runtime tasks, re-examine whether the round loop should become a
   loopd lane (agent-run a thin wrapper) or stay a separate scheduler.
   That is an ELR-round decision, not a main-branch one.

## Recommendation

Option 1 now: keep the running container (it is current, healthy, and
harmless — the dangerous behaviour, whole-store Recover, is fixed in the
deployed image), document it in the system notes and `docs/agent-run.md`,
and let the epic merge do the "one spec on main" step for real. Option 3 is
a cheap cleanup if the owner prefers a quieter stack status. No code, no
PR, no queued follow-up from this round.
