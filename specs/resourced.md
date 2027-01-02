---
id: resourced
name: resourced (VRAM ledger + swap windows)
summary: VRAM/RAM lease broker for the capability workers and the controller that swaps the brain out for photos, voice calls and games.
group: resources
kind: host-service
status: active
units: [resourced.service]
binaries: [cmd/resourced, scripts/install_resourced.sh, scripts/jarvis-swap]
ports: ["9104 on 172.17.0.1 (docker bridge; containers use host.docker.internal:9104)"]
health: http://host.docker.internal:9104/healthz
docs: [docs/brain-swap.md, docs/event-driven.md, docs/voice-call.md]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: engine
    why: "stops and restarts the brain container through jarvis-swap"
  - to: art
    why: "brought up for a photo window"
  - to: bench
    why: "brought up for a photo window"
  - to: engine-voice
    why: "started for a voice call window"
  - to: moshi
    why: "started for a voice call window (VOICE_CALL_ENGINE=moshi)"
  - to: engine-tandem-planner
    why: "started for a planning window"
  - to: rabbitmq
    why: "cap.* depths (mgmt API) and lease/window/stream events"
  - to: jarvis-jobs
    why: "running/ready local jobs decide when a window may open"
  - to: jarvis-watchdog
    why: "opens a maintenance window before stopping the brain"
  - to: agent-run
    why: "writes the restart-signal to cut a running round when a game — or a voice call (vc-4) — needs the GPU"
  - to: loopd
    why: "suspend and resume around a window"
  - to: postgres
    why: "persists lease and window state to the shared Postgres DB"
---

## Purpose

- **Ledger**: the brain's standing GPU lease plus worker leases.
  `POST /lease` grants when it fits, queues FIFO when it might, denies
  with a reason when it never will. A request for 0 MB VRAM never waits
  on the GPU, even while the ledger is over-committed (the brain back
  over leases granted while it was out).
  Since card E1 (brain lease from
  real usage) the brain's lease is the engine process's OWN memory:
  `nvidia-smi --query-compute-apps=pid,used_memory` on every refresh,
  summed over the processes whose `/proc/<pid>/comm` looks like the
  brain (`strata*`, `llama-server`) — co-tenants' usage never enters
  it. When the probe finds no brain process (brain down, nvidia-smi
  failed) it falls back to the EVB-28 accounting: used total minus the
  co-tenants' declared GPU leases, clamped at 0.
  The voice window holds its own GPU lease (moshi's ~17.5 GB footprint,
  ELR-138) — registered when the window opens, released when it closes;
  the game's revocation path takes it as well.
- **Reclaim** (2026-12-22): the brain's lease is measured, not granted,
  so the brain can come home over worker leases granted while it was out.
  While the GPU leases total more than the card, `GET /state` marks worker
  leases `reclaim: true`, newest first, as many as cover the excess (never
  the brain's or the voice window's). It is a request, not a revocation:
  the ledger cannot tell an idle worker from one running a job. An idle
  capability worker unloads and releases the lease on its next poll (30 s)
  and re-asks one poll later, which queues until there is room; a busy one
  does so after its job. Leases that fit beside the brain are kept.
- **Window controller** (EVB-27, 30 s tick): opens a swap window when
  `needs_brain_out` work is queued and no local round runs, drains it,
  closes it (brain back) on drain / `MAX_WINDOW` / `MAX_BRAIN_WAIT`. It
  reads the local queue through the agentjob store — running/ready counts
  from `Store.List`, a ready job's wait from `Store.ReadySince(id)` (its
  state.json mtime; card pgq-8) — never by stat-ing the store's files.
  Photo-tagged jobs are excluded even when their spec driver is local:
  they run `jarvis-photo` as code and wait for `image.generate`, not on
  the brain. The `jarvis-swap` round guard applies the same exclusion,
  so a photo executor cannot deadlock the window it is waiting for.
