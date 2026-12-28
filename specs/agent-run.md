---
id: agent-run
name: Agent loop (agent-run)
summary: The host loop that runs one queued job per round as a Claude Code session on the chosen driver.
group: agent
kind: host-service
status: active
units: [agent-run.service, jarvis-transcript-prune.service, jarvis-transcript-prune.timer]
restart: manual
binaries: [scripts/agent-run, scripts/agent-local, scripts/agent-resume, scripts/agent-reboot, scripts/agent-run-restart, scripts/install_agent_run.sh, scripts/notes-stop-hook.sh, scripts/owner-message-hook.sh, scripts/brain-guard-hook.sh, scripts/context-guard-hook.sh, scripts/gh-pr-wait, scripts/jarvis-stack-status, scripts/jarvis-transcript-prune, scripts/install_transcript_prune.sh, scripts/install_claude_md.sh]
ports: ["— (no listener)"]
docs: [docs/agent-run.md, docs/agent-claude.md, docs/context-window.md, docs/nobrakes/safety.md]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: jarvis-jobs
    why: "jarvis-jobs next/run/finish — the job store is its queue"
  - to: engine
    why: "local driver rounds run on the brain (ANTHROPIC_BASE_URL)"
  - to: engine-igpu
    why: "igpu driver rounds"
  - to: anthropic-api
    why: "sonnet and opus driver rounds"
  - to: discord
    why: "checkpoint questions and notifications (jarvis-discord)"
  - to: github
    why: "branches and PRs (ghapp-token, gh)"
  - to: redis
    why: "NoBrakes flags, live job stream, !fixnow resume context"
  - to: rabbitmq
    why: "mailbox peek, board brief, capability catalog, events"
  - to: postgres
    why: "reads job state from the Postgres agentjob store (pgq-2)"
---

## Purpose

