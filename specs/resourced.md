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
---

## Purpose

- **Ledger**: the brain's standing GPU lease (measured live from
  nvidia-smi) plus worker leases. `POST /lease` grants when it fits,
  queues FIFO when it might, denies with a reason when it never will.
  The voice window holds its own GPU lease (moshi's ~17.5 GB footprint,
  ELR-138) — registered when the window opens, released when it closes;
  the game's revocation path takes it as well.
- **Window controller** (EVB-27, 30 s tick): opens a swap window when
  `needs_brain_out` work is queued and no local round runs, drains it,
  closes it (brain back) on drain / `MAX_WINDOW` / `MAX_BRAIN_WAIT`.
- **Game watchdog**: a Steam game revokes GPU leases and swaps the brain
  out; a Sunshine desktop stream does not.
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

## Interfaces

- `POST /lease`, `DELETE /lease/<id>`, `GET /state`, `GET /healthz`,
  `GET /metrics`, `POST /measure`, `POST/DELETE /window/voice`.
- Lease requests and voice windows carry an `owner` field (multi-user
  Jarvis, card mu-4): `POST /lease` accepts `{holder, owner, ...}`,
  `POST /window/voice` reads the owner from the `X-Owner` header
  (default `nathan`). The ledger records the owner on each lease;
  `GET /state` returns leases with their owner, and the window state
  includes the owner of the active window.
- `jarvis-swap out --for <caps> | --game | --voice`, `in`, `status`,
  `handoff`. Only resourced calls `out` between rounds. The bracket
  parks the loop's model through loopd (docs/runtime/suspend.md):
  `out` calls `POST /v1/models/brain/suspend` before `docker stop`
  (grace 0 for `--game`), and `in` calls
  `POST /v1/models/brain/resume` once the brain is serving — after
  `/health` answers 200 plus the API check on the start path, after
  the `brain_up` check when it is already serving.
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

## Configuration

- Unit env (`systemd/resourced.service`): `LISTEN_ADDR`, `RABBITMQ_URL`,
  `CAPABILITIES_FILE`, `SETTINGS_FILE` (pf-8: the dashboard's settings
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
  `VOICE_YIELD_WAIT` (5s) — the vc-4 preemption knobs.
- `jarvis-swap` env: `SWAP_LOOPD_URL` (default `http://127.0.0.1:9110`),
  `SWAP_LOOPD_TOKEN_FILE` (default `/run/loopd/token`),
  `SWAP_BRAIN_MODEL_ID` (default `brain`), `SWAP_SUSPEND_GRACE_MS`
  (empty = loopd's `suspend_grace_ms`).
- Runs on the host: it needs docker, nvidia-smi and the job store.

## Data

- `~/.local/state/jarvis/swap-window.json` (window state; the dashboard
  reads it), `cap-measurements.json`, `resourced.log`.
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

## Verify live

    curl -s 172.17.0.1:9104/state | head -c 400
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