- **Stale-marker recovery** (2026-12-31): the window decision receives
  `BrainUp` (the brain answered its health probe on this tick) and
  `SwapBusy` (jarvis-swap is inside an out/in section right now). When an
  open marker has `BrainUp && !SwapBusy`, `DecideWindow` closes it with
  reason `stale window state (brain is serving and no swap is in flight)`
  instead of holding it for `max_window`. A marker written at the start of
  `out` is legitimate for those seconds, so `SwapBusy` keeps that case held.
  This fixes the 2026-12-25 failure where a marker left by an aborted
  `jarvis-swap out` held the window for `max_window` and
  `photo-verify-920-20261225` timed out.
- **Game watchdog**: a Steam game revokes GPU leases and swaps the brain
  out; a Sunshine desktop stream does not.
- **Build-slot pool** (card lw-4): a `brain-slot` device whose count is
  the engine's build slots (`config/runtime.yaml` `slots` minus
  `chat_slot` — 3 today). Local agent rounds take one lease per round
  (`POST /lease`, device `brain-slot`, slots 1); the ledger allocates a
  slot number and records it on the lease. The refresh loop re-reads the
  runtime config every pass, so a slot-layout change reaches the pool
  without a restart; an unreadable config unregisters the pool (clients
  then fail open — the cap is the `local_workers` setting alone).
