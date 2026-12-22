---
id: task-runner
name: Task runner (run_task loop)
summary: Executes Ready Plane cards from the location queues — worktree, loopd runtime task or capability call, acceptance check, merge, push, epic draft PR, board update.
group: board
kind: host-service
status: active
units: [task-runner.service]
binaries: [cmd/task-runner]
ports: ["— (no listener)"]
docs: [docs/plane-to-queue.md, docs/work-board/PLAN.md]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: rabbitmq
    why: "consumes jobs.gpu, jobs.cpu, jobs.igpu; submits cap.* for capability cards"
  - to: plane
    why: "card states and comments (bot)"
  - to: loopd
    why: "LLM cards run as loopd runtime tasks (POST /v1/tasks with the card's worktree as the workspace)"
  - to: github
    why: "pushes the epic branch; opens its draft PR and marks it ready (gh + ghapp-token)"
  - to: jarvis-worktree
    why: "epic/task trees are its worktrees: cut from the bare mirror in /var/lib/jarvis/repos, kept under /var/lib/jarvis/trees/<slug> (J4)"
  - to: postgres
    why: "persists card and task state to the shared Postgres DB"
---

## Purpose

Phase C of the work-board plan. Consumes the location queues and drives
each card to Done or Blocked: branch + worktree, a runtime task on loopd
with the card's model (`POST /v1/tasks` with the card's worktree as the
workspace, polled until done), the acceptance check, commit, `--no-ff`
merge into the epic branch, a NOTES.md line, a push of the epic branch,
board comments. After
the first pushed task it opens a draft PR `epics/<code>` → `main` (linked
on the epic); every later task is one more pushed commit on it, and when
the last task is Done the PR is marked ready for review. A failed push is
commented on the card. A card with `capability:` is
submitted to `cap.<capability>` instead of an LLM round. Cloud cards
(models with `location: cloud`) run as one-shot Claude Code sessions —
one `claude -p` per card in the task worktree (C3); without the cloud
lane the card stays in Ready. A deterministic cloud failure (API usage
limit reached, credentials rejected) classifies as
`CloudUnavailableError`: the card is Blocked on the first attempt
instead of burning the remaining attempts on the same error. While a game
runs it pauses `jobs.gpu`.

**Task titles**: the loopd task for a card is titled with the card's name,
not the prompt's shared opening line, so queued, review and fix jobs can be
told apart.

