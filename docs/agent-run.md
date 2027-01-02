# agent-run (coding rounds)

`agent-run` is the Discord-checkpoint loop that runs Claude Code jobs. It is a systemd service, same shape as `jarvis-chat`.

Unit: `/etc/systemd/system/agent-run.service` (repo: `systemd/agent-run.service`). User `agent`. Starts on boot.

It shares the brain engine (llama.cpp, container `jarvis-engine`, port 11434) with `jarvis-chat`. That is expected.

The unit uses `Restart=on-failure`, so a crash or kill (non-zero exit) comes back after 10s; a Discord **Stop** (exit 0) stays stopped.

When the queue is empty, the think queue keeps the machine busy — docs/idle-work.md.

## Drivers (who runs a round)

Each round runs on one driver, picked in the checkpoint (or taken from
the job spec in full-auto). The three below are the common ones; `opus`
(the API `claude` binary pinned to Opus) and `superagent`
(docs/superagent.md) are also valid:

- **Local model** (default): `agent-local` on the 27B brain (port 11434).
- **Igpu model**: the same `agent-local` path pointed at the 4B helper
  on the Ryzen iGPU (port 11435) with a 64K context — no 4090, no API.
  Right choice for rounds that must free the GPU (MoE VRAM sweeps).
  `IGPU_MODEL` / `IGPU_URL` / `IGPU_CONTEXT_TOKENS` override the
  defaults. Details in docs/local-brain.md.
- **Sonnet**: the API `claude` binary, for rounds the local models are
  stuck on.

`jarvis-jobs run <id> -driver local|igpu|sonnet|opus|superagent` does the same from the
command line; the driver of the last round is recorded in
`~/.config/jarvis/driver` (a reboot mid-round resumes on the same
driver).

## `!igpu` jobs (jobs tagged `igpu-direct`)

DM `!igpu <task>` queues a job the owner has already assigned to the iGPU
worker: spec driver `igpu`, class `fix`, priority 1000, tag `igpu-direct`
(docs/discord.md, "`!igpu`"). It is the recovery path for a brain that is
down or held for a game, so the loop keeps out of its way:

- **`jarvis-jobs next` offers it whenever the iGPU engine answers
  `/health`** — the brain's health and the game-hold marker gate
  driver-local jobs only. At priority 1000 in the fix band it is ahead of
  everything except an older job at the same level.
- **Full auto** runs it on its spec driver, like any job.
- **Supervised**: a job tagged `igpu-direct` is dispatched on the iGPU
  model **without the "Who runs it?" question** (the owner chose the
  driver when they sent it), with a one-line notice. The question comes
  back after the round, as usual.
- **`!igpu …` typed while a checkpoint question is open** is a command,
  not an answer: the loop does *not* take the text as instructions for
  the job it was asking about (that would start that job on the local
  model — the one that is down). It waits a few seconds for
  `jarvis-chat` to store the job and reads the queue again; the `!igpu`
  job is then at the top and runs. If no job shows up (the chat daemon
  is down), the next question says so.
- It never interrupts a running round. A round that is stuck is cut with
  `!restart`, which re-queues its job; the `!igpu` job is then picked by
  the normal queue order (top of the fix band).

The loop change lives in `scripts/agent-run` (`is_igpu_direct_job`, and the
`!igpu` case of the checkpoint answer); `scripts/agent_run_test.go` runs the
real script against stub tools.

## Photo window (jobs tagged `photo`)

Photo jobs need the 4090 **without** the brain on it: the art/bench
services wait for ~12 GB of free VRAM before generating
(docs/brain-swap.md). **Since EVB-27 (2026-11-11) the swap window is
owned by the resourced window controller, not by this loop** — the
agent-run photo bracket was removed (docs/services.md, the `resourced`
row). resourced (host systemd service, `172.17.0.1:9104`) applies its
window policy on a 30s tick (MAX_WINDOW 2h / MAX_BRAIN_WAIT 20m /
MIN_WINDOW 2m; photo jobs excluded from rule-3 counts) and opens/closes
the window via `jarvis-swap out --for` / `in`; window state is
`swap-window.json` (the dashboard reads it) — `jarvis-swap status` for a
human view. What this loop still does:

- **`jarvis-jobs next` skips jobs whose engine is down** — during a
  window the brain container is stopped, so local jobs stay ready and
  run after the window; photo jobs are exempt (they run as code — the
  `jarvis-photo` executor, no model round, not even the iGPU helper).
- **`jarvis-jobs photo-ready`** lists the batch (ready + tagged, in run
  order; empty output = drained). The tag is set by image-queue
  ingestion or `jarvis-jobs add -tags photo` — the CLI, because the jobs
  MCP's `job_add` carries no `tags` field yet; every other job is queued
  and changed through it (`job_add`, `job_requeue`, …, docs/jobs-mcp.md).