- **Tenant priority** (cards vc-4 + pf-8): the 4090's tenants are ordered
  by a **priority list**, lower rank wins. Since pf-8 the order is not a
  constant — it is the dashboard's GPU priority list
  (`settings.GPUPriority`, the drag-to-reorder list with a `locked` mark
  per tenant), read from the settings file (`SETTINGS_FILE`, default
  `~/.local/share/jarvis/settings.json`) and **re-read when the file's
  mtime changes**. A missing or invalid file (unparseable, a tenant twice
  or missing, game not first) falls back to the vc-4 default order
  (`game (0) > voice (1) > photo (2) > capability (3) > round (4) > chat
  (5)`, game and voice locked) and logs the fallback. The order and the
  lock flags live in `tenantRank` / `tenantLocked` / `canPreemptWindow`
  (`cmd/resourced/window.go`); preemption follows them:
  - A tenant **preempts** a window only when the order puts it strictly
    above the holder. A **locked** holder is never preempted by a
    lower-or-equal tenant; a higher one still is (the game is always
    first, so a game always takes a locked call's window).
  - A call refused by a window the order puts above it (or a locked
    window at or above its rank) **degrades to the normal LLM path**
    instead of stealing the 4090; a local round the order puts above the
    call keeps the brain (no yield ask).
  Consequences (vc-4, under the default order):
  - A call **preempts** a photo/capability window (`AcquireForVoice`):
    the window's GPU leases are revoked (`lease.released` per lease, the
    game path's EVB-30 event — the capability workers stop and requeue),
    `window.preempted` + `window.closed` are published, the window closes
    and the voice window opens (two brackets, not a conversion: the call
    engine only starts on a fresh `out --voice`).
  - A call **never preempts a game**: `AcquireForVoice` refuses and the
    call degrades to the normal LLM path.
  - A local round holding the brain is **asked to yield** instead of
    waited for: resourced writes agent-run's `restart-signal`
    (`$JARVIS_CONF/restart-signal`, content `voice-call` — the same file
    the game path writes) and retries `out --voice`. The cut round is
    requeued in a second and `jarvis-jobs next` skips driver-local jobs
    while the brain is out, so it resumes after the call.
  - A **game ends a call**: `AcquireForGame` (mu-8: takes the game
    owner's id) checks the **per-user gate** first — same owner always
    preempts (the vc-4 behavior stands); cross-user, the game owner
    preempts only when they carry `can_preempt_gpu` and their effective
    priority (`users.Effective`: record priority + settings override) is
    strictly above the call owner's — **equal never preempts** (FIFO: the
    game waits, the keepalive retries). When the gate allows:
    `AcquireForGame` publishes `window.preempted{tenant: voice, by:
    game}`, drops the voice GPU lease, POSTs `/voice/session/preempt`
    with a `notice` ("<display name> started a game; your call ended" —
    the call says it and hangs up), waits up to `VOICE_PREEMPT_GRACE`
    for the window to stop being voice's, then takes it. When it refuses,
    the window is untouched (no lease drop, no goodbye) and the error
    names the owners ("equal or lower priority — game waits"). The gate
    is injectable (`userPreempt`/`userDisplay` hooks, nil = the game
    always preempts) and reads `users.json` + `settings.json` per call.
  - Nothing closes a voice window except the call ending, its time limit
    (vc-3), the watchdog maintain window, or a game.

- **Planning window** (`cmd/resourced/planning.go`): a window
  `for:["planning"]` is the planner's (specs/planner.md). It is refused while
  any window is open or a local round runs. The tick holds it while the
  planner's marker `~/.local/state/jarvis/planning-hold`
  (`PLANNING_HOLD_FILE`) is under 2 minutes old and its time limit has not
  passed, and brings the brain back otherwise. A call or a game takes it like
  a photo window; it takes nothing from anyone.
- **Benchmark window**: a window `for:["gpu-bench"]` is jarvis-benchrun's;
  the tick holds it while `~/.local/state/jarvis/bench-hold`
  (`BENCH_HOLD_FILE`) is under 2 minutes old, and applies the normal
  policy once it is stale.

## Interfaces

- `GET /state` leases carry `reclaim: true` when the holder should give
  the lease back once idle (see Reclaim above); absent otherwise. It is
  worked out on every read and never stored.
- `POST /lease`, `DELETE /lease/<id>`, `GET /state`, `GET /healthz`,
  `GET /metrics`, `POST /measure`, `POST/DELETE /window/voice`,
  `POST /window/voice/extend`, `POST/DELETE /window/planning`.
- `POST /window/planning` `{"reason","minutes"}` (1..480, default 240) answers
  200 once the brain is out and the planner engine's container has started
  (its model is still loading), 409 with the reason otherwise. `DELETE`
  answers when the brain is back, and leaves another tenant's window alone.
- `GET /state` carries `"swap": {"busy", "op", "since"}`: `busy` is true
  while a swap section holds `swapMu` or a `jarvis-swap` child runs;
  `op` names the running operation (`out --for`, `out --game`,
  `out --voice`, `in`). jarvis-deploy-apply restarts resourced only when
  `busy` is false (a restart kills the child — incident 2026-12-14).
- Voice call duration (vc-3): `POST /window/voice` takes an optional
  JSON body `{"reason": "...", "minutes": N}` — the body is optional
  (the voice service sends `X-Reason` only; an empty body is not an
  error). `minutes` clamps to 5..240, missing/0 means 60. Optional
  `engine` (`moshi`|`voicechat`|`brain`, else 400) is passed to
  `jarvis-swap out --voice --voice-engine`; missing = jarvis-swap's
  default (`VOICE_CALL_ENGINE`, else moshi). A window already open for
  voice is kept as is. The deadline
  is in-memory (`voice_until` shows in `GET /state`'s `window` field)
  and the watchdog maintain is armed at duration + 30 through
  `jarvis-swap out --voice --maintain`. `POST /window/voice/extend
  {"minutes": 15}` adds to the deadline (total capped at 240 from the
  call start), re-arms the maintain to the new total + 30, and returns
  `{"until": "<RFC3339>"}`. The 30 s tick releases a voice window past
  its deadline with reason "call time limit reached".
- `POST /lease` accepts optional `kind` and `link` string fields
  (resourced-lease-kind-link): `kind` must be empty or one of `brain`,
  `chat`, `voice`, `job`, `worker`, `game` — anything else is a 400 with
  body `unknown kind "<x>"` (`resources.ValidateKind`). Both are copied
  verbatim from the request onto the lease at queue time and grant time,
  serialise with `omitempty` (absent when unset), and never affect
  ordering or grant logic. The brain's standing GPU lease is created
  with `kind: brain` stamped on it (`RefreshBrainLease`, plan:
  resourced-main-wiring); the resize path keeps the stamp.
  The voice window's lease never passes this
  door — the voice path is Python and posts no lease — so
  `SetVoiceLease` stamps it server-side with `kind: voice` and carries
  `link` from `VOICE_CALL_LINK` (absent when unset; plan
  machines-view, card holder-voice).
  The agent-round dispatcher
  (`internal/brainlease`, holder `job:<id>`) sends `kind: "job"` plus
  `link: "/jobs/<id>/log"` (card holder-job-client); `link` is omitted
  when the job id is unknown.
- Lease requests and voice windows carry an `owner` field (multi-user
  Jarvis, card mu-4): `POST /lease` accepts `{holder, owner, ...}`,
  `POST /window/voice` reads the owner from the `X-Owner` header
  (default `nathan`). The ledger records the owner on each lease;
  `GET /state` returns leases with their owner, and the window state
  includes the owner of the active window.
- resourced runs the deploy tree's `scripts/jarvis-swap` (`SWAP_CMD` in the
  unit); the copy in `/usr/local/bin` is installed by hand.
- `jarvis-swap out --for <caps> | --game | --voice | --planning [--wait
  [--wait-secs N]]`, `in`, `status`, `handoff`. `--wait` is the igpu
  round's lease primitive: it polls until no local (brain) round is in
  flight (30 s poll, default 1800 s cap), then opens as `--force` does —
  it waits for the round guard's quiet condition, never bypasses it.
  Only resourced calls `out` between rounds; an igpu round may call it
  with `--wait` (docs/brain-swap.md). The bracket
  parks the loop's model through loopd (docs/runtime/suspend.md):
  `out` calls `POST /v1/models/brain/suspend` before `docker stop`
  (grace 0 for `--game`), and `in` calls
  `POST /v1/models/brain/resume` once the brain is serving — after
  `/health` answers 200 plus the API check on the start path, after
  the `brain_up` check when it is already serving. `in` stops art and
  bench on both paths (brain already serving and brain down), so a closed
  window never leaves an art container behind.
- `POST /voice/session/preempt` on the voice service (outbound, vc-4):
  resourced calls it when a game takes a call's window, so the call says
  its goodbye before the swap. Body `{"reason", "notice"}` (mu-8): the
  notice names the game owner's display name; the voice service speaks
  it in place of its canned line.
- Game-owner attribution (mu-8): the stream watchdog resolves the game's
  owner from the users store's owner record (`users.Owner`, default
  `nathan`) and passes it to `AcquireForGame`; the call's owner is the
  one recorded when its window opened (mu-4, `X-Owner`). Both sides go
  through the per-user preempt gate (`canUserPreempt` in
  `cmd/resourced/users.go`).
