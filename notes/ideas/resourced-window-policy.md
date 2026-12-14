# resourced-window-policy — how the tick arbitrates the 4090, and what the voice window leaves open

Think job 2026-12-02. Sources: `cmd/resourced/window.go` + `stream.go`,
`internal/resources/window.go` (DecideWindow), `scripts/jarvis-swap`,
`scripts/voice_service.py`, `docs/voice-call.md`, `docs/moshi-voice-plan.md`.
Build status (image gone, bridge missing, `VOICE_CALL_ENGINE` stopgap) is
already in `notes/ideas/moshi-voice-readout.md` — this note is the
arbitration side only.

## How the decision actually happens

Three tenants, three paths, one lock, one state file:

- **Photo** = the 30 s tick (`windowController.tick`): cap-queue depth
  (ready + unacked via mgmt API) → pure `DecideWindow` → open when work
  is queued and no local round runs (rule 3); close on drained (≥2 min
  old) / 20-min brain-wait / 2 h max.
- **Voice** = the voice service POSTs/DELETEs `/window/voice` on trigger
  phrase / goodbye → `AcquireForVoice`/`ReleaseFromVoice`. The tick does
  NOT decide voice windows — it only *holds* an open one (early return,
  `for:["voice"]`, window.go:455).
- **Game** = the stream watcher's `AcquireForGame` + a 5 s keepalive, plus
  a GPU hold, lease revocation and a round cut when a local round runs.

All `jarvis-swap` calls serialize on `swapMu`; `swap-window.json` is the
single source of truth, and jarvis-swap's own owner-check makes the
check-then-swap safe. "Tick" is really a 30 s poll — the three paths race
on the wall clock, not inside one decision.

## Photo + voice + game in the same tick

Whoever's `out` runs first owns the window; the losers converge:

- **Game first**: photo work stays queued (tick sees a tenant window →
  "held for the active game"); the call degrades to the iGPU fallback
  (409 from `AcquireForVoice`).
- **Photo first**: the game keepalive converts the window within ~5 s
  (script stops art/bench, re-arms maintain, rewrites the marker); in
  flight photo drains via the lease-revocation path (task-26, no lost
  messages); the call degrades.
- **Voice first**: the game converts within ~5 s (script stops
  engine-voice/moshi); the call degrades mid-session.

No double-tenancy is possible: a second `out` for a different tenant
aborts (voice) or converts (game only), and the brain stops exactly once.
Worst case is ~5 s + conversion with the wrong tenant briefly loaded.

## The ordering rules the code encodes

1. **Game preempts everything** — it is the only tenant that converts an
   open window (photo *and* voice — the conversion path stops
   `jarvis-engine-voice` and `jarvis-moshi` explicitly) and the only one
   that cuts a running local round.
2. **A running local round blocks photo** (rule 3) **and voice** (round
   guard → degrade); only the game beats the round.
3. **Photo vs voice is first-come, first-served, no stealing**: voice
   degrades (409), photo waits (tick early return). Photo work is
   retriable (it is queued); the voice call's quality degrades for the
   session.
4. **The watchdog maintain deadline (4 h) is the hard backstop for all
   three** — the game keepalive re-arms it for the life of the game;
   photo and voice rely on the one-shot deadline.

## Gaps to close before the voice window goes live

- **G1 — wedged voice window → watchdog re-arms the brain under loaded
  Moshi.** Triggers: the voice service dies mid-call, or the one-shot
  release (`_release_window`) fails (resourced down at the goodbye).
  Nobody closes the window; at the 4 h deadline the watchdog starts the
  brain while Moshi still holds 16–18 GB of the 24.5 GB → the brain
  loads CPU-offloaded (~1–2 t/s) or OOMs, Moshi keeps running as a zombie
  tenant, and the photo queue waits behind the stale marker. The game
  path has two protections voice lacks: a keepalive that re-arms the
  deadline, and a stream-end closer + sweeper.
- **G2 — the stale tenant marker is never cleared by the tick.** The
  game/voice early return skips `DecideWindow`'s self-healing (stale
  close, drained close) entirely. A `for:["voice"]` marker outlives its
  owner indefinitely; capability markers self-heal, tenant markers do
  not. Same class as the 2026-11-06/07 stranded-window incidents.
- **G3 — the ledger knows nothing about the voice window.** The GPU hold
  (`SetStreamActive`) is game-only, so a gpu-placement worker (llm.small)
  can be granted into the ~6–8 GB headroom beside Moshi — unmanaged
  co-tenancy with a 160 ms-latency model.
- **G4 — doc drift.** `docs/voice-call.md` says the voice maintain window
  is 2 h; the actual path (`AcquireForVoice` → `out --voice`, no
  `--maintain`) gets the 4 h default. The failure-mode math in the doc
  depends on the number. Also undocumented: the game converts a voice
  window in place.

## Options / next steps

1. **Voice keepalive in resourced** (mirror of the game keepalive,
   stream.go:360): while a voice window is open, probe the voice service
   (`GET /voice/session`, 127.0.0.1:8100) every 30 s; re-arm maintain
   while the session is active; close (`ReleaseFromVoice`) when the
   session is idle or the service is unreachable for N minutes; close if
   the brain is up under a voice window. Fixes G1 + G2 from the
   controller side; testable with the existing fake SwapRunner harness.
2. **Tenant-aware watchdog backstop** (defense in depth, for when
   resourced itself is dead): before restarting the brain at the
   maintain deadline, `jarvis-watchdog` reads `swap-window.json` and
   stops the window's tenant containers (moshi/engine-voice/art/bench).
   Also protects the *game* window: if resourced dies mid-game, the 4 h
   deadline fires under the game's VRAM today — same failure.
3. **Ledger voice hold** (G3): set the tenant hold while a voice window
   is open so no GPU grants land beside Moshi. Small change; or document
   the co-scheduling as accepted.
4. **Policy decision (Nathan's call)**: photo vs voice is FCFS — a live
   human on a call loses to queued photo work (or to an in-flight photo
   window) and degrades to the 3B iGPU. Option: let voice convert a
   photo window (stop art/bench, start the engine, rewrite the marker;
   in-flight photos drain, the rest is still in the AMQP queue).
   Otherwise the status quo should be written down as the rule.
5. **Doc fix** (G4): 2 h → 4 h in `docs/voice-call.md`; add the
   game-converts-voice behavior to its failure-mode section.

## Recommendation

Do 1 + 2 before the first live Moshi call (ELR-141) — they are the
wedged-window paths the game era already paid for (11-04, 11-06/07,
11-19 were all this mechanism). 3 is cheap, bundle it. 4 is Nathan's
call (default: keep FCFS, document it); 5 is a doc fix. None of this
blocks ELR-138 (image + prefetch) or ELR-140 (bridge) — it is
window-lifecycle work in resourced + watchdog that can run in parallel
with the ELR series.
