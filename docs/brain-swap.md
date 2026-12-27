# Brain swap — the photo-window runbook

How the Jarvis brain (Strata, `specs/engine.md`, `127.0.0.1:11434`) gets out of the
way of photo generation, and comes back picking up right where it left
off. Tooling: `scripts/jarvis-swap` (installed at `/usr/local/bin/
jarvis-swap`). A short version of the protocol lives in the agent's
CLAUDE.md ("Brain swap" section) so the brain always knows what to do
without re-planning. This doc is the why, the mechanics, and the failure
modes.

## Why this exists

The 4090 has 24.0 GB. The Strata brain holds ~23.1 GB of it (~0.9 GB free, 2026-12-21 with `VISION=gpu`; the text-only brain was ~22.6 GB / ~1.4 GB free). The art service
(Z-Image-Turbo, `127.0.0.1:8120`) and the t2i bench
(`127.0.0.1:8121`) refuse to generate until **12 GB is free**
(`min_free_mb: 12000`, `vram_wait_s: 90` on `/health`). So photo work can
only run while the brain is NOT loaded — and the brain can't just wait:
something has to stop it, watch the window, and start it back. `jarvis-
swap` is that something; the watchdog's maintenance mode is the failsafe.

## The pieces

- **Brain** = the docker compose container `jarvis-engine` (compose
  service `engine`), serving `127.0.0.1:11434` — the same container the
  watchdog restarts (`BRAIN_START_CMD`). It is the ONLY brain deployment:
  the old host `jarvis-engine` systemd unit was removed 2026-11-06 (PR
  #184), so every brain stop/start in scripts and runbooks goes through
  `docker stop|start jarvis-engine` — never `systemctl`.
- **iGPU helper** = Qwen3.5-4B on `127.0.0.1:11435` (compose service
  `engine-igpu`, container `jarvis-engine-igpu`) — its own container,
  its own port, `restart: unless-stopped`, and **swap windows never
  touch it** (only the brain container stops). Jobs with `driver: igpu`
  in their spec run on it — `scripts/agent-run` reads the driver from
  the job spec (64K context). Containers reach it by name
  (`http://jarvis-engine-igpu:11435`); chat falls back to it when the
  brain is down (`FALLBACK_ENGINE_URL`). The old host unit
  `jarvis-engine-igpu.service` is disabled and kept as the rollback
  path. **Photo jobs no longer run on it**: they run as code (the
  `jarvis-photo` executor, no model round at all), and their
  `driver: igpu` spec is vestigial band bookkeeping.
- **Window controller** = the `resourced` host systemd service (EVB-27,
  2026-11-11; `172.17.0.1:9104`, docs/services.md) — its 30s tick decides
  when a swap window is needed (plan §3.6: MAX_WINDOW 2h / MAX_BRAIN_WAIT
  20m / MIN_WINDOW 2m; photo jobs excluded from rule-3 counts) and
  opens/closes it via `jarvis-swap out --for` / `in`. It replaced the
  agent-run photo bracket. Window state: `jarvis-swap status`
  (`swap-window.json`, read by the dashboard). Inhibit: `touch
  /var/lib/jarvis/resourced.disabled`.
- **Photo executor** = `jarvis-photo make --job <id>` (`cmd/jarvis-photo`),
  run by the agentjob Runner for photo-tagged jobs (no model round). It
  publishes `image.generate` and waits for the worker; the window
  controller starts art and bench, so the executor never loads art while
  the brain holds the 4090. The worker generates (the PNG is saved to disk
  and in the gallery at the same time), the executor delivers to Discord,
  and queues the job's optional follow-up (`photos/<id>.followup`) as a
  new job with the image path.
- **Watchdog maintenance mode** = `jarvis-watchdog maintain <dur>
  [reason]` (45s|30m|2h|seconds). While unexpired, brain restarts are
  skipped; **at expiry the brain is re-armed even if the whole window
  failed**. That is the hard failsafe: the brain can never be stranded
  off.
- **`jarvis-jobs next` skips jobs whose engine is down**: a ready job
  whose driver's engine does not answer `/health` 200 is skipped (left
  ready) and the next is tried. During a window the worker therefore
  idles through local jobs and runs only igpu/sonnet/superagent ones —
  no doomed round, no autopause, no wasted window.