- Events: `lease.*`, `window.*` (`window.preempted{tenant, by, reason}`
  since vc-4), `stream.*`.

### Lease kind and link (resourced-lease-kind-link)

Two optional string annotations ride on a lease request so consumers of
`GET /state` (the dashboard's machine view, a queue UI) can label what a
lease is for:

- `kind` — a label from the closed set `brain`, `chat`, `voice`, `job`,
  `worker`, `game`. Any other non-empty value is refused at the door:
  `POST /lease` answers HTTP 400 with a body containing
  `unknown kind "<x>"` (`resources.ValidateKind`, checked before the
  request is queued). An absent or empty kind stays valid and behaves
  exactly as before, so existing holders need no change.
- `link` — an arbitrary URL or reference string chosen by the holder
  (a board item, a job id, a screenshot). Resourced never interprets or
  fetches it; it only carries it through for consumers to render.

Both appear on the request body and on the lease object `GET /state`
returns, serialise with `omitempty` (absent when unset), and are copied
verbatim request→lease at queue time and at grant time
(`Ledger.newLeaseLocked` — the single point every lease is built at), so
a queued lease already shows them and a granted one keeps them. They are
inert: ordering, budget accounting and grant logic ignore them. The
brain's standing GPU lease is stamped `kind: brain`.

## Configuration

- Unit env (`systemd/resourced.service`): `LISTEN_ADDR`, `RABBITMQ_URL`
  (supplied by `EnvironmentFile=` on
  `/home/agent/.config/jarvis/rabbitmq-host.env` — a 0600 file
  `scripts/jarvis-rabbit-env` writes from the `rabbitmq-jarvis` secret;
  never inline the credential in the unit. Plain `EnvironmentFile=`, so
  the unit fails to start when the file is missing — deliberate, fail
  loud), `CAPABILITIES_FILE`, `SETTINGS_FILE` (pf-8: the dashboard's settings
  file — the GPU priority list source, and since mu-8 the per-user
  overrides (`users.<id>`) the preempt gate reads; re-read on mtime
  change, default `~/.local/share/jarvis/settings.json` when unset via
  `JARVIS_DATA_DIR` or home), `JARVIS_USERS_FILE` (mu-8: the users store
  — game/call owner resolution and the per-user preempt gate; default
  `~/.local/share/jarvis/users.json`), `REFRESH_INTERVAL`,
  `WINDOW_INTERVAL`,
  `MAX_WINDOW`/`MAX_BRAIN_WAIT`/`MIN_WINDOW` (2h/20m/2m),
  `MIN_RESIDENCY` (default 3m: the brain stays up this long after a
  window closes before the next capability window opens; the game and
  voice windows ignore it), `SUNSHINE_STREAM_PORT`,
  `STEAM_GAME_EXCLUDES`,
  `JARVIS_CONF` (the restart-signal dir), `VOICE_SERVICE_URL` (default
  `http://127.0.0.1:8100`), `VOICE_PREEMPT_GRACE` (default 10s) /
  `VOICE_PREEMPT_POLL` (1s) / `VOICE_YIELD_TRIES` (3) /
  `VOICE_YIELD_WAIT` (5s) — the vc-4 preemption knobs — and
  `VOICE_CALL_LINK` (the voice call page URL stamped as `link` on the
  voice window's lease; unset = no URL known, the key stays absent).
  `SWAP_JOURNAL_FILE` (default `~/.local/state/jarvis/swap-inflight.json`)
  — the swap journal (see Data).
  `GUARD_INTERVAL` (default 5m: the local-workers auto guard's tick,
  card lw-5), `BRAIN_METRICS_URL` (default `http://127.0.0.1:11434/metrics`)
  and `BRAIN_METRICS_KEY_FILE` (default
  `/var/lib/jarvis/engine/strata-api-key`) — the guard's token source.
- `jarvis-swap` env: `SWAP_LOOPD_URL` (default `http://127.0.0.1:9110`),
  `SWAP_LOOPD_TOKEN_FILE` (default `/run/loopd/token`),
  `SWAP_BRAIN_MODEL_ID` (default `brain`), `SWAP_SUSPEND_GRACE_MS`
  (empty = loopd's `suspend_grace_ms`).
- `JARVIS_RUNTIME_CONFIG` (default
  `/home/agent/deploy/ai-agent-build/config/runtime.yaml`) — the engine's
  slot layout; the brain-slot pool is re-read from it every refresh pass
  (card lw-4).
- Runs on the host: it needs docker, nvidia-smi and the job store.

### Local-workers auto guard (card lw-5)

`cmd/resourced/guard.go` ticks every `GUARD_INTERVAL` (5 m) and reads the
job store's `local_workers_guard` setting (default **on**;
`false`/`off`/`0`/`no` disable it) and `local_workers`. The decision is
`internal/throughput.Decide` — a pure function of fixed samples:

- it looks at local rounds that finished in the last 30 min and ran
  alongside another round (needs at least 2 of them);
- the baseline is the median tok/s of measured 1-worker rounds over the
  last 7 days (needs at least 5 samples, else it skips);
- tok/s comes from one scrape of the brain's `/metrics` (the requests it
  retains, matched to each round's window) — a round the engine log does
  not cover is unmeasured and cannot trigger a drop;
- drop to 1 when the parallel rounds' **combined** tok/s (their output
  tokens over the span they covered) is under 115% of the baseline, or any
  single round is under 50% of it.

It then writes `local_workers = 1` and runs
`jarvis-discord notify "dropped to 1 local worker: <numbers>"`. **It never
raises the count** — raising it is the owner's call (the queue page switch
or `jarvis-jobs workers N`). A tick that fails is logged and waited out;
the guard is not a dependency of the swap window or the ledger.

