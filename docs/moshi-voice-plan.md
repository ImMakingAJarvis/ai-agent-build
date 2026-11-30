# Moshi voice-call engine — plan

Nathan's ask (Discord, 2026-11-29): "investigate using Moshi voice ai and
implement it as a conversational model for me to run on this" — where
"implement" means this plan plus the work items on the board (his call,
2026-11-29): the **ELR project**, under the ELR-1 epic, ELR-compatible
with the event-driven resource model — Moshi is a 4090 tenant with a GPU
lease and a resourced-managed window, like the photo services, not a side
channel.

- [ELR-138](http://111.1.2.222:8088/jarvis/browse/ELR-138) — server container + GPU lease
- [ELR-139](http://111.1.2.222:8088/jarvis/browse/ELR-139) — voice window on the resourced tick policy
- [ELR-140](http://111.1.2.222:8088/jarvis/browse/ELR-140) — MoshiBridge in the voice service
- [ELR-141](http://111.1.2.222:8088/jarvis/browse/ELR-141) — live verification + default decision

## Investigation (what Moshi is)

- Kyutai's **full-duplex speech-to-speech conversational model**: it
  listens and speaks at the same time — no turn-based STT → LLM → TTS
  pipeline. Audio streams in, audio streams out; ~160 ms model latency
  (80 ms Mimi frames). Interruptible mid-utterance, like a phone call.
- Architecture: a 7B-parameter temporal transformer over the Mimi neural
  audio codec (24 kHz, 12.5 fps). While talking, Moshi also emits text
  tokens of its "inner monologue" (what it intends to say) — the server
  ships those over the wire as a second channel.
- Weights: `kyutai/moshiko-pytorch-bf16` (Moshiko, male — the default,
  matches the Jarvis persona) or `kyutai/moshika-pytorch-bf16` (female),
  ~15 GB. Weights CC-BY 4.0, code MIT.
- Runs from PyPI: `moshi==0.2.13` (== repo HEAD as of 2026-11-29),
  `python -m moshi.server`. **torch must come from the cu124 wheel index**
  (plain pip pulls the CPU build and the 4090 goes unused). Python
  3.10–3.14.
- VRAM: bf16 ≈ 16–18 GB of the 4090's 24.5 GB. The brain holds ~18.5 GB,
  so Moshi runs only with the brain out — the voice swap window, exactly
  where engine-voice runs today. The two engines never coexist.
- Server protocol (WS `GET /api/chat`): the server first sends
  `b"\x00"`; then binary frames `b"\x01"`+opus (24 kHz mono, the sphn
  codec) **both ways**, and server→client `b"\x02"`+UTF-8
  (inner-monologue tokens). One conversation at a time (a server-side
  lock). No `/health` — a 200 on `/` (the static web UI) after model load
  + warmup is the readiness signal. The web client (dist.tgz from
  `kyutai/moshi-artifacts`) is served on the same port — a usable browser
  test client and the bridge's reference implementation.

## Why it fits this stack

- Today's call: faster-whisper STT → engine-voice 27B turn → edge-tts.
  Turn-based, seconds per turn, no barge-in, assembled-sounding.
- Moshi: continuous, barge-in, ~160 ms, a real conversational model.
- It reuses machinery the stack already has: the voice swap window
  (resourced, `172.17.0.1:9104`), the GPU ledger/lease, the game watchdog
  (a game beats Moshi for the 4090), the voice service's session state
  machine (trigger phrase, goodbye, −40 dBFS addressed gating, 5-min
  idle / 60-min max), and the **unchanged `/voice/ws` client protocol**
  (16 kHz PCM in, 24 kHz PCM out) — browser/HA clients need no change.
- Whisper stays the supervisor: it still detects the trigger and goodbye
  phrases and does the gating; Moshi replaces only the per-turn engine.

## ELR-compatible design

Moshi is another tenant of the 4090 in the resource model
(docs/event-driven.md), with the same rules the photo services follow:

- **GPU lease.** A voice window takes a GPU lease from the resourced
  ledger, the same way a capability worker does. A game start revokes it
  (game watchdog wins, plan §3.6 rule 2): the call ends, the window
  closes, the 4090 is released for the game — the same cut path that
  applies to a local round. A desktop stream (Sunshine) takes no action.
- **Window policy.** The resourced window controller — not a round, not a
  manual `jarvis-swap out` — opens a `for:["voice"]` window while a call
  session is active and closes it (brain back) when the session drains:
  goodbye phrase, idle timeout, or max. The 2 h watchdog-maintain window
  re-arms it, as today. Photo and voice windows never overlap (one 4090).
- **Engine switch.** `VOICE_CALL_ENGINE` (moshi | brain; default moshi)
  in `~/.config/jarvis/local.env`, read by **both** `scripts/jarvis-swap`
  and the voice service — one file switches both sides of the window.
  `brain` keeps engine-voice (:11436) as the rollback path.
- **Bridge.** A new `MoshiBridge` in the voice service speaks the
  `/api/chat` protocol (sphn codec — the same path as Moshi's own server —
  the `\x00`/`\x01`/`\x02` framing) and adapts the existing `/voice/ws`
  PCM to it (16→24 kHz linear resample per frame). Audio turns become
  "live": no STT/LLM/TTS per turn. The text satellite paths (HA, Discord)
  keep the LLM (iGPU fallback) — Moshi is audio-only. Moshi dying
  mid-call degrades the session to the normal routing with a status line;
  the next window retries.
- **Readouts.** `jarvis-stack-status` gains a moshi line (container,
  :8124, selected engine); the window state already shows the voice
  window's tenant. The inner-monologue tokens (`\x02`) are logged per
  frame — free observability of what the model intends to say.

## Container

- Image `jarvis/moshi:local`: `nvidia/cuda:12.4.1-cudnn-runtime-ubuntu22.04`,
  torch 2.7.1 (cu124 index) + moshi 0.2.13 (PyPI).
- `python -m moshi.server --host 0.0.0.0 --port 8998 --hf-repo
  ${HF_REPO:-kyutai/moshiko-pytorch-bf16}` — HF_REPO switches voices.
  Host port **8124** (verified free 2026-11-29); shm 8 GB; compose
  profile `voice` — it never starts on its own.
- Model + web UI download into the `/opt/jarvis-moshi/hf` volume on first
  start; the first window pays for the download, later ones only for the
  load. ELR-138 prefetches them **outside** a window so the first real
  call never races the window budget.

## Work items (ELR project, epic ELR-1)

- **ELR-138 — server container + GPU lease.** Verify the drafted
  Dockerfile + compose service, build the image (cuda smoke test),
  prefetch the model + web UI, `specs/moshi.md`, register the window's
  GPU lease with resourced + the game-revoke path.
- **ELR-139 — voice window on the tick policy.** The window opens/closes
  on the resourced tick policy from the session state (active → open;
  drained/idle/max → close, brain back); `VOICE_CALL_ENGINE` in
  jarvis-swap; readiness poll (GET `/` until 2xx, 20-min first-window
  budget); the stack-status line; `engine=brain` regression dry-run.
- **ELR-140 — MoshiBridge.** sphn in the voice image; the bridge class
  (`\x00`/`\x01`/`\x02` framing, no second `/api/chat` while one is
  open); "live" turns with whisper as supervisor; iGPU text fallback;
  mid-call degradation; `voice_session_test.py` moshi branch (synthetic
  in-container round trip); `docs/voice-call.md` "Moshi mode" section.
- **ELR-141 — live verification.** A real call with Nathan in the first
  window: latency/echo/barge-in/long-turn; the game watchdog preempting
  an in-flight window; the text fallback; then the decision on the
  `VOICE_CALL_ENGINE` default, recorded on the item.

Acceptance criteria live in each item's description on the board.

## Already drafted (working tree, uncommitted — verify, don't rebuild)

From the investigation round (chat-1796007859-2e29, 2026-11-29):
`docker/moshi/Dockerfile`, the `moshi` service in `docker-compose.yml`,
the jarvis-swap engine-selection edits (bash -n clean), the
`VOICE_CALL_ENGINE` config block in `scripts/voice_service.py`, and a
build of `jarvis/moshi:local` started in the background (check
`docker images` before rebuilding). Nothing is committed; ELR-138/139/140
own verifying and shipping it in their PRs.

## Open risks

- **First window** (mitigated by the ELR-138 prefetch): model + web-UI
  download inside a window could eat the budget — the prefetch removes it.
- **No `/health`**: the readiness poll must not count the pre-load 404 —
  it polls `GET /` for 2xx only, with the load budget as a hard timeout.
- **One conversation at a time**: a second `/api/chat` while one is open
  would hang on the server lock — the bridge holds at most one.
- **Echo**: Moshi's web client does in-browser echo cancellation; the
  speakerphone `/voice` page is a known rough edge — ELR-141 measures it
  on the real call.
- **VRAM headroom**: the iGPU engine is a separate GPU (Vulkan) and the
  host-side whisper is CPU — nothing else holds the 4090 during a voice
  window; the game watchdog is the only preemption.