## The protocol

**The bracket is automatic** (the resourced window controller —
EVB-27, 2026-11-11; docs/agent-run.md "Photo window"): its 30s tick
decides when a swap window is needed and opens it for the whole ready
batch (`jarvis-jobs photo-ready` lists it), and closes it — brain back —
as soon as the batch drains. The agent-run photo bracket that did this
before EVB-27 was removed. Photo jobs get the tag from image-queue
ingestion, or by hand: `jarvis-jobs add ... -tags photo` (the jobs MCP's
`job_add` carries no `tags`/`prompt` field yet — see docs/jobs-mcp.md and
Nathan's rule that jobs are queued through the MCP, not by putting files in
the jobs directory). The brain's
part is now only:

1. If the round leaves a job parked on a result that arrives in the
   window, yield it: `jarvis-jobs yield <id> --wait-on <corr> --note
   "..."` — that writes the job's continuation
   (`jobs/<id>/continuation.md`, the durable per-job record;
   docs/event-driven.md).
2. `jarvis-swap handoff` — scaffolds `notes/brain-handoff.md`, which is a
   pointer for the CURRENT WINDOW ONLY: the jobs in the window (each one
   pointing at its continuation) and "First thing on return" (one or two
   lines; do NOT re-plan — the point is to resume, not restart thinking).
3. Make sure the photo work is queued (image-queue ingestion, or
   `jarvis-jobs add` with `-tags photo -prompt "..."` — the prompt is
   stored in the job's prompt sidecar that the executor reads). Queueing
   is the MCP's job in general (`job_add`, docs/jobs-mcp.md); the photo
   tag and prompt are the fields it does not carry yet, so this one stays
   on the CLI. Never create the job's directory by hand.
4. End the round. The window controller opens the window on its next tick (30s).

Then the window controller carries it (no brain required):

5. The window opens: `jarvis-swap out` suspends the loop's model
   FIRST (below), then opens the watchdog window, stops the brain
   container, waits for the VRAM to clear,
   `docker compose up -d art bench` (no-ops if already up), waits for
   the art model to load — `/health` counts as loaded only with
   `loaded:true` AND `status:"ok"` AND no non-empty `error` (the
   2026-12-10 incident reported success on a CUDA-OOM-dead pipeline);
   a pipeline that never comes up healthy aborts the OUT and notifies,
   it is never reported as a successful window — then flips the whole
   ready batch to `igpu`
   at priority 1000 (band bookkeeping — the driver label is vestigial
   for photo jobs, which run as code) and notifies Discord.
6. The photo jobs run one by one as code (the `jarvis-photo` executor —
   no model round, not even the iGPU helper) while the brain is off
   (expected — that is the whole point). A re-run of `out` re-flips the
   batch, so photo jobs that arrive mid-window are picked up too.
7. When the batch drains, the window controller runs `jarvis-swap in`: closes the
   window, stops art+bench, starts the brain container, waits up to 15 min
   for `/health`, runs the API check (a real completion must come back,
   not just a 200; it sends the Strata Bearer key from
   `/var/lib/jarvis/engine/strata-api-key` when that file exists — the
   old llama.cpp engine ignores it), resumes the loop's model (below),
   notifies Discord.
8. Next brain round: read `notes/brain-handoff.md`, and for each job in
   the window read its continuation (`jobs/<id>/continuation.md`) — the
   durable record; do "First thing on return", verify the photo results,
   then `mkdir -p notes/archive && mv notes/brain-handoff.md
   notes/archive/` (the continuations stay in the job store), and record
   `jarvis-notes`. Done.

### An igpu round leases the 4090 (non-photo GPU work)

A photo batch gets its window from the capability queue (the photo
executor publishes `image.generate`; the controller watches that depth).
Other 4090 work — benchmarks, model evals — has no capability queue, so
the window comes from the round itself: an **igpu-driver job** leases
the 4090 with `jarvis-swap out --wait`:

1. Run the job's preflight (checks that touch no GPU and no brain are
   safe any time; a MISS is a stop, not a thing to work around).