## Data

- `~/.local/state/jarvis/swap-window.json` (window state; the dashboard
  reads it), `cap-measurements.json`, `resourced.log`.
- `~/.local/state/jarvis/swap-inflight.json` (`SWAP_JOURNAL_FILE`): the
  swap journal — `{op, reason, pid, started_at}` written before each
  `jarvis-swap` run and removed when it returns (success or failure).
  One present at startup means the previous process died mid-swap: before
  the first tick, under `swapMu`, resourced runs the idempotent
  `jarvis-swap in` (brain back, call engine / photo services stopped,
  maintain off, marker cleared), drops the voice lease and deadline, and
  publishes `window.closed` (close class `recovered`). Whatever wanted
  the window asks again (the call has already degraded, the game
  keepalive re-opens, the tick re-opens a capability window).
- Reads (pf-8): the dashboard's `~/.local/share/jarvis/settings.json`
  (`SETTINGS_FILE`) — `gpu_priority`, and since mu-8 the `users` override
  map; the file belongs to the dashboard, resourced never writes it.
- Reads (mu-8): the users store `~/.local/share/jarvis/users.json`
  (`JARVIS_USERS_FILE`, else `$JARVIS_DATA_DIR/users.json`) — owner
  records and per-user effective priority for the game-preempts-call
  gate; resourced never writes it. A corrupt file is an error the gate
  degrades on: the lookup falls back to neutral priority and no preempt
  right, so cross-user preemption is refused (the game waits) — same
  owner still preempts, and nothing fails the game.