- **`jarvis-swap out` / `in`** do the heavy lifting: `out` opens the
  watchdog maintenance window first (the brain re-arms at the
  deadline), stops the brain container, brings art+bench up, and flips
  the ready photo jobs to priority 1000 (the `igpu` driver label is
  vestigial for photo jobs); `in` closes the window, stops art+bench,
  reloads the brain and API-checks it. `out` is idempotent — a re-run
  re-flips the batch, so photo jobs that arrive mid-window are picked
  up too.
- **Only windows the controller opened get closed by the controller:**
  a successful `out` writes the marker `~/.config/jarvis/photo-window`,
  and the drain check requires it. A manual window (docs/brain-swap.md)
  for non-photo work — e.g. a VRAM sweep with no photo jobs — never
  gets a marker and is left to the owner. A manual window *with* a
  photo batch is adopted: the next tick re-flips it and writes the
  marker.
- **Failure handling:** the watchdog deadline re-arms the brain no
  matter what (the 2026-11-04 mode — brain down with no maintenance
  window — is the watchdog's, not a swap). `jarvis-swap` notifies
  Discord on both a successful out and in; swap.log is
  `~/.local/state/jarvis/swap.log`.

## Restart from chat (`!restart`)

DM `!restart` to the bot while a round is running: `jarvis-chat` writes
`~/.config/jarvis/restart-signal`, the running job's signal watcher
(`agentjob.Runner`, polled once a second) kills the round and puts the job
back to `ready`, and the agent-run loop starts the same job over in a fresh
conversation. The bot acks the command, and the next checkpoint names the
re-queued job.

- The signal file is consumed by the watcher, and agent-run clears a stale
  one before each round, so a `!restart` sent between rounds cannot kill the
  next round.
- A late signal (after the round already finished) is a no-op: `Store.Restart`
  only acts on `running` jobs, so a done job is never re-run.
- `!restart` while a checkpoint question is open does nothing (the bot skips
  DMs then) — use the checkpoint's **Skip**/**Stop** buttons instead.
  (`!igpu` is the one command that does work then — see above.)

`!restart` restarts the *conversation*, not the service. To restart the
agent-run **service** itself use the restart helper below.

## Stopping a running job (park)

The job log page's **Stop work** button (or `jarvis-jobs stop <id>`) writes
`~/.config/jarvis/stop-signal`; the running job's signal watcher kills the
round and parks the job. A parked job is out of the active queue — `Next()`
never returns it — so the loop skips to the next work: in full auto the
next ready job starts immediately, in supervised mode the next checkpoint
asks about it. Re-queue a parked job with the `job_release` / `job_requeue`
MCP tool (Nathan's rule: jobs are changed through the jobs MCP, not by
touching the store — docs/jobs-mcp.md); `jarvis-jobs requeue <id>` is the
box-local equivalent the runner and Nathan on the shell use.

- Like `!restart`, the signal file is consumed by the watcher and a stale
  one is cleared before each round, so a stop sent between rounds cannot
  park the next job. A late stop is a no-op: `Store.Stop` only acts on
  `running` jobs.
- The runner polls the signal files under `$JARVIS_CONF` (default
  `~/.config/jarvis` when the variable is unset — the same directory
  `jarvis-chat` and `jarvis-discord` use to write theirs).

## Restart the service (`agent-run-restart`)

`/usr/local/bin/agent-run-restart` (repo: `scripts/agent-run-restart`,
installed by `install_agent_run.sh`) restarts the service from any shell:

    agent-run-restart            defer until the current round ends; else restart now
    agent-run-restart --now      restart immediately (kills a running round)
    agent-run-restart --dry-run  print the decision, do nothing

- **Mid-round** it does not kill the round: it arms the transient oneshot
  unit `agent-run-restart-later`, which polls `~/.config/jarvis/current-job`
  and restarts the service as soon as the armed round ends (1h timeout,
  after which it aborts). If a *different* job owns the loop meanwhile it
  aborts instead of killing the new round.
- **Down or idle** it restarts immediately — a restart of a dead unit
  starts it, so this is also the "daemon is down" trigger (it clears a
  stale `current-job` left by a dead round first).
- It respects the inhibit rules: it does nothing while
  `/var/lib/jarvis/agent-run.disabled` exists or `resume-pending` is set.

Entry points: `jarvis-jobs restart [--now]` (the jarvis-jobs interface;
works from any shell even when no round process is alive) and DM
`!restart-service` / `!restart-service now` (jarvis-chat runs the same
helper and replies with its decision).

## Inhibit (keep it down)

1. Home script (preferred): `~/disable-agent-run` writes `/var/lib/jarvis/agent-run.disabled` and stops the unit. Undo: `~/enable-agent-run`.
2. File only: `touch /var/lib/jarvis/agent-run.disabled` then `sudo systemctl stop agent-run`. Undo: `rm` the file and `sudo systemctl start agent-run`.
3. systemd: `sudo systemctl disable --now agent-run`. Undo: `sudo systemctl enable --now agent-run`.

Install: `sudo bash scripts/install_agent_run.sh` from a checkout of this repo.

`agent-resume.service` still handles `agent-reboot` (marker `~/.config/jarvis/resume-pending`). This unit does not start while that marker exists.

## Per-job worktrees (shared mainline J5)

Every claude round runs in its own git worktree under
`/var/lib/jarvis/trees/ai-agent-build/<job-id>` (branch
`jarvis/<job-id>`, created from `origin/main` plus the open PRs of the jobs
it depends on (specs/jarvis-jobs.md, "Stacked trees") by the `jarvis-worktree`
CLI — docs/shared-mainline-workers.md). Concurrent rounds never share a
checkout; the live checkout `/home/agent/ai-agent-build` stays the notes
and reference copy.

- **Lifecycle.** The tree is created on the job's first round and kept
  across resume/continue rounds (same job id → same tree). It is released
  when the job finishes (Done or Failed): the round's notes are copied
  back into the live checkout first, the merged note files are then
  restored (tracked) or removed (untracked) inside the tree so a
  notes-only tree releases without `--force`, and the tree is removed
  (non-force — a tree with other uncommitted work stays for the pruner;
  the branch keeps its commits on origin either way). Waiting/
  Paused/Parked keep the tree, so a yield wakes back into the same
  checkout. A re-queue gets a fresh tree.
  `jarvis-worktree prune --older-than 48h` sweeps strays.
- **The round knows.** The prompt gets a `WORKTREE:` note before the job
  brief, `JARVIS_WORKTREE` is exported to the round process, and the
  resume session lookup happens inside the tree (claude slugifies the
  round's cwd). The bash resume path (`agent-run`'s reboot resume) does
  the same `jarvis-worktree get` + `cd` before re-running claude.
- **Notes.** `notes/**` written inside a tree is union-merged into the
  live checkout at release (the Stop-hook check, jarvis-notes and the
  vector-graph reindex all read the live checkout; jarvis-notes writes
  it directly). Notes are still never committed into a job PR.
- **Photo jobs never get a tree** — they run as code, not a claude round.
- **Kill switch and fallback.** `JARVIS_NO_TREES=1` in the agent-run
  drop-in disables trees for every round without a rebuild. A
  `jarvis-worktree` failure is logged, not fatal: the round runs in the
  inherited cwd (the pre-J5 behaviour).

## Job notes (`job-notes.md`)

Every round's closing instructions end with the job-notes spec
(`internal/runner.JobNotesSpec`, appended by `agentjob.Runner.Prompt`):
before finishing, the round writes a file named exactly `job-notes.md` in
its worktree root, of at most **40 lines**, covering: (1) decisions made
and why, (2) discoveries a future round needs, (3) gotchas, (4) what is
left. Code-level facts belong in code comments, and the change itself
belongs in the commit and the PR — not in the note.

- **Where it goes.** The runner stores the round's notes under the job in
  `job_files` (named `job-notes.md`), so the round that did the work leaves
  what a future round needs before its context dies. The dashboard job page
  shows the notes.
- **No notes written.** A round that wrote no `job-notes.md` gets a fallback:
  the runner logs `job notes missing` and stores the round's **final result
  text**, capped at 200 lines, under the same name.
- **Truncation, never rejection.** Notes longer than 40 lines (or fallback
  result text longer than 200 lines) are cut at the cap with a
  `…(truncated)` marker line appended. A long note never fails the round;
  the only error is a store write failure, which is logged and moved on from.

## Round transcripts (sidecar + `jobs.transcript_ref`)

The raw event stream no longer goes to stdout: the service logs carry only
the loop's own `==>` lines, not the round's full output. The raw bytes go to
a per-round **transcript sidecar** instead (`internal/runner/transcript.go`,
plan runner-transcript-ref):

- **Path.** The round's stream is written to
  `/var/lib/jarvis/transcripts/<job>-<round>.jsonl` and zstd-compressed to
  `<job>-<round>.jsonl.zst` at round end. The compressed path is recorded in
  `jobs.transcript_ref` (pg backend; stays NULL on the files backend or when
  the sidecar fails) and shown as a link on the dashboard job page.
- **Write-only.** Transcripts are never read back to run a job — they are
  for humans and post-mortems, not for resume. A transcript that cannot be
  written or compressed is logged and skipped; a job never fails because its
  transcript could not be stored.
- **Pruning.** `scripts/jarvis-transcript-prune` deletes `.jsonl` and
  `.jsonl.zst` files older than `TRANSCRIPT_KEEP_DAYS` (default **30**) from
  the directory (override with `JARVIS_TRANSCRIPT_DIR`), on the 03:30 nightly
  timer `jarvis-transcript-prune.timer` (`Persistent=true`). Install with
  `scripts/install_transcript_prune.sh` (same pattern as
  `install_worktree_prune.sh`; PR #629 shipped the script and units but no
  installer, so the timer sat uninstalled until 2026-12-15). The script takes
  `--dry-run` to log what it would delete without deleting.
