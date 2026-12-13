# VoiceChat call engine: a dedicated, top-priority call on the 4090

Nathan (voice, 2026-12-12): try NVIDIA's NemotronLabs VoiceChat (11B,
open-weight, full-duplex speech-to-speech, with tool calling) as the
engine for a **dedicated call** — not the Discord/chat bot. Starting a
call is a request on its own queue; it takes the 4090 lease at the
**highest priority** (the brain swaps out, and nothing else may swap the
call out), for a **time limit Nathan sets**, with safeguards so a stuck
call can never strand the brain. Its only tool is "pass this to the
brain", so its weak tool-argument accuracy matters little.

Written against origin/main 42014cb. Separate from the LiveKit and
plan-flow plans.

## What exists on main (reuse, don't rebuild)

- **Voice swap window**: `resourced` `POST/DELETE /window/voice` →
  `AcquireForVoice` / `ReleaseFromVoice` (`cmd/resourced/window.go`),
  `jarvis-swap out --voice`, GPU lease in the ledger, 2 h watchdog
  maintain failsafe (docs/voice-call.md).
- **Engine switch**: `VOICE_CALL_ENGINE` (`moshi` | `brain`) read by both
  `scripts/jarvis-swap` and `scripts/voice_service.py`; the `moshi`
  compose service (profile `voice`, port 8124); `MoshiBridge` in the
  voice service adapting `/voice/ws` PCM to the engine's protocol.
- **Session state machine**: trigger/goodbye phrases, addressed gating,
  5-min idle, `VOICE_SESSION_MAX_S` (3600) hard cap.

## Gaps