## Deploy

    scripts/install_resourced.sh        # binary + unit + restart
    scripts/install_agent_run.sh        # installs jarvis-swap

The installer covers the binary only; `jarvis-swap` deploys separately
(2026-11-13: the old script rejected `--game`).

Ordering: the unit takes the broker URL from
`/home/agent/.config/jarvis/rabbitmq-host.env` via a plain
`EnvironmentFile=`, so that file must exist before the installer restarts
the unit — create it with `scripts/jarvis-rabbit-env` (needs the
`rabbitmq-jarvis` secret in the store; specs/rabbitmq.md).

## Verify live

    curl -s 172.17.0.1:9104/state | head -c 400
    # E1 (brain lease from real usage): the brain's standing lease is
    # the strata process's own memory — near 22000 MB while Strata runs:
    curl -s 172.17.0.1:9104/state | jq '.leases[] | select(.holder=="brain") | .vram_mb'
    curl -s 172.17.0.1:9104/state | jq .swap   # {"busy":false} between swaps
    grep "swap journal" ~/.local/state/jarvis/resourced.log | tail -n 3
    jarvis-swap status
    # loopd's model state (what the swap bracket polls): the host token
    # file is the one the loopd container mounts read-only at
    # /run/loopd/token — the path the script's SWAP_LOOPD_TOKEN_FILE
    # default names:
    curl -s -H "Authorization: Bearer $(cat /home/agent/.local/share/jarvis/secrets/loopd-token)" \
         127.0.0.1:9110/v1/models/brain/state
    tail -n 20 ~/.local/state/jarvis/resourced.log
    # vc-4: a call preempting a capability window, and a game ending a
    # call. Both need a live tenant above them, so they are checked from
    # the unit tests (TestVoicePreemptsCapabilityWindow,
    # TestGameStartEndsCall, TestVoicePreemptsRoundByYieldAsk) plus the
    # wired-up state below:
    systemctl show resourced -p Environment | tr ' ' '\n' | grep VOICE
    curl -s 172.17.0.1:9104/metrics | grep resourced_window_closes_total
    # pf-8: the priority list source is wired and read (one log line at
    # startup; a reorder on the dashboard's settings page shows up in the
    # next tick, no restart):
    systemctl show resourced -p Environment | tr ' ' '\n' | grep SETTINGS_FILE
    grep "gpu priority list source" ~/.local/state/jarvis/resourced.log | tail -n 1
    # mu-8: the cross-user preempt gate reads the users store fresh on
    # every check (no restart needed). A live check needs two users and a
    # real game/call; until then it is covered by the unit tests
    # (TestCanUserPreempt, TestWindowGamePreemptsPartnerCall,
    # TestWindowEqualPriorityNotPreempted):
    jarvis-users list