"The agent". A bash loop (`/usr/local/bin/agent-run`, user `agent`) that
pulls the next job, asks Nathan on Discord who runs it (or, in full-auto,
uses the job spec's driver), and runs one Claude Code round through
`jarvis-jobs run`. Each round prompt = the stage-3 brief for the driver +
MACHINE SNAPSHOT + CAPABILITIES + MAILBOX + BOARD + the job (plus
CONTINUATION or RESUME blocks when the job was parked or preempted).
Slot 0 is shared with the loop runtime until M5 (card ELR-118, M4.5c):
while a local job this loop started is claimed or running with a live
PID (files mode; in the db modes with a live lease — `lease_until > now()`,
card pgq-14), loopd's scheduler idles over it — it claims nothing and
starts no tick (`Store.LocalRunning` gates `Step`) — and the runtime hold
marker (`specs/loopd.md`) is what marks the runtime's own unfinished work
on the other side of the same slot. A dead-PID local job does not hold
the slot, so a crashed round releases it (in db mode, an expired lease
reaps the job to ready the same way). Failure mode from this side: a
local job stuck running with a live PID (or live lease) starves the loop
runtime — loopd idles over it rather than taking the engine away. The
starvation failover (`loop_claim_starve_after` in the loopd config,
default 15m) bounds the wait: a loop job ready, unclaimed, past that
threshold is claimed or ticked anyway (`Store.LoopStarved` lifts both
of loopd's Step gates), so a continuously busy local queue no longer
starves the runtime — the two share the engine's parallel slots instead.
A genuinely stuck local job still holds slot 0 for the first 15m; finish
or kill it if runtime work must resume sooner.

## Two local workers (card lw-4)

The loop runs up to `local_workers` local rounds at once (setting
`local_workers`, default 1, clamped 1..build slots — read on every
dispatch, so a change applies immediately; lowering it never stops a
running round, it only means no new round starts until the count is
under the cap). With the setting above 1 the loop starts sidecar
subshells (one per extra worker); each polls
`jarvis-jobs next -wait -lane local` and runs
`jarvis-jobs run <id> -lane local -worker <n>`, so its lane signals land
in `$JARVIS_CONF/lanes/local-<n>` and the dashboard's Stop button
targets that one round. A sidecar honours the spec driver like the main
loop: it resolves the driver with `jarvis-jobs driver <id>` (the same
closed-set resolver) and passes `-driver/-driver-spec/-driver-reason`;
a photo-tagged job is left ready (the main loop dispatches it as code),
and a job whose driver will not resolve is left ready too — never
guessed. Before 2026-12-21 the sidecar passed no `-driver`, so its
implicit `local` ran igpu-specced jobs on the brain (two Mistral Nano
bench jobs landed local through `-side0` rounds). Every local round takes a build-slot lease from
`resourced` before it starts (device `brain-slot`; the ledger's pool is
the runtime.yaml slots minus the chat slot) and releases it when the
round ends — done, failed, killed, or owner death (the dispatcher
reclaims a lease whose owner is gone). That request carries `kind:
"job"` and `link: "/jobs/<id>/log"` (card holder-job-client) so
resourced's ledger points back at the round's log. Strata has no
per-request slot
pin, so the lease caps concurrency rather than pinning a slot; jobs
tagged `needs-brain` still take the whole brain via the `brain-hold`
marker and wait for the others to drain.

## Interfaces

- Empty queue, supervised: "No ready jobs in the queue" is asked once
  with a time limit (`IDLE_ASK_TIMEOUT`, default 10m;
  `jarvis-discord ask` exits 3 on timeout). Unanswered, the loop
  idle-polls the queue every 60s without asking again, and asks
  "Who runs it?" as soon as a job is ready. It never blocks forever on
  the idle question (2026-12-14: the lane sat 4h+ on it while jobs
  were ready).
- With `AGENT_LANES=split` it takes only local-lane jobs
  (`jarvis-jobs next -lane local`); `agent-cloud` runs sonnet/opus jobs
  beside it (docs/agent-lanes.md). Unset: it takes every job, as before.
- **Full auto is only off when it says off** (owner, 2026-12-20). The loop
  reads the switch once per iteration through `full_auto_mode`
  (`scripts/agent-run`), which prints `on` for anything that is not an
  explicit `off`: `jarvis-jobs fullauto` answering `unknown` (an unreachable
  or corrupt flag store), a non-zero exit, no output, or the CLI missing all
  mean **keep running the queue**. The supervised branch — which blocks on
  the Discord "Who runs it?" question — is reached only when the store says
  `off` in words. `jarvis-jobs fullauto` reports an unreadable store as
  `unknown` (`cmdFlag`'s `unreadable` argument, `nobrakes.Store.
  GetFullAutoStrict`); `automode` and `keepgoing` keep answering `off`,
  where off is the conservative answer.
- **A failed round never becomes a question.** A full-auto round that fails
  leaves `full_auto` on. With keep-going on, `jarvis-jobs failnote` DMs the
  owner without writing either flag; otherwise `jarvis-jobs autopause`
  pauses only `auto_mode` and leaves `full_auto` unchanged. The default
  autopause path backs off 300 s and continues with the next ready job;
  keep-going continues immediately without a flag write. Both the main and
  reboot-resume paths preserve full auto. A failure never enters the
  supervised "Who runs it?" branch; only an explicit `!fullauto off` does
  that.
- **Doorbell dispatch (card agent-run-doorbells).** In full auto the
  loop blocks on `jarvis-jobs next -wait` instead of polling: it drains
  the ready set, then parks on the lane's doorbell queues
  (`dispatch.<pool>.<affinity>` — table in specs/jarvis-jobs.md) and
  wakes as soon as the jobsd relay rings one. The 30 s fallback poll
  lives inside `next`, so a dead broker degrades to polling, not
  idling-forever. An installed binary that predates the flag (PR #680)
  exits 2 on it; the loop's `next_job` helper retries the plain drain,
  so dispatch degrades to polling instead of idling past a full queue.
  The supervised path and the sidecar workers poll as
  before (sidecars use `next -wait -lane local`).
- **Lane recording.** Every auto round names the lane it runs in on
  `run -auto`: `-lane local` in split mode; `-lane cloud` when full
  auto takes a sonnet/opus dispatch while the split is off (the
  cloud-driver remap — the round is a cloud-lane round even without
  agent-cloud); no lane otherwise. The workers view
  (`jarvis-jobs workers`) stays accurate about which loop serves which
  lane.
- **Restart discipline.** Never restart this service directly — the
  loop holds the queue and a running round. Use `agent-run-restart`
  (deferred until the round ends) so the new script/binary takes over.
  The deferred waiter restarts only at a gap (`current-job` empty for
  10 s) and follows the loop through any number of further rounds — it
  never aborts because another round claimed the queue, and never kills
  a running round (2026-12-21 fix; the old abort-on-new-round silently
  lost a broker-URL restart — see Failure modes). After arming one,
  confirm it with `systemctl status agent-run-restart-later` and, once
  it fires, that the service picked the change up
  (`systemctl show agent-run -p ExecMainStartTimestamp`).
  `scripts/install_agent_run.sh` installs the scripts atomically
  (temp file in `/usr/local/bin`, chmod to 755, then rename — the
  final name never exists with the wrong mode). The invariant is
  gated, not just documented: `go test ./scripts/ -run TestRestart`
  (`scripts/agent_run_restart_test.go`) drives the real script against
  stub `systemctl`/`sudo`/`systemd-run` and asserts that a round
  changing under the waiter is followed and the restart still lands at
  a gap — it fails on the pre-#806 script, which aborted with zero
  restarts.
- Drivers: `local` (brain), `igpu`, `haiku`, `sonnet`, `opus`, `fable`,
  `superagent`. The loop never picks one itself: every dispatch asks
  `jarvis-jobs driver <id>`, which runs the one resolver
  (`internal/agentjob/driver.go`, `ResolveDriver`) and prints
  `<driver>\t<reason>\t<spec-driver>`. A driver the resolver cannot
  produce (unknown spec value, unreadable store) stops the round — the
  job stays queued and the owner is notified once; it is never guessed.
  While `~/.config/jarvis/no-cloud` exists, the paid drivers are off:
  a sonnet/opus dispatch is remapped to `local` with the recorded reason
  `no-cloud-flag` and a Discord note, and the supervised "Who runs it?"
  question hides the Sonnet/Opus buttons.
- Jobs tagged `igpu-direct` / `opus-direct` (queued by `!igpu` /
  `!opus`/`!opusfix` in jarvis-chat) are dispatched on their spec
  driver without the "Who runs it?" question; the tag check runs
  before the question, and full auto validates every spec driver.
- Hooks in `.claude/settings.json`: notes Stop hook, owner-message hook
  (PreToolUse + Stop), brain-guard hook (PreToolUse, Bash),
  context-window guard hook (PreToolUse, all tools — measures the prompt
  size every turn; at ≥85% of the engine window it blocks the
  context-heavy tools, `docs/context-window.md`).
- Signal files in `~/.config/jarvis/`: `restart-signal`, pause/stop;
  inhibit file `/var/lib/jarvis/agent-run.disabled`.
- **Rounds carry a lease** (card pgq-14): `jarvis-jobs run` claims the
  job with a worker id (`JARVIS_WORKER_ID`, set for the round:
  `<node>/<lane>/<worker>`, e.g. `box/local/1`) and the store's keeper
  renews it while the round lives. If another worker takes the lease
  (`OnLeaseLost`), the Runner kills the round the way the stop signal
  does and leaves the status to the new owner — no double-run. The
  driver child runs in its own process group with `Pdeathsig SIGTERM`
  (linux; `setDriverProcAttr`, run_linux.go), so a killed Runner cannot
  orphan its round. Fencing refuses the killed round's late writes
  (`ErrLeaseLost` + `stale_write` event; specs/jarvis-jobs.md).
- `agent-run-restart [--now]` — restart now if idle, else arm the
  deferred waiter (`agent-run-restart-later`), which restarts at the
  first round gap and follows the loop through further rounds until one
  comes (never aborting on a new round, never killing a running round).
- **Outbound events** (plg-8): a round publishes `agent.<job>.started` when
  it begins and `agent.<job>.<done|failed|yielded>` on the status it
  settles on, on the `events` exchange (`queue.AgentEvent`, published with
  `Conn.PublishEventConfirmed`, 5 s). The routing-key job segment is the
  id with `.` → `_`; `job_id`, `driver`, `model`, `epic`, `branch` and
  `worktree` ride in the payload. A round that ends paused, parked or
  requeued publishes nothing. The publisher is `Runner.Events`
  (`agentjob.ConnEvents(conn)` wires it); unwired, nothing is published,
  and a publish error logs one line and never fails the round.
- **Board brief** (plg-20): directly after the MAILBOX section, the round
  prompt carries a BOARD block from `jarvis-mq board brief` (message-board
  plugin). `Runner.BoardBrief` overrides the fetch; the default runs the
  CLI under the same 15 s timeout as the mailbox peek. The plugin off, an
  empty board, a missing tool, an error or a timeout all yield no section
  and the round proceeds — a slow board never stalls round start, and jobs
  already running when this lands simply never see the section.
- **Queue band composition** (`scripts/jarvis-stack-status`, the MACHINE
  SNAPSHOT a round starts with): the Queue line's counts are followed by
  one line per band of three or more jobs giving its composition — the
  job-id families behind it (`waiting: review×15, bench×1, chat×1 +1
  other`). A family is everything before the first `-` of a job id, so
  `review-7812b2d2` and `review-f16096fb` are both `review`; the three
  largest families are shown and the rest folded into `+n other`.
  `--json` reports the same data as `queue.counts` (the flat per-state
  tally, unchanged) and `queue.bands` (`{state: {family: count}}`, every
  family, untrimmed). Counts alone did not say whether a band of 18 was
  review rounds or queued work, so every round re-listed the queue to
  find out. Tested by `scripts/stack_status_queue_test.sh`.

## Configuration

- Unit `EnvironmentFile`: `~/.config/jarvis/agent.env`; drop-ins in
  `systemd/agent-run.service.d/` (effort, output tokens, broker URL).
- `rabbitmq-env.conf` supplies `RABBITMQ_URL` to **every child the loop
  spawns** — the coding rounds and the binaries they call (`jarvis-mq`,
  `jarvis-review`, `jarvis-jobs`, `jarvis-photo`). It points at
  `~/.config/jarvis/rabbitmq-host.env` (0600, written by
  `scripts/jarvis-rabbit-env` from the `rabbitmq-jarvis` secret), the
  host-process URL on `127.0.0.1:5672`; containers get `rabbitmq.env`
  (`rabbitmq:5672`) instead. `internal/queue` refuses to guess a host, so
  with the unit started before this drop-in exists — or before a broker
  URL rotation is applied — every event-bus call from a round fails with
  `RABBITMQ_URL is not set` (Failure modes). A drop-in change needs
  `daemon-reload` and applies at the next `agent-run` start; use
  `agent-run-restart` to apply it between rounds.
- `output-tokens.conf` pins the harness context window:
  `CLAUDE_CODE_MAX_CONTEXT_TOKENS` and `CLAUDE_CODE_AUTO_COMPACT_WINDOW`
  both **262144**, matching the Strata brain's `/health max_context`
  (256K). They must move with the engine's `CONTEXT` — a stale value
  makes the guard trim/block/auto-compact at half the real window.
  `CLAUDE_CODE_MAX_OUTPUT_TOKENS` stays **32768** as an overflow guard
  (not the model's hard limit). A drop-in change needs `daemon-reload`
  and applies at the next `agent-run` start. Note these apply to every
  driver, local and cloud alike.
- `ANTHROPIC_API_KEY` in `agent.env` authenticates the paid drivers
  (sonnet/opus run the `claude` binary with it; the unit reads the file
  once at start). The value is the Claude API key secret in the store —
  `Claude-API-Key-<id>` in `jarvis-secrets list` (the id changes when the
  secret is re-added), read with `jarvis-secrets get <name>`. After a
  rotation: put the new value in the `ANTHROPIC_API_KEY=` line of
  `agent.env`, then `agent-run-restart` (it defers to after the running
  round) so the unit re-reads the file.
- Briefs: `~/.config/jarvis/stage3-<driver>.txt`, written by
  `bootstrap.sh` (the source of truth for their text).
- Standing instructions: repo `CLAUDE.md` + `~/.claude/CLAUDE.md`
  (installed from `docs/agent-claude.md` by `scripts/install_claude_md.sh`).
- `~/.config/jarvis/no-cloud` — while this file exists, cloud (paid-API)
  drivers are off (owner 2026-11-30: "stop running jobs on Sonnet. Only
  local for the time being"). The resolver remaps a sonnet/opus/fable
  dispatch to `local` and records `no-cloud-flag` as the divergence
  reason; the supervised "sonnet" answer records `supervised-answer`
  only when it differs from the spec. The Sonnet button is dropped from
  the "Who runs it?" question. Read on every loop iteration, so removing the file re-enables
  the paid drivers on the next iteration — no rebuild, and an
  `agent-run-restart` only matters for a question already on Discord.

## Voice window

The voice-call swap window (`for:["voice"]`) is owned by resourced's tick
policy, like the photo window: the voice service's call session opens it
(`POST /window/voice`) and closes it (goodbye / 5-min idle / 60-min max,
`DELETE /window/voice`) — never from a round, never by hand
(`specs/voice.md`, "Voice call window"). Consequences for the loop:

- A local (brain) round may never open the window: `jarvis-swap` aborts a
  swap while a local job is running (round guard), so the end-to-end
  voice test (`scripts/voice_session_test.py`) runs as an **igpu**-driver
  job — igpu rounds run on the iGPU helper and do not use the brain, so
  the window may open while one is in flight.
- While the window is open, the brain is down: `jarvis-jobs next` skips
  local jobs through it (photo jobs are exempt, local jobs wait), and
  resourced's tick holds the voice window (the queue/drain policy never
  closes it) and keeps its ~17.5 GB GPU lease until the session
  releases it.
- `jarvis-stack-status` reports a `Voice:` line — the moshi container's
  state and readiness (host :8124, any 2xx on /) plus the selected
  engine (`VOICE_CALL_ENGINE` in `~/.config/jarvis/local.env`, the same
  file jarvis-swap and the voice service read: moshi = the full-duplex
  model, brain = the legacy engine-voice 27B). The state is classified,
  not just probed (`ready` / `loading` / `idle` / `failed` / `down`):
  moshi is compose profile `voice` with restart policy `no`, so outside a
  voice window an exited (0) container is the by-design idle state
  (`specs/moshi.md`) and reads `idle — idle by design`, never `down`.
  Only an open voice window with moshi not up is a live failure — it is
  the report's single voice problem and makes the report exit 1. A
  non-zero last exit reads `failed` with a note but stays out of the
  verdict: nothing is running, and the next window starts the container
  fresh. The window is read from the same marker `jarvis-swap` reads
  (`SWAP_WINDOW_STATE`, default `~/.local/state/jarvis/swap-window.json`),
  its `for` list containing `voice`. Test:
  `bash scripts/stack_status_voice_test.sh`.
- `jarvis-stack-status`'s `Services (systemd)` section covers the stack's
  host units two ways: the core units (`agent-run`, `agent-cloud`,
  `jarvis-watchdog`, `plane-bridge`, `task-runner`) are always listed,
  running or not, and are the only ones that can make the report exit 1;
  every other stack unit is discovered from `systemctl list-units
  --state=running`, matched by name prefix or a `Jarvis` Description. A
  new host unit therefore shows up with no script change. The transient
  `jarvis-deploy-apply-*` units are excluded as per-merge noise. An
  allowlist-only version of this list is what left `agent-cloud`,
  `github-bridge`, `resourced` and `repo-refresh-listener` running but
  invisible in every round's snapshot. Installed by
  `scripts/install_agent_run.sh`.
- **A merged fix to this loop's own scripts stays uninstalled until
  someone runs the installer.** `agent-run` is `restart: manual`
  (specs/jarvis-deploy-apply.md), so a merge that changes
  `scripts/agent-run` plans as `MANUAL` and only sends a Discord note —
  the file is not copied and the running loop keeps its old copy. That is
  how 6ca65d21 (the sidecar honouring a job's spec driver) sat uninstalled
  for a day: an igpu-specced job was claimed on the brain inside a swap
  window and died with ECONNREFUSED (xolotl-dsv41-serve-1, 2026-12-22).
  `jarvis-stack-status` now reports the drift as its **Stale host
  installs** section — every `/usr/local/bin/<name>` shell script whose
  bytes differ from `<deploy tree>/scripts/<name>`, with both timestamps
  and the installer to run. Advisory: it does not change the exit code,
  so act on it rather than waiting for a red snapshot. Deploy with
  `scripts/install_agent_run.sh` and restart with `agent-run-restart`
  (it defers to the gap after the running round).

## Data

- Log: `~/.local/state/jarvis/agent.log` — the runner's own `==>` status
  lines, its stderr and the wrapper's messages. The round's raw output
  stream is *not* tee'd there (it used to be, and grew the file to ~23 GB;
  the file reached 24.9 GB and was a major part of the 2026-12-16
  disk-full outage); its copies are the job transcript and the live stream
  below. Capped by `/etc/logrotate.d/jarvis-agent-run` (repo:
  `logrotate/jarvis-agent-run`, installed by `scripts/install_agent_run.sh`):
  weekly or at 200 MB (`maxsize`), 3 compressed copies, `copytruncate` —
  required because the unit holds the file open via `StandardOutput=append:`,
  which never rotates on its own. Idle episodes log once at start and once
  at end (`idle_state` in the loop), not on every 60 s poll: the per-poll
  echoes filled the log with thousands of identical "queue empty,
  idle-polling" lines. Real events (round start/finish, errors, driver
  problems) still log every time.
- Last driver: `~/.config/jarvis/driver` — written each round, but NOT
  part of routing since imp-20261214-adb1d2: a job with no spec driver
  takes the `local` default (reason `no-spec-driver`) rather than
  inheriting whatever ran last.
- Per-round routing record in each job's `state.json`: `driver_spec`
  (what the job asked for), `driver_ran` (what the round used) and
  `driver_reason` (why they differ, from the closed set below).
- Job transcripts: `~/.local/share/jarvis/jobs/<id>/transcript.txt` (the
  round's full stdout+stderr) and the job's Redis stream
  (`jarvis:job:<id>`, 5k entries, TTL'd) for the live dashboard view.
- Job notes (pgq-28): `~/.local/share/jarvis/jobs/<id>/job-notes.md`.
  Every round's closing instructions ask for a `job-notes.md` (exact name,
  at most 40 lines: decisions and why, discoveries a future round needs,
  gotchas, what is left — `runner.JobNotesSpec`, `internal/runner`). At
  round end the runner stores it under the job; over 40 lines it is
  truncated with a `…(truncated)` marker line and the truncation is
  logged — never rejected. A round that wrote none gets its final result
  text stored instead (capped at 200 lines, same marker), with
  `job notes missing` logged. A store failure is logged
  (`agentjob: <id>: job notes: …`) and never fails the round.
- Transcript sidecars (pgq-13 / runner-transcript-ref):
  `/var/lib/jarvis/transcripts/<job>-<round>.jsonl` — the round's raw
  event stream (the stream-json bytes), also written for photo rounds
  (directory created 0700 if missing; `JARVIS_TRANSCRIPT_DIR` overrides
  the directory, tests use it). At round end the file is zstd-compressed
  to `<job>-<round>.jsonl.zst` (raw file removed) and the compressed path
  goes into `jobs.transcript_ref` through `jobdb.SetTranscriptRef` — but
  only on the pg backend (`JARVIS_JOBS_BACKEND=pg`; on the files default
  nothing is stored). Transcripts are write-only: nothing reads them back
  to run a job. A failed write or compression is logged
  (`agentjob: transcript: …`) and the round continues normally with
  `transcript_ref` NULL — a job never fails over its transcript.
- Context window: `~/.local/state/jarvis/context-window.json` (last
  measurement by the context-guard hook; read by `jarvis-stack-status`)
  and `context-window.log` (throttled history, rotates at 500 KB).
- Per-job worktrees (J5): `/var/lib/jarvis/trees/ai-agent-build/<job-id>`
  (default branch `jarvis/<job-id>`, or the job's `branch:`), from the bare mirror
  `/var/lib/jarvis/repos/ai-agent-build.git` via the `jarvis-worktree`
  CLI (`/usr/local/bin/jarvis-worktree get|finish|release|prune`).
  A job's `branch:` is passed to `get`, so an existing remote branch is
  re-pulled instead of starting a new mainline branch (see
  `docs/shared-mainline-workers.md`). When a job finishes done or failed,
  notes are union-merged back into the live checkout first, remaining
  repository changes are committed/pushed and an open PR is ensured, then
  the tree is released. `job-notes.md` and `notes/**` are never committed;
  other notes left in the tree keep it, without failing the job;
  a publication failure marks the round failed and keeps the tree for
  recovery. Waiting/paused/parked/ready jobs keep their tree.

## Deploy

    scripts/install_agent_run.sh      # installs agent-run, agent-local, agent-run-restart,
                                      # jarvis-swap, the unit, every
                                      # systemd/agent-run.service.d/*.conf drop-in, the
                                      # logrotate cap for agent.log, and builds+installs
                                      # jarvis-jobs
    agent-run-restart                 # the running loop keeps the OLD script/binary until restarted
    scripts/install_transcript_prune.sh  # installs jarvis-transcript-prune + the
                                         # jarvis-transcript-prune.service/.timer units, enables the 03:30 timer

The installer copies the drop-in **directory** (`*.conf`), not a named
list, so a drop-in added to the tree installs itself. It used to `cp` two
files by name; `rabbitmq-env.conf` was therefore never installed from the
repo and lived on this box only (2026-12-21). Nothing is deleted: a
drop-in the box has and the tree does not is left in place.

A bash loop holds the old script's inode: installing a new script changes
nothing until the service restarts (2026-11-06). The same holds for
`jarvis-jobs`: the runner (J5 per-job worktrees, `internal/agentjob`) is
built from the tree the installer runs in and installed atomically by
`install_agent_run.sh`; it needs the Go toolchain on the install host.

`scripts/jarvis-stack-status` has **no installer** — the runner runs
`/usr/local/bin/jarvis-stack-status` if it exists and falls back to
`jarvis-stack-status` on PATH (`internal/agentjob.Runner.defaultStackStatus`),
so a merge does not reach the rounds by itself:

    sudo install -m 755 scripts/jarvis-stack-status /usr/local/bin/

As of 2026-12-21 the installed copy was 46 lines behind main (no voice
line, no `task-runner` in SERVICES) — check it after any change to the
script, and say so in the PR when it is left stale.
Brief changes: re-write `~/.config/jarvis/stage3-*.txt` from
`bootstrap.sh`. To run rounds without trees (kill switch), export
`JARVIS_NO_TREES=1` in a `systemd/agent-run.service.d/` drop-in and
restart.

## Verify live

    systemctl is-active agent-run
    tail -n 20 ~/.local/state/jarvis/agent.log
    jarvis-stack-status
    # the broker URL the rounds run with (a round's `jarvis-mq caps`
    # prints real queue depths, never "-" and never the not-set error):
    systemctl show agent-run -p EnvironmentFiles

After a brief change, read the next round's `transcript.txt` head and
confirm the new text is in the prompt.

After arming a deferred restart, confirm it is armed and then that it
fired — the 2026-12-21 loss was a waiter that exited without restarting
anything and nothing re-armed it:

    systemctl is-active agent-run-restart-later.service   # armed: active/waiting
    journalctl -u agent-run-restart-later.service --no-pager | tail
    systemctl show agent-run -p ExecMainStartTimestamp    # moved => it fired

The transient unit logs to the journal (`agent-run-restart[pid]: ==> …`),
so its whole life is readable after the fact: the arm line, any
`a new round (…) owns the loop; waiting for it to end as well` follow
lines, and `round … is over; restarting`. Verified live 2026-12-21
19:04:32→19:04:46: armed for `fix-xolotl-dsv41-serve-1-1`, that round
ended, one restart at the gap, `agent-run` active again, waiter
deactivated cleanly — no live round killed.

For a dispatched job: `ls /var/lib/jarvis/trees/ai-agent-build/` shows
the running job's tree while it rounds; after a successful terminal
finish, the tree is gone, the branch is on origin, and the job's PR URL
names its open PR. A failed publication instead leaves the tree and a
Failed state with the publication error; `tail
~/.local/state/jarvis/agent.log | grep worktree` shows the failure.

## Failure modes

- **One unstartable job held the whole queue (2026-12-25..27, 34 h).** The
  driver resolver answers `photo` for a photo job, the full-auto allow-list
  did not have that word, and the loop retried the same top job every 10
  minutes. Now `photo` is accepted, and a job that cannot start for
  `START_STALL_S` (default 600) is put on hold with a `!fixnow` for the cause
  (at most one per hour; a `!fixnow` itself is never held).
- The loop's waits are `nap`, not `sleep`: a `!fixnow` in `restart-signal`
  ends them within a second. One that lands after a job was picked but before
  its round starts makes the loop pick again.
- Re-ran finished jobs in a loop (2026-11-29/30): jarvis-loopd's full
  `Store.Recover` reset host rounds to ready mid-round (container PID
  namespace), and finish read the ready as a `!restart`. ELR-135 ran ~65
  sonnet rounds. Fixed in loopd (RecoverLoopClaims, PR #309).
- Dispatched a sonnet-specced job on the local brain, which stopped its own
  engine (2026-11-04).
- Re-dispatched into a dead engine 11 times (2026-11-04) — no circuit
  breaker.
- Ran an old script after install (2026-11-06).
- Supervised dispatch asked "who runs it?" for photo jobs that run as code
  (2026-11-07, PR #191).
- **The whole local queue parked for 6+ hours behind one Discord question
  (2026-12-16).** The flag was read as
  `jarvis-jobs fullauto 2>/dev/null || echo off`, so any failure of the read
  — Redis down, a corrupt value, the CLI exiting non-zero — dropped the loop
  into the supervised branch, which blocks on "Who runs it?" until the owner
  answers. Now only an explicit `off` supervises (`full_auto_mode`), an
  unreadable store is treated as on, and a failed auto round leaves
  `full_auto` on: `autopause` pauses only `auto_mode`, while keep-going uses
  `failnote`. The default failure path backs off and continues without
  asking; keep-going continues immediately.
- Full auto re-dispatched a job that could not start (Redis full, so
  `jarvis-jobs run -auto` could not take the `nobrakes:running` marker and
  exited 2) with no pause, and posted "Full auto: running ..." to Discord
  every second (2026-11-20). Now an auto run that exits non-zero within
  30 s and leaves the job ready counts as a failed start: the running note
  goes out once per job, the failure once per streak with the run's last
  stderr line, and retries back off 30 s, 60 s, ... up to 10 min. The
  run's stderr is copied to `~/.config/jarvis/auto-run.err` and then to
  agent.log.
- A rotated key left in the secret store but not in `agent.env`: paid
  driver rounds died on their first API call with 401 "Invalid API key"
  (2026-11-14, review job for PR #253; fixed 2026-11-24, job
  chat-1795515224-5027 — env file updated from the Claude API key secret,
  unit restarted via `agent-run-restart`). 2026-11-30 rotation (job
  chat-1796080761-4d17): key re-rotated into `Claude-API-Key-9152027`;
  agent.env, agent-run and the worker were already on the new value (old
  key 401, new key 200), so no restart was needed — verified live.
- A stale `driver:` line in a job body (the job was created by pasting a
  prior `jarvis-jobs show` output) made the spec-driver extraction print
  two lines; the `^(local|igpu|sonnet|superagent)$` check failed and a
  sonnet-specced job silently fell back to the last round's driver —
  local (2026-12-04, elr-bm-6-after-m6-v2, ELR-83). The `sed` pipelines
  in `agent-run` (dispatch + the supervised-dispatch note) and the
  running-rounds check in `jarvis-swap` now take only the first line
  (`| head -1`): the resolved header `jarvis-jobs show` always prints
  before the body.
- Tree cleanup is best effort by design: a failed `jarvis-worktree
  release` (or a dirty tree) leaves the directory behind — the pruner
  (`jarvis-worktree prune --older-than 48h`, J6) sweeps it. With trees
  enabled, a failed `jarvis-worktree get` fails the round instead of
  silently running in the shared inherited cwd; only a zero-value runner
  with `TreeSlug` empty retains the legacy fallback. Publication failure
  likewise fails the round and keeps the tree. Notes written inside a
  tree are copied back first — a `--force` release without copy-back
  would lose them.

- **Failed round is parked, not failed (eq-3).** When the error queue is enabled, a round that ends Failed is reported and its job reads `waiting` (error-fix) instead of `failed`, so the loop's "failed → pause auto" check no longer triggers for it; the fix job (tag `error-fix`) runs next and Resolve returns the job to ready, or fails it if the fix fails or times out.
- **Mid-round `jarvis-jobs finish <id> 1` lost the round's context (2026-12-15).** The CLI's finish handler passes empty output, so a job a round settled failed from inside the round (an honest blocked verdict — `plan-jobs-mcp-plan-1797294450-t8`) stored an empty Summary and its transcript, and the error queue filed a fix job whose report read "agent exited with status 1" with no log tail; the fixer had to reconstruct the whole round from the state files. `Runner.Finish` now reads the live `transcript.txt` back when the output argument is empty, so the settled job keeps the round's last words in `output.txt` and in the errq report's tail — and a Failed verdict the round set itself stays Failed (the history records that error) even when the agent process then exits 0 and the error queue did not park the job.
- **The deferred restart aborted silently and the broker URL never reached the rounds (2026-12-21).** Job fix-cap-workers-idle-lease-1 installed the `rabbitmq-env.conf` drop-in (PR #740) and armed `agent-run-restart`; the waiter aborted because the next round claimed the loop first (its old rule: a different job in `current-job` = abort), and nothing re-armed it. The service kept running with the environment it started with 15 h earlier, so every round and every code executor it spawned (jarvis-photo, jarvis-mq, …) failed broker connects with "RABBITMQ_URL is not set" — the photo job dash-1797872308-c389 died that way and filed this fix job. Fixed: the waiter now follows the loop through further rounds and restarts at the first real gap instead of aborting; the restart need no longer expires with the first hand-off. Lesson: a pending restart is state, not a one-shot — after arming one, verify it fired (`ExecMainStartTimestamp`), and a unit that must apply env at start needs the restart confirmed, not assumed.

- **No broker URL in the round's environment (2026-12-21).** The unit read
  only `agent.env`, and the broker URL lives in the separate 0600
  `rabbitmq-host.env`; `plane-bridge`, `task-runner` and `resourced` each had
  an `EnvironmentFile=` drop-in for it but `agent-run` never did. Every broker
  call from a round therefore failed with `RABBITMQ_URL is not set` — most
  visibly a photo job dispatched as code dying at
  `jarvis-photo: generate failed: connect to broker: RABBITMQ_URL is not set`
  (job cap-workers-idle-lease, reported to the error queue) before it ever
  touched the GPU. Fixed by `systemd/agent-run.service.d/rabbitmq-env.conf`,
  installed by `install_agent_run.sh`. Drop-in changes need `daemon-reload`
  and apply at the next `agent-run` start.
- **Every broker call from a round fails `RABBITMQ_URL is not set`
  (2026-12-21, job improve-reviewer-flow-e2e).** systemd reads
  `EnvironmentFile=` once, at service start, and `agent-run` started
  2026-12-20 17:10:44 PST while the `rabbitmq-env.conf` drop-in that
  supplies the URL was written 18:14 — after it. The unit was never
  restarted, so the running loop (PID's `/proc/<pid>/environ`) had no
  `RABBITMQ_URL` and every round inherited none: `jarvis-review request`
  died at its first stage (`jarvis-mq tell` → "review_request failed to
  publish"), and with it the EVB-36 reviewer handoff and the
  `jarvis-mq submit` capability pattern. `task-runner`, `plane-bridge`
  and `resourced` were unaffected — their units carry the
  `EnvironmentFile=` inline and were started after the env file existed.
  The drop-in also was not in git (only on the box) and the installer
  copied drop-ins by name, so nothing would have re-created it on a
  rebuild; both are fixed here. **Apply with `agent-run-restart`** (it
  defers to after the running round) — a merge does not apply it. Check
  with `sudo tr '\0' '\n' < /proc/$(systemctl show -p MainPID --value
  agent-run --value)/environ | grep -c RABBITMQ_URL` (expect 1), or
  `jarvis-mq queues` from a round.

- **A woken round re-attached a session that no longer fit its driver's
  context window and died on its first API call (2026-12-22, job
  xolotl-dsv41-serve-1).** The job's spec driver is `igpu` (64K window),
  but its earlier wakes had run on the brain lane and grown the recorded
  Claude session to ~200K tokens; the retry re-attached that session
  (`--resume`) under the 64K igpu driver, so the request — and the
  auto-compaction of it, which re-sends the whole history — exceeded the
  engine's `--ctx-size`: "Prompt is too long · automatic compaction
  failed: API Error: 400 request (153419 tokens) exceeds the available
  context size (65536 tokens)". `Runner.resumeSessionID` now measures the
  session's last REAL usage record (the same estimate the context-guard
  hook takes) and refuses the re-attach when it exceeds the current
  driver's window minus a 16K margin — the round then starts fresh, with
  the continuation block carrying the job state. Synthetic API-error
  records are skipped in that measurement: the 400 that killed the round
  is written to the transcript as its last usage line with zeroed token
  counts, and reading it would report 0 and re-blind the guard on
  exactly the session it exists to catch (found while verifying the
  guard against the real xolotl transcript, 2026-12-22). Paid drivers
  have no fixed local window and are never refused on size.

## Driver routing record (imp-20261214-adb1d2)

`driver_ran != driver_spec` must carry a reason from a closed set
(`internal/agentjob.DivergenceReasons`), which `jarvis-jobs run
-driver-spec <d> -driver-reason <r>` refuses to write otherwise:

| reason | meaning |
| --- | --- |
| `no-cloud-flag` | a paid spec driver ran on `local` — `$CONF/no-cloud` exists |
| `supervised-answer` | the owner's typed driver differs from the spec |
| `owner-override` | a human forced a driver |
| `photo` | photo-tagged job, ran as code in the swap window |
| `engine-down` | the spec's engine was unreachable |
| `last-round-driver` | an explicit resume on the previous driver |

`spec` and `no-spec-driver` are the agreeing/default reasons and are
never divergences. Audit with `jarvis-jobs driver-audit`-style store
scan: every job with a `driver_ran` should either agree or carry one of
the reasons above.