2. `jarvis-swap out --wait --maintain 2h --reason "<job-id>: <what>"`
   — polls until no local (brain) round is in flight (30 s poll, capped
   by `--wait-secs`, default 1800 s), then stops the brain. This is the
   sanctioned igpu caller of `out` (invariant 2 below); `--wait` never
   bypasses the round guard — it waits for the guard's quiet condition,
   so invariant 1 holds by construction. On timeout it aborts with exit
   1: requeue the job and it retries.
3. Run the GPU work. The brain is down; local jobs wait through the
   window as always (`jarvis-jobs next` skips them).
4. `jarvis-swap in` — brain back. Idempotent: if the controller or the
   watchdog deadline already closed the window, `in` on a closed window
   just confirms the brain is serving.
5. Verify with `jarvis-swap status`: brain healthy, no maintenance
   window.

The `--maintain` deadline is the failsafe: a round that dies mid-window
leaves the watchdog to re-arm the brain at expiry. The window controller
adopts a manual open only when a photo batch exists; with none, the
leasing round owns the close (step 4). Note the sidecar fix of
2026-12-21: before it, an igpu-specced job could be picked up by a local
sidecar and run on the brain — the lease above assumes the job's driver
is honoured (specs/agent-run.md, "Two local workers").

The canonical example is the Mistral 5 Nano bench
(`docs/benchmarks/mistral-5-nano-24gb-eval.md`): preflight →
`out --wait` → `scripts/bench-nano-4090.sh nano` → `in` → paste the
numbers.

### Manual bracket (fallback)

For a one-off window from a terminal, or when the window controller is
inhibited (`touch /var/lib/jarvis/resourced.disabled`), the manual
bracket still works: from a brain round, enqueue two
fix jobs, both `-driver igpu -priority 100` — **swap-out** (instructions:
"Brain swap OUT. Run exactly `jarvis-swap out --wait --jobs <photo ids>
--maintain 4h --reason manual bracket`. Then `jarvis-swap status`. If it
exited 0, finish the job (exit 0). If not, `jarvis-discord notify 'swap
OUT failed: <last line of ~/.local/state/jarvis/swap.log>'` and finish
with a failure. Do nothing else.") and **swap-in** (same but
`jarvis-swap in`, plus `-depends <every photo job id>`). A manual window
that has a photo batch is adopted by the window controller — the next
tick re-flips it and takes over the close — so a manual open is never a
dead end. A manual window with no photo jobs is left to the owner.

## Loop tasks: suspend and resume

The brain's own loop tasks (loopd, :9110 — docs/runtime/suspend.md)
are parked across the window, so the bracket carries them:

1. `jarvis-swap out` calls loopd's `POST /v1/models/brain/suspend`
   FIRST — the ready jobs park, the warm slots are snapshotted and
   erased, and a running tick is cut if it does not finish in the
   grace — and only then the window opens and the brain stops. A
   failed suspend (the 504: a tick would not stop) aborts before
   anything stops: the brain is left running, nothing is marked.
2. The window runs (steps 5–7 above) while the loop sits parked —
   ticks are held, operations keep running.
3. `jarvis-swap in` starts the container, waits for `/health` to
   answer 200, runs the API check (a real completion, not just a
   200), and only then `POST /v1/models/brain/resume` — the parked
   jobs go ready and their snapshots restore against a live engine.
   A resume that fails retries 3x, 5 s apart; a total failure leaves
   the window open for the next close (every step is idempotent).

- **Game path**: `out --game` suspends with grace 0 — the running
  tick is cut at once, so the VRAM goes to the game immediately.
- **min_residency**: after the brain comes back, resourced holds the
  next *capability* window for `MIN_RESIDENCY` (default 3m) so a
  stream of photo jobs cannot thrash the 4090 — the game and voice
  windows ignore it.
- The round guard still covers agent-job rounds until the agent-job
  queue moves onto loopd: `out` aborts while a local round is in
  flight, whatever loopd is doing.

## Failure modes — all bounded, none lose the brain

- **A photo job fails** (the worker notifies; `full_auto` stays on, and
  keepgoing off pauses only `auto_mode`): the batch drains, so the window
  controller closes it on the next tick —
  there is no swap-in job to strand. Fix or requeue the photo job; the
  next tick with a ready photo batch opens a fresh window. (Manual
  bracket: the swap-in job is stranded — `jarvis-jobs skip <swap-in
  id>`, then a fresh window.)