## Failure modes

- `/home/agent/.config/jarvis/rabbitmq-host.env` missing (the
  `rabbitmq-jarvis` secret not in the store yet, or the script never
  run) makes the unit fail to start on the plain `EnvironmentFile=` —
  the swap-window controller stays down until
  `scripts/jarvis-rabbit-env` has written the file and the unit is
  restarted. Deliberate fail-loud: a resourced without its broker URL
  cannot publish window events or read cap depths.
- Idle workers kept 8.7 GB of GPU leases after a window closed
  (2026-12-22): they were granted again after their idle unload, never
  unloaded a second time, and the close only revokes the
  `needs_brain_out` capabilities. The ledger totalled 31 GB on a 24 GB
  card. Fixed with `reclaim`; a worker image built before it ignores the
  field and keeps its lease, so rebuild the GPU worker images with
  resourced. If the ledger stays over 24 GB, look for `reclaim` in
  `/state` and the holder's image date.
- A stranded window left the brain down until its deadline (2026-11-06,
  11-07); stale queued messages burned a 2 h empty window (2026-11-12).
- Game black screen: the retry timer was never re-armed, so the brain kept
  the VRAM (2026-11-19, PR #267).
- The game detector matched a round's prompt text and stopped the brain in
  a loop (2026-11-19, PR #268).
- An unidentified caller started the engine mid-game (2026-11-19, noted in
  PR #267).
- A suspend 504 (a tick would not stop) aborts the swap with the brain
  still up — nothing is marked, no half-open window; the next tick
  retries.
- A resume failure leaves the window marker in place, so the next close
  retries the whole `in` — every step is idempotent, and a resume on a
  model that is not suspended answers 200.
- loopd down (connection failure, missing token file, or a 404 for the
  model id) means no loop parking: the swap runs the old path and
  agent-job rounds are still covered by the round guard (`out` aborts
  while a local round is in flight).
- A call's preemption is two brackets (close the photo window, open the
  voice one), so a call takes ~2 min of brain downtime from the trigger
  phrase instead of one — deliberate (card vc-4 words it as close-then-
  open) and the call's opening reply already promises a couple of minutes.
- A round asked to yield is CUT, not paused: its work is requeued and
  re-runs in a fresh conversation (`!fixnow` content would keep context —
  resourced does not write it). A round that ignores the signal (an old
  agent-run without the watcher) makes `out --voice` fail after
  `VOICE_YIELD_TRIES` asks and the call degrades to the LLM path.
- The game window's steady-state brain check probed the engine's bare root
  — llama.cpp answers 415 to it (Strata 401), so it always read "brain
  down" (fixed 2026-12-08: it probes the keyless /health on the BRAIN_URL
  base, default http://127.0.0.1:11434).
- A brain-slot lease outliving a crashed local round: the dispatcher
  recovers it on the next poll (`jarvis-jobs next` releases stale leases
  whose owner PID is gone — card lw-4). An unreadable runtime config
  unregisters the pool; clients fail open (the `local_workers` cap is
  the only gate) rather than wedging the queue.
- A deploy restarted resourced during `jarvis-swap out --voice`
  (2026-12-14 16:44): systemd killed the child after it had stopped the
  brain and armed a 90 min maintain, the call engine never came up and
  the box had no brain until a hand `DELETE /window/voice`. Now
  jarvis-deploy-apply waits for `swap.busy=false`, and a restart that
  still lands mid-swap (crash, hand restart) is recovered at startup
  from the swap journal. A recovery `in` that fails is logged; the
  watchdog maintain stays the failsafe.
- The voice call's deadline is in-memory: a resourced restart mid-call
  loses `voice_until`, and the tick then holds the window without a
  deadline (it never releases on its own) — the on-disk watchdog
  maintain (duration + 30, armed at open) stays the failsafe (vc-3).
