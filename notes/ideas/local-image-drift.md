# local-image-drift — 8 of 13 code-baked local images are stale (chat, switchboard and the window controller miss fixes that landed after their build), and three production containers are owned by a merged worktree's compose project

Checked 2026-12-05 (docker image timestamps, `git log` vs origin/main, container
compose labels, live /map). Follow-up to notes/ideas/worker-image-drift.md
(2026-12-02, the 8 cap workers).

## The fleet splits three ways

1. **Code-baked Go images** (`docker/jarvis-go/Dockerfile`: `COPY . .`, then build
   one `BIN`): dashboard, chat, worker, kshadow, loopd, sched-tick, sched-audit,
   token-ledger, switchboard, wake-queue, resourced, kafka-exporter, jarvis-ha.
   Image = the repo tree at build time, so drift = origin/main commits since the
   build that touch the binary's sources.
2. **Runtime-shell images**: engine, engine-igpu, voice, memory, moshi. Code is a
   host-pinned deploy point bind-mounted in (`/opt/jarvis-engine` llama.cpp b11815,
   `/opt/jarvis-voice`, `/opt/jarvis-memory`). Image build date is irrelevant (only
   pip/apt deps matter); drift = deploy point vs its source commit, tracked by the
   `DEPLOYED_FROM` file.
3. **Upstream images** (rabbitmq, kafka, prometheus, grafana, redis, jellyfin,
   exporters): drift = version bumps, out of scope.

Caveat that shaped the whole measurement: drift must be measured against
**origin/main**, not the local HEAD — the main working tree sits on
`phase-reel-web` (HEAD 11-21), 14 days behind, dirty; all real work landed on
origin/main through worktrees.

## Drift table (code-baked; origin/main commits since build touching the binary's paths)

| image | built | behind | running |
|---|---|---|---|
| resourced (window ctrl) | 11-10 | **47** | yes |
| jarvis-ha | 10-27 | **42** | yes |
| wake-queue | 10-27 | **36** | **no (stopped)** |
| sched-audit | 11-10 | **27** | yes |
| dashboard | 11-22 | **27** (incl. 11 spec files) | yes |
| switchboard | 11-13 | **21** | yes |
| sched-tick | 11-10 | **14** | yes |
| chat | 11-19 | **11** | yes |
| worker | 11-30 | 7 | yes |
| kshadow | 11-28 | 1 | yes |
| kafka-exporter | 11-21 | 1 | yes |
| token-ledger | 11-07 | 1 (same day) | yes |
| loopd | 11-30 | n/a — branch service (epic-ELR-1, pre-merge) | yes |

## Where stale images change behaviour