- **The photo run fails** (art service down or the model never loads
  within the executor's wait): the job fails → autopause/failnote, with
  `full_auto` left on → the batch drains and the deadline re-arms the brain.
  Same recovery as a failed photo job.
- **The iGPU helper dies mid-window** (manual bracket only: the
  swap-out/swap-in jobs are real igpu model rounds): the igpu round
  fails → autopause/failnote, with `full_auto` left on → the deadline
  re-arms the brain. Same recovery.
- **A local job is queued mid-window**: `jarvis-jobs next` skips it
  (brain down); it runs after the window. Nothing to do.
- **The window outlives the maintain deadline** (a manual `--maintain`
  shorter than the batch, or `jarvis-swap in` keeps failing past the
  default 4h): the watchdog re-arms the brain **on top of the still
  loaded photo services** — the brain load fights art for VRAM and the
  running photo jobs likely fail. That is the designed failsafe (the
  brain can never be stranded off) and it self-heals: the controller
  never re-opens an already-open window; it closes on max-window /
  drained / max-brain-wait, and `in` unloads the photo services and
  starts the brain cleanly. Leftover photo jobs wait for a later
  window. The automatic path cannot reach this: the controller closes
  at MAX_WINDOW (2h) before the default maintain (4h) expires. When
  opening a window by hand, do not set `--maintain` shorter than the
  work you expect it to carry. Manual bracket: art+bench are still
  loaded but gated (below 12 GB free), the flipped jobs are still igpu
  at priority 1000 — run a fresh window, or
  `jarvis-jobs requeue -driver local <id>` the remaining ones (the
  coding parts run on the brain; generation waits for the next window).
- **The brain is down with NO maintenance window**: that is the
  2026-11-04 failure mode, not a swap. `jarvis-swap out` refuses to
  touch it and leaves it to the watchdog.
- **"The journal has no entry for that restart" usually means the
  journal is in local time, not that the stop bypassed the window.**
  `swap.log` now stamps `date '+%Y-%m-%dT%H:%M:%S%z'` — host-local wall
  time with a numeric offset. Legacy lines have no offset; docker and the
  job store use RFC3339 UTC, while `resourced.log` carries an offset.
  Searching legacy
  `swap.log` lines for `17:30–19:30Z` around a `18:35:00Z` container start
  returns nothing and looks like an unattributed stop; the same restart is
  at `10:34:57` in the log and is attributed to a closed `image.generate`
  window (2026-12-21). Read `resourced.log` for the actor, or apply the
  legacy host-local assumption, before calling anything a bypass. The
  machine panel labels legacy parsed stamps "(host-local time, not UTC)"
  and localises zoned stamps from `data-at`; the writer-side fix is
  imp-20261212-7aa5cb.

## Invariants

- **Never stop the brain mid-round.** The window controller runs
  `jarvis-swap out` *between* rounds (resourced ticks between agent-run
  rounds, and `out` aborts if a round is running) and the manual
  swap-out job runs on the iGPU — so at the moment the brain stops, no
  brain round is in flight. `jarvis-swap out` enforces this
  mechanically: it aborts if a round other than its own is running, and
  a run with no round at all needs `--force`. Photo-tagged jobs are code
  executors, not brain rounds, so they are excluded from this guard even
  when their spec driver is local.
- **Never run `jarvis-swap out`/`in` from a local (brain) round** — that
  would stop the engine out from under the running session. Only from
  the window controller (between rounds), from an igpu round, or by hand
  from a terminal with `--force`.
- **Idempotent re-runs**: `out` on an already-open window re-flips the
  jobs and resets a fresh maintain; `in` with the brain already serving
  just closes the window.
- The maintain window is opened BEFORE the brain stops, and its expiry
  is the last-resort re-arm — the only reason a mid-swap death cannot
  strand the brain.
- **The brain is never stopped before suspend has returned 200 or
  loopd is confirmed unreachable** (a connection failure, a missing
  token file, or a 404 — no loop tasks to park): `out` suspends
  first and aborts on any other answer, so a tick is never cut by a
  dead engine.
- `jarvis-swap status` = one screen of everything (brain container, VRAM,
  art, bench, maintenance, handoff age, running jobs). Log:
  `~/.local/state/jarvis/swap.log`.