1. No VoiceChat server. Runtime unknown on a 4090: the FP8 build
   (NVIDIA TensorRT-Model-Connect PR #1944, ~12.4 GB estimated) or the
   community NVFP4+FP8 checkpoint (~9.6 GB). No 4090 report exists. The
   license may be research-only.
2. No `voicechat` engine option or bridge.
3. **Priority**: today a call *refuses* a window owned by another tenant
   (photo/capability) and degrades. Nathan wants the call to win: preempt
   capability windows and local rounds.
4. **Time limit**: the call length is a fixed env (60 min); no per-call
   duration, no extend, and the failsafe is a fixed 2 h.
5. **Start interface**: a call starts only by trigger phrase; no
   "Start call (N minutes)" button.
6. The one tool: `send_to_brain(text)`.

## Decisions

- Priority order for the 4090 (Nathan, 2026-12-12): **game > call >
  photo/capability windows > local rounds > chat on the brain**. A game
  start ends a call with a spoken notice ("a game started, I have to
  hang up"); chat falls back to the iGPU engine during a call, as today.
- The order is not hard-coded for good: the settings page gets a GPU
  priority list (drag to reorder, mark a tenant "locked" = cannot be
  preempted) — plan-flow cards pf-7/pf-8. vc-4 implements the default
  order above and reads the settings list once pf-8 has landed.
- Call duration: default 60 min, max 240 min, set per call; extend in
  15-min steps; the watchdog maintain is always duration + 30 min.

## Jobs

| id | driver | depends | what |
|---|---|---|---|
| vc-1 | sonnet | – | spike: serve VoiceChat on the 4090 (FP8), measure, license |
| vc-2 | sonnet | vc-1 | `voicechat` compose service + spec + registry entry |
| vc-3 | local | – | resourced: per-call duration, extend, expiry, failsafe = duration+30m |
| vc-4 | sonnet | vc-3 | resourced: the call preempts capability windows and local rounds |
| vc-5 | sonnet | vc-2 | voice service: `VOICE_CALL_ENGINE=voicechat`, VoiceChatBridge, `send_to_brain` tool |
| vc-6 | local | vc-3 | "Start call" UI with duration + call request endpoint |
| vc-7 | sonnet | vc-4,vc-5,vc-6 | live verification with Nathan + docs |

Every card: read the spec of each service you touch first (`specs/`),
update it in the same PR, `go test ./...` passes, one PR per card. Never
leave the brain down: any manual `jarvis-swap out` you run in a test must
be followed by `jarvis-swap in` and a brain health check.

---

### vc-1 — spike: serve VoiceChat on the 4090 (driver: sonnet)

No production change. Output: `docs/voicechat-spike.md` (one PR).
1. Read the license on the Hugging Face repo
   `nvidia/NVIDIA-NemotronLabs-VoiceChat-11B` (file and card). Record it.
   If it forbids personal non-commercial use, stop and report.
2. Find the serving path that fits 24 GB, in this order: (a) NVIDIA
   NeMo-Speech.cpp with VoiceChat support (PR #21 on
   github.com/NVIDIA/NeMo-Speech.cpp — model conversion, quantization
   profiles, CUDA/Docker build presets; the llama.cpp-style route, try a
   Q8 then a Q4-class profile); (b) NVIDIA TensorRT-Model-Connect with FP8
   thinker quantization (PR #1944); (c) the `dabsLabs/NVIDIA-NemotronLabs-VoiceChat-11B-NVFP4` checkpoint,
   (d) bf16 with offload. Unsloth has no VoiceChat quants (checked 2026-12-12) and llama.cpp GGUF does not cover this hybrid Mamba/Transformer speech model, so do not spend time there. Record which server exposes a streaming audio
   API (WebSocket/WebRTC), its protocol, and how tools are declared.
3. Run it inside a voice window: `jarvis-swap out --voice` with
   `VOICE_CALL_ENGINE=brain` (so nothing else starts), run the server in
   a throwaway container, measure peak VRAM, real-time factor, first-audio
   latency, and one tool call with a single tool
   `send_to_brain(text: string)`. Then `jarvis-swap in` and confirm the
   brain is healthy.
4. Doc: chosen runtime, image base, exact commands, VRAM, RTF, protocol
   summary, go/no-go. If no-go, say why; vc-2/vc-5 then stay parked.

### vc-2 — `voicechat` service (driver: sonnet)

Files: `docker/voicechat/Dockerfile`, `docker-compose.yml`, new
`specs/voicechat.md`, `config/models.yaml`, `scripts/jarvis-swap`.
Follow the `moshi` service exactly: compose profile `voice`, never
starts on its own, a free host port (check `docs/services.md`; 8125 if
free), weights in `/opt/jarvis-voicechat/hf`, prefetch outside a window.
`jarvis-swap`: `VOICE_CALL_ENGINE=voicechat` starts this service in the
voice window and polls its readiness the way it does for moshi; the
stack-status line gains a voicechat line. Registry: add
`voicechat-11b` (`enabled: true`, roles `[executor]`, capability
`voice-call`, location gpu) so it shows in the model list.
Check: `go test ./specs/ ./internal/registry/`; `bash -n scripts/jarvis-swap`.

### vc-3 — per-call duration and failsafe

Files: `cmd/resourced/main.go`, `cmd/resourced/window.go` (+ tests),
`specs/resourced.md`, `docs/voice-call.md`.
1. `POST /window/voice` accepts JSON `{"reason": "...", "minutes": N}`.
   Missing → 60. Clamp to 5..240. Store `voiceUntil = now + N min` on the
   window controller.
2. New `POST /window/voice/extend` `{"minutes": 15}` → `voiceUntil +=
   minutes`, total clamped to 240 min from the call start. Returns
   `{"until": "<RFC3339>"}`.
3. `GET /window` (or the existing window state endpoint) shows
   `voice_until`.
4. The 30 s tick: if a voice window is open and `now > voiceUntil`, call
   `ReleaseFromVoice(ctx, "call time limit reached")`.
5. When the voice window opens, the watchdog maintain window is set to
   `minutes + 30` (find where the 2 h maintain is set and make it take a
   duration).
6. Tests (table-driven, fake swap/clock): default 60, clamp low/high,
   extend adds and clamps, tick past `voiceUntil` releases, maintain gets
   duration + 30.
Check: `go test ./cmd/resourced/ ./specs/`.

### vc-4 — the call preempts (driver: sonnet)

Files: `cmd/resourced/window.go` (+ tests), `scripts/jarvis-swap` if
needed, `specs/resourced.md`, `docs/voice-call.md`.
Today `AcquireForVoice` returns an error when the window is open for
another tenant. Change: if the window is open for photo/capability
(never a game — a game always wins), revoke those leases the
same way the game path does (publish lease-revoked events so the
capability workers stop and requeue their work), close that window,
then open the voice window. A local agent round holding the brain is
asked to yield (the loopd/agent-run yield path — find it via
`jarvis-jobs yield` and the round guard in `jarvis-swap`) instead of the
swap waiting for the round to finish; the round resumes after the call.
Nothing may close a voice window except: the call ending, the time
limit (vc-3), the watchdog maintain, or a game. When a game ends a call,
the voice service says a short goodbye ("a game started, I have to hang
up") before the swap.
Put the order in one function `tenantRank(tenant string) int` (game 0,
voice 1, photo/capability 2, round 3) so pf-8 can replace it with the
settings list.
Tests: capability window → voice preempts and its lease is revoked;
game window → voice refused; game start during a call → call released.
Check: `go test ./cmd/resourced/ ./specs/`.

### vc-5 — VoiceChat bridge and the one tool (driver: sonnet)

Files: `scripts/voice_service.py`, `scripts/voice_session_test.py`,
`specs/voice.md`, `docs/voice-call.md`, `docker/voice/Dockerfile` if a
codec dependency is needed.
- `VOICE_CALL_ENGINE` accepts `voicechat`. Add `VoiceChatBridge` next to
  `MoshiBridge` with the same interface, speaking the protocol vc-1
  documented, adapting `/voice/ws` PCM (16 kHz in, 24 kHz out).
- Declare exactly one tool to VoiceChat: `send_to_brain(text: string)`
  — "pass Nathan's request to Jarvis's main brain; use it for anything
  you can't answer in conversation (scheduling, looking things up,
  building)". Handler: run it asynchronously — never block the audio —
  through the existing tool loop (`ask_chat` with the normal tools,
  iGPU fallback during the call), then speak back a short result line
  when it returns ("Done — scheduled job X").
- Whisper stays the supervisor (trigger/goodbye/gating), as for moshi.
- Mid-call engine death → degrade to the normal path, like moshi.
- `voice_session_test.py`: a `voicechat` branch mirroring the moshi one.
Check: `python3 -m py_compile scripts/voice_service.py`; the test's
voicechat branch passes on the box.

### vc-6 — "Start call" interface

Files: `scripts/voice_service.py`, `scripts/voice_chat.html` (or the PWA
under `/app/`), `specs/voice.md`.
1. `POST /voice/session/start` `{"minutes": N, "engine": "voicechat"}`
   (same auth as `/chat`): starts a session as the trigger phrase does,
   passing `minutes` to `POST /window/voice`. `POST /voice/session/extend`
   `{"minutes": 15}` → resourced extend. `POST /voice/session/end`.
2. `GET /voice/session` adds `until` and `minutes_left`.
3. Page: a "Start call" button with a minutes picker (15/30/60/120/240,
   default 60), a status line (opening → active, minutes left), "+15 min"
   and "End call" buttons. Opening takes 1–3 min: show "swapping models…".
Check: `python3 -m py_compile scripts/voice_service.py`;
`curl -sk -XPOST https://localhost:8443/voice/session/start -d
'{"minutes":5}'` then `/voice/session` shows `until`, then end it.

### vc-7 — live verification (driver: sonnet)

With Nathan: start a 15-min call from the page while a photo job and a
local round are queued. Confirm: the call preempts both, latency and
barge-in feel, one `send_to_brain` request ("schedule a test job called
voicechat smoke test" — then `jarvis-jobs skip` it), "+15 min" works,
the time limit ends the call and the brain comes back healthy, the
preempted work resumes. Record results and the default-engine decision
in `docs/voice-call.md`.