1. **chat (11-19)**: missing the `!igpu` command (b7864b7, #275 "fix-chat-knows-igpu")
   — the daemon does not know the command the owner can type; plus the lanes work
   (775ac41, d8fb0de — cloud jobs beside local rounds). Owner-visible.
2. **switchboard (11-13)**: missing e6eb34b "time out every waiting job, not just
   listener-registered ones" — a waiting job with no listener never times out.
3. **Everything pre-11-30** (chat, switchboard, resourced, sched-tick/audit, worker,
   wake-queue, jarvis-ha, kshadow, dashboard) predates 04001c4 "queue: consumer
   re-subscribes after a broker connection drop" — an in-place RabbitMQ restart
   wedges these consumers until the container is recreated. The rabbitmq *container*
   was recreated 5 days ago, which masks the bug today; an in-place broker restart
   would expose it. The window controller (resourced, 47 behind) is the
   photo-window critical path.
4. **dashboard (11-22)**: embedded specs + /map are 13 days stale — verified live:
   `/map` on :8080 contains no kshadow/kafka/moshi; 11 spec files changed since the
   build; dashboard features through #314 (merged today) are absent.
5. **voice — drift the other way**: the deploy point is 0cf6e98 (12-03 "voice:
   MoshiBridge surfaces the inner monologue", **not on main**); the image was
   rebuilt to match on 12-03. `VOICE_CALL_ENGINE` defaults to "moshi" (unset in
   local.env) while the moshi container is **exited** — whether a voice call now
   fails or falls back is unverified (needs a live call).
6. **memory**: deploy point is byte-identical to origin/main — current (its
   DEPLOYED_FROM text is stale but harmless).
7. **engine / engine-igpu / moshi**: image age is irrelevant — the pinned binaries
   (llama.cpp b11815 and friends) are owned by the install scripts + specs, not repo
   commits.
8. **loopd**: branch service of the ELR epic (pre-merge). The image predates the
   branch's *own* 12-02 commit 65ac61c "loopd: recover only loop claims, never
   agent-run's host rounds" — on a loopd restart the old recover logic can touch
   agent-run's host rounds. The epic owns rebuilding it (its worktree branch is also
   23 commits behind origin/epics/ELR-1).

## The deploy source itself has drifted (the rule can't be written until this is fixed)

- Production containers are owned by **worktree** compose projects:
  `jarvis-dashboard`, `jarvis-rabbitmq`, `jarvis-kshadow` ←
  `/home/agent/worktrees/kafka-cutover` (branch fully merged, **remote branch
  gone**); `jarvis-loopd` ← `.worktrees/epic-ELR-1` (active, 23 behind remote).
- The project name is pinned (`-p ai-agent-build` in jarvis-stack.service, volume
  `ai-agent-build_rabbitmq_data`), so re-homing is a plain `docker compose up -d`
  from the canonical tree — verified safe: the rabbitmq config dirs in the main
  tree and the worktree are byte-identical.
- But the running rabbitmq **bind-mounts the worktree's `./rabbitmq` dir** — if a
  worktree-hygiene cleanup deletes the worktree, the broker's config dir vanishes
  from under a live container.
- And the canonical boot path (jarvis-stack.service) reads the **main tree's**
  compose — a tree on phase-reel-web with uncommitted changes, in which the
  kafka/kshadow/moshi service definitions exist only as *uncommitted* diffs. A
  reset/checkout of the main tree strips them from the boot compose.
- Net: no tree is simultaneously (a) origin/main, (b) clean, and (c) the canonical
  compose source. "Build from the main tree" — the only sensible anchor for a
  keep-on-the-tip rule — currently means "build from a dirty, 14-days-behind
  branch".

## Options

1. **Rebuild the stale behaviour-bearing images now** from a clean origin/main
   worktree: dashboard, chat, switchboard, resourced, sched-tick, sched-audit,
   worker, jarvis-ha (wake-queue is stopped — skip until it returns). Mechanical,
   same procedure as worker-image-drift option 1; clears the !igpu gap, the
   waiting-job timeout gap and the re-subscribe gap.
2. **Re-home the worktree-owned services to the canonical tree first**:
   `docker compose up -d` from the origin/main tree (safe per the checks above),
   then delete the merged kafka-cutover worktree (only after re-homing, so
   rabbitmq's bind mount does not dangle). Add to worktree hygiene: before deleting
   a worktree, check `docker inspect --format '{{index .Config.Labels
   "com.docker.compose.project.working_dir"}}'` for containers it owns.
3. **Stamp every code-baked image with its source** — generalize DEPLOYED_FROM to
   the Go images (Dockerfile `ARG GIT_SHA` → label; branch services record
   tree+commit). "Am I current?" becomes a one-liner.
4. **Drift line in every round**: jarvis-stack-status (or the 08:00 digest) reports
   per code-baked image "N origin/main commits behind on the binary's paths" —
   drift lands in the round prompt instead of a monthly audit.
5. **Write the rule**: extend Definition-of-done #5 — a commit touching a package a
   running image links requires rebuilding that image (or an explicit skip note in
   the PR), with a package→image map (internal/queue → 8 images;
   internal/dashboard + specs/ → dashboard; the deploy points → voice/memory). This
   is the missing "when" that the per-spec Deploy sections (the "how") never give.

## Recommendation

Do **2, then 1**, now: re-home first (one compose up; also defuses the worktree
rabbitmq bind-mount mine), then rebuild the eight stale images from the
now-canonical tree. Then land **3 + 4 + 5** as the durable rule — stamp, snapshot
drift line, DoD text — which is what "the rule that keeps the local images on the
tip" actually is. The voice/moshi forward-drift is a product question (Moshi mode
is pre-merge and the moshi container is exited) — surface it to the digest, do not
rebuild. loopd stays with the ELR epic.