**Starved lane** (2026-12-21): the loopd harness also watches for a task
loopd never started — ready with no ops, no tokens and no round for
`StarveAfter` (default 10m, below the 45m round bound). That classifies
as `LoopdStarvedError`: the runner puts the card back in Ready and yields
(the entry settles skipped, the bridge's catch-up re-triggers), instead
of spending the remaining 45-minute attempts on a runtime that is not
scheduling and Blocking the card with a generic error.

**Fix-class gate** (Nathan's rule, 2026-12-20): a Plane run_task is
background class — before it starts a card, the handler asks
`taskrunner.ReadyLocalFixes` (the store's ready fix-class jobs the local
driver can run: ready, driver ""/local, deps done, not backed off except
a runtime-hold back-off — the same predicate as
`Store.LocalOutranksLoop`'s local branch). When any exist the job does
not start: the store entry settles `skipped` with a "deferred behind N
ready fix job(s)" summary (the yield/wait path a dependency wait uses),
a `job.run_task.progress` waiting event goes out, and the message is
acked. The card stays Ready, so the bridge's catch-up (≤5m) re-triggers
the job; it starts on the first re-trigger after the fix backlog clears.
A Plane job therefore never enters `running` behind a fix backlog and
cannot hold the running slot (the bridge never re-triggers a running
entry) while fix jobs wait — the 2026-12-17 BOX-19 shape. A job already
mid-harness is not interrupted (the lane principle: a card already
running is not interrupted); the local lane is independent, so agent-run
claims a fix job that becomes ready during the run in parallel. Chat
preemption is untouched (chat outranks everything).

## Interfaces

- Owns `plane-run_task-*` store entries: agent-run and loopd never claim them (BOX-14).

- Consumes `jobs.gpu`, `jobs.cpu`, `jobs.igpu`; emits `job.run_task.*`
  events.

## Configuration

- `EnvironmentFile: ~/.config/jarvis/agent.env` — `RABBITMQ_URL`, Plane
  bot credentials, `TASK_RUNNER_REPO` (the deploy tree
  `/home/agent/deploy/ai-agent-build`, BOX-11 — never the agent's working checkout: `gh` for the
  epic's draft PR and the models-file default — the card worktrees no
  longer live under it since J4), `TASK_RUNNER_MODELS_FILE` (set to the deploy tree's `config/models.yaml`), `TASK_RUNNER_SLUG` (store slug of the
  repo the cards drive; default `ai-agent-build`),
  `TASK_RUNNER_REPOS_ROOT` / `TASK_RUNNER_TREES_ROOT` (shared store
  roots; defaults `/var/lib/jarvis/repos` and `/var/lib/jarvis/trees`),
  `TASK_RUNNER_MODELS_FILE`, `JARVIS_DATA_DIR`, `STEAM_GAME_EXCLUDES`,
  `TASK_RUNNER_PRS` (`off`
  disables the epic PR; default on), `TASK_RUNNER_CLOUD` (`off` disables
  the cloud lane; default on), `TASK_RUNNER_CLAUDE_BIN` (default
  `claude`), `TASK_RUNNER_LOOPD` (loopd base URL for the LLM lane's
  runtime tasks; default `http://127.0.0.1:9110`) and
  `TASK_RUNNER_LOOPD_TOKEN` (bearer token file; default
  `/home/agent/.local/share/jarvis/secrets/loopd-token`).
- The cloud lane (one-shot Claude Code sessions for `location: cloud`
  cards) needs the claude binary on the `agent` user's PATH and
  `ANTHROPIC_API_KEY` set in agent.env; either missing disables the lane
  and cloud cards wait in Ready.
- Needs `gh` and `ghapp-token` on the PATH of the `agent` user.
- Runs on the host on purpose: it needs git and the Go toolchain.

## Data

- Epic and task trees under `/var/lib/jarvis/trees/<slug>/`
  (`epic-<CODE>`, `epic-<CODE>--task-<n>`), cut from the bare mirror in
  `/var/lib/jarvis/repos/<slug>.git` via `runtime/worktreestore` (J4):
  the epic tree persists across tasks (re-attached on each run), task
  trees are released and their branch deleted on success, and a blocked
  run leaves tree + branch for inspection. The per-epic flock lives at
  `<repos-root>/locks/<epicWtID>.lock` (not under the trees root —
  `worktreestore.Prune` sweeps that by age). Job store entries.

## Deploy

    go build -o /tmp/task-runner ./cmd/task-runner && sudo install -m 755 /tmp/task-runner /usr/local/bin/task-runner && sudo systemctl restart task-runner

## Verify live

    systemctl is-active task-runner
    journalctl -u task-runner -n 20 --no-pager

## Failure modes

- A loopd round that outlives its 45-minute bound (or a runner that stops
  mid-round) is cancelled in loopd (`POST /v1/tasks/{id}/cancel`), so it
  cannot keep editing the worktree under the retry.
- loopd stopped scheduling loop work entirely from 2026-12-17 12:38 UTC
  until the 2026-12-21 01:25 UTC restart (review jobs and every card
  task frozen at ready; the exact wedge was lost with the container's
  logs). Cards burned 3 × 45m per attempt cycle and Blocked with a
  generic error — ~16 cards over the window (error queue fingerprint
  120e4385, reported for MAC-2). The harness now yields a starved lane
  back to Ready after 10m (above), so a wedged loopd costs one wait per
  re-trigger, not three attempts plus a block. The queue page's
  "starts now" entries do not account for the LocalRunning /
  LocalOutranksLoop gates — loopd idles by design while local fix jobs
  wait for agent-run.
- Acceptance checks ran in `/` (no `cmd.Dir`), re-runs of Blocked cards
  died on `git worktree add` (both fixed 2026-11-08, EVB-3).
- Location workers died silently after a broker restart (fixed
  2026-11-06, PR #173).
- Until 2026-11-19 the runner never opened a PR (C3 was unbuilt) and a
  failed push was only logged, so finished epics sat on the box.
- The game detector matched the round's own prompt text and paused the GPU
  lane in a loop (2026-11-19, PR #268).
- A cloud card with the lane disabled (no claude binary or
  `ANTHROPIC_API_KEY`) waits in Ready indefinitely; the bridge's
  catch-up re-triggers it every pass, so it is visible, never lost.
- An account-level cloud lock (API usage limit, bad key) used to run
  all three attempts against the same deterministic error before
  Blocking (2026-12-15, error queue fingerprint 120e4385); the claude
  output is now classified in `ClaudeCLI.Run` and the runner Blocks on
  attempt 1 with the reason on the card. Recovery: the limit resets
  (the API prints the regain date), or the plan moves the card to a
  local executor; Blocked → Ready re-triggers either way.

- **Error queue (eq-3).** A card that moves to Blocked after its attempts (a run error, not a policy block) is reported to `internal/errq` (source `task-runner`, anchor entry, redacted tail) and its store job stays `waiting` on the fix instead of being settled Done. Resolve settles it Done; Sweep fails it after the fix deadline.
- **Fix backlog ignored (2026-12-17, BOX-19).** The location queues are
  claimed by RabbitMQ delivery, which knows nothing of the job store's
  band order: a background Plane job started the moment its schedule
  event was published, and the entry settled `running` — held for days
  while ~10 ready fix jobs (including the error-fix BOX-19 itself waited
  on) sat unclaimed, because the bridge never re-triggers a running
  entry. Fixed 2026-12-20 by the fix-class gate above (defer to `skipped`
  + bridge re-trigger instead of starting behind a fix backlog).
