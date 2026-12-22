---
id: voice
name: Voice service (jarvis-voice)
summary: STT → brain → TTS pipeline, the browser voice chat and the Jarvis Chat PWA, the HA voice integration endpoint.
group: face
kind: container
status: active
compose: [voice]
binaries: [scripts/voice_service.py, scripts/gen_voice_cert.sh, scripts/livekit.html]
ports: ["8100 (LAN, HTTP — HA integration)", "8443 (LAN, HTTPS — browser mic, PWA /app/)"]
health: http://voice:8100/health
docs: [docs/mobile-chat-app.md, docs/voice-call.md, docs/livekit-voice.md, docs/services.md]
depends_on:
  - to: engine
    why: "conversation replies (OLLAMA_URL)"
  - to: engine-igpu
    why: "fallback replies while a job is running"
  - to: loopd
    why: "brain-route turns go to the runtime's POST /v1/chat first (RUNTIME_URL), engine id_slot call as fallback (card m5-5m)"
  - to: memory
    why: "search_jobs tool"
  - to: jarvis-jobs
    why: "schedule_job tool and the worker-busy signal (job store mount)"
  - to: home-assistant
    why: "the jarvis_voice HA integration posts here"
  - to: engine-voice
    why: "conversational model during a voice call window (VOICE_CALL_ENGINE=brain)"
  - to: moshi
    why: "live audio bridge (MoshiBridge) during a voice call window (VOICE_CALL_ENGINE=moshi)"
  - to: voicechat
    why: "live audio bridge (VoiceChatBridge) during a voice call window (VOICE_CALL_ENGINE=voicechat)"
  - to: resourced
    why: "voice-call window open/close (POST/DELETE /window/voice)"
  - to: livekit
    why: "the /livekit/ page's room server: this service mints its room-join tokens with the shared LIVEKIT_API_KEY/LIVEKIT_API_SECRET, and the browser connects to livekit over the wss proxy"
---

## Purpose

FastAPI service: faster-whisper (small) STT, the brain (persona
`JARVIS_VOICE`, default `jarvis`), edge-tts TTS. Serves the browser voice
chat (`/voice/chat`), the mobile PWA (`/app/`), text chat (`/chat`) and the
HA integration endpoints. Brain tools: `schedule_job`, `search_jobs`. Owns
the voice-call session state machine (docs/voice-call.md). Conversation
history sent to the model is trimmed to the last `MAX_HISTORY = 10`
exchanges (20 → 10 in imp-20261212-bca0e7, latency map #4: a shorter
prefix costs less on a cold engine).

## Interfaces

- `GET /health`, `GET /models`, `POST /stt`, `POST /tts`, `POST /voice`,
  `POST /voice/json`, `POST /chat`, `WS /voice/ws`, `/voice/chat`, `/app/`.
- LiveKit browser voice (card livekit-6): `GET /livekit/` (also `/livekit`)
  serves `scripts/livekit.html` — a "Talk to Jarvis" page that fetches a
  token, connects to the LiveKit server over WebRTC (`wss` via the
  livekit-proxy terminator), enables the mic, attaches remote audio tracks
  to hidden `<audio autoplay>` elements, shows connected / agent-speaking
  state and renders transcript data messages if the room sends any; "Hang
  up" disconnects. Talk first opens the voice window
  (`POST /voice/session/start` `{"minutes": 60, "engine": "brain"}`; a 409
  joins the running call), shows "Swapping the brain out…" while it polls
  `GET /voice/session` until `state` is `active` (up to 6 min; `idle` or
  an unreachable endpoint → it connects to the brain as it is), then
  connects; while connected it pings `/voice/session/touch` every 60 s;
  Hang up, a disconnect after joining, or closing the tab ends the window.
  A failed connect keeps the window open for a retry. `GET /livekit/token?identity=<id>` mints the room-join
  JWT (`livekit-api` `AccessToken`, grants `room="jarvis", room_join=True`,
  1 h TTL, default publish/subscribe) and returns
  `{"token": <jwt>, "url": LIVEKIT_PUBLIC_URL}`. The page is auth-exempt
  (like `/voice/chat`); the token endpoint rides the app-level Basic auth
  exactly like `/chat`. Missing `LIVEKIT_API_KEY`/`LIVEKIT_API_SECRET` (or
  the `livekit-api` package) → 503.
- Call-mode session (docs/voice-call.md): `GET /voice/session`,
  `POST /voice/session/force-end`, and `POST /voice/session/preempt`
  (card vc-4 — resourced calls it when a game takes the call's window; it
  speaks its goodbye into the live call through the bridge's sinks
  (`Bridge.push_audio`) and ends the session). Body `{"reason", "notice"}`
  (mu-8): when resourced sends a `notice` ("<display name> started a
  game; your call ended" — the game preempts only per-user now, so the
  call hears who took the GPU), the service speaks it in place of the
  canned `CALL_PREEMPTED_REPLY`; empty or absent falls back to the canned
  line.
- Call control (card vc-6, same Basic auth as `/chat`, off in production):
  `POST /voice/session/start` `{"minutes": N, "engine": "voicechat"}` —
  starts a call as the trigger phrase does, with the time limit (clamped
  5..240, default 60) and an optional engine override (`moshi`|`voicechat`|
  `brain`; unset = `VOICE_CALL_ENGINE`); 409 when a call is already
  running. `POST /voice/session/extend` `{"minutes": 15}` — adds time to
  the running call (local deadline + resourced's `POST
  /window/voice/extend`, best effort; capped at 240 total).
  `POST /voice/session/end` — ends the call (`/voice/session/force-end`
  stays as an alias). `POST /voice/session/touch` — marks the running
  call addressed now (resets the idle watchdog; 409 with no call): the
  LiveKit page's keepalive, since LiveKit speech never passes through the
  session. `GET /voice/session` adds `engine`, and while a
  call runs `call_minutes`, `until` (RFC3339) and `minutes_left`. The
  `/voice/chat` page has the Start-call panel: minutes picker
  (15/30/60/120/240, default 60), status line ("swapping models…" while
  opening, minutes left while active), "+15 min" and "End call" buttons.
- OpenAI-compatible audio endpoints (card livekit-1, for the LiveKit
  agent's stock `openai` STT/TTS plugins): `POST /v1/audio/transcriptions`
  (multipart `file` — any format `ensure_wav` accepts; `model`/`language`
  accepted and ignored; JSON `{"text": ...}` out) and `POST
  /v1/audio/speech` (JSON body `input` required, `voice`/`model`/
  `response_format` accepted; `synthesize()` produces MP3 so the body is
  always `audio/mpeg` regardless of `response_format`). Both alias the
  same `transcribe()`/`synthesize()` as `/stt` and `/tts` and ride the
  app-level Basic auth (`require_auth`). Tests:
  `scripts/test_voice_openai_compat.py`.
- `GET /tools`, `POST /tools/{name}` — the LiveKit agent's tool surface
  (card livekit-2): `GET /tools` returns `VOICE_TOOLS` as-is;
  `POST /tools/{name}` takes the tool's arguments as a JSON body and runs
  the `TOOL_RUNNERS` handler (`schedule_job` / `search_jobs`) →
  `{"result": ...}`; unknown name → 404 `{"error": "unknown tool"}`.
  Same Basic auth as `/chat` (app-level dependency).
- The reply text also rides in the `X-Reply` header (control characters
  collapsed — a newline there once aborted every response, 2026-10-27).
- `WS /voice/ws` streams: the reply's LLM round runs with `stream: true`
  and each completed sentence is synthesized (edge-tts) and sent as one
  small WAV binary frame as soon as it is done — first audio lands after
  the first sentence, not after the whole pipeline (2026-11-26).
- `POST /voice/json` with request header `X-Audio: 0` returns a JSON body
  (`transcript`, `reply`, `session`, `elapsed`) and skips the edge-tts
  synthesis — the HA satellite sends it (it reads only `X-Reply` and speaks
  with HA's own TTS). No/other header keeps the old audio body.

## Configuration

- Compose env: `OLLAMA_URL` (the Strata brain, `http://jarvis-engine:8080`;
  voice_service.py sends its Bearer key on /v1/*), `ENGINE_AUTH_FILE`
  (the key, mounted at `/opt/strata-key/strata-api-key` — host
  `/var/lib/jarvis/engine`, ro), `FALLBACK_OLLAMA_URL`, `FALLBACK_MODEL`,
  `MEMORY_URL`, `WHISPER_MODEL`, `JARVIS_VOICE`, `LISTEN_PORT`.
- `VOICE_CALL_ENGINE` (moshi|voicechat|brain, default moshi), `MOSHI_URL`
  (default `http://moshi:8998`), `VOICECHAT_URL` (default
  `http://voicechat:8125`), `VOICECHAT_API_KEY` (optional bearer, name
  only) and `VOICECHAT_INSTRUCTIONS` (persona override) — the voice-call
  engine and the bridge targets; from `local.env` (shared with
  `scripts/jarvis-swap`).
- `CHAT_SLOT_ID` (optional, unset in the container): the llama.cpp slot
  every brain chat body is pinned to — `chat_payload` sends it as
  `id_slot`, default 0 (ELR-122).
- `RUNTIME_URL` (compose: `http://jarvis-loopd:9110`) and
  `RUNTIME_TOKEN_FILE` (compose: `/run/secrets/loopd-token`, bind-mounted
  ro from `~/.local/share/jarvis/secrets/loopd-token`): when set, brain
  route turns go first to the loop runtime's `POST /v1/chat` at voice
  priority (`class: "voice"`, stream off, token read at call time); any
  failure — connection error, timeout, non-200, no choices — falls back
  to the engine's `id_slot` call unchanged (card m5-5m). The iGPU
  fallback route (`resolve_llm`) stays direct on the engine. Unset,
  voice is engine-only.
- LiveKit (card livekit-6, all from `local.env`): `LIVEKIT_API_KEY` /
  `LIVEKIT_API_SECRET` — the token-minting pair the livekit server
  validates against (`LIVEKIT_KEYS` there is the same pair); `LIVEKIT_PUBLIC_URL`
  — the `wss://` URL handed to the browser (the livekit-proxy TLS
  terminator on this box, e.g. `wss://111.1.2.27:7443`, card livekit-5).
  Missing keys → `/livekit/token` 503s; unset URL → the response carries
  `"url": ""` and the page falls back to `wss://<the host the page was
  opened from>:7443` (a console warning names the fallback), so a missing
  or wrong env value can never point the browser at another machine.
- `env_file`: `~/.config/jarvis/local.env`, then
  `/opt/jarvis-voice/auth-off.env` (auth is off because the HA integration
  sends no credentials).
- TLS cert: `~/.config/jarvis/tls` (ro) — `scripts/gen_voice_cert.sh`;
  re-run if the box IP changes.

## Data

- Code is bind-mounted from the pinned deploy point `/opt/jarvis-voice`
  (`DEPLOYED_FROM` marker). Whisper models from `~/.cache/huggingface` (ro).

## Deploy

Copy the service code to `/opt/jarvis-voice`, update `DEPLOYED_FROM`, then

    docker compose build voice && docker compose up -d voice

The image needs ffmpeg (webm/opus decode and resampling), sphn (the Moshi
bridge's opus codec), websockets (the /api/chat client) and livekit-api
(minting the `/livekit/token` JWTs, card livekit-6 — imported lazily, so a
missing package 503s the endpoint instead of killing the service).

## Verify live

    curl -s 127.0.0.1:8100/health
    curl -sk https://127.0.0.1:8443/app/ -o /dev/null -w '%{http_code}\n'
    curl -sk "https://127.0.0.1:8443/livekit/token?identity=t"   # {"token": "...", "url": "..."}
    curl -sk https://127.0.0.1:8443/livekit/ -o /dev/null -w '%{http_code}\n'   # 200

Then a real turn: POST a short WAV and a webm/opus clip to `/voice/json`
and check transcript + reply + audio. Every answered turn also logs one
per-turn stage line (imp-20261212-bca0e7, latency map #3) — this is the
check that the turn's engines and stages are visible:

    docker logs jarvis-voice --since 5m 2>&1 | grep "turn: "
    # turn: stt=<ms> llm=<ms> [ttft=<ms>] tts=<ms> route=<base_url model> total=<s> session=<state>

`ttft` appears only when the answer streamed. A stage that did not run
(no STT on /voice/json, no TTS with `X-Audio: 0`) logs `-`. `route` is
on EVERY turn (not only on change): the engine that actually answered —
a turn silently served by the iGPU fallback is visible here (the
stale-OLLAMA_URL bug of 2026-12-07 hid behind the change-only route
line until 2026-12-12).

Call control (card vc-6) — safe to run from any round: the window acquire
is refused while a local round is in flight (jarvis-swap's round guard),
so the call degrades instead of stopping the brain:

    curl -sk -XPOST https://127.0.0.1:8443/voice/session/start \
      -H 'Content-Type: application/json' -d '{"minutes":5}'
    # → {"status":"opening", call_minutes, until, minutes_left, ...}
    curl -sk https://127.0.0.1:8443/voice/session   # until, minutes_left
    curl -sk -XPOST https://127.0.0.1:8443/voice/session/extend \
      -H 'Content-Type: application/json' -d '{"minutes":15}'
    # minutes_added, until moves (a resourced without vc-3 404s — logged)
    curl -sk -XPOST https://127.0.0.1:8443/voice/session/end

A call that must really open the window (engine up, brain out) is an
**igpu**-driver job (`scripts/voice_session_test.py`) — never a local one.

Streaming verification (inside the container):

    docker exec jarvis-voice python3 /opt/jarvis-voice/scripts/voice_stream_test.py

It checks the REST X-Audio behavior, the WS time-to-first-audio (first
frame must land well before the final idle status), and the sentence
streaming of run_tool_loop against a local fake SSE server.

## Failure modes

- WS TTS frames silently dropped (fixed 2026-12-14, imp-20261212-bca0e7):
  the `/voice/ws` pipeline called `worker.cancel()` on the TTS worker in
  its `finally` block unconditionally, so a reply that arrived in one
  burst (the fast iGPU fallback route, ~1.4 s turns) was cancelled before
  the worker ran once — the turn completed with zero audio frames, and
  the exception path hid it. The worker is now cancelled only when the
  pipeline actually failed; on success the sentinel drains it. Symptom to
  watch for: a `turn:` line with `tts=` but the browser hearing nothing.

- `POST /voice/session/preempt` is best-effort by design: no live bridge
  or a failed synthesis skips the goodbye and hangs up anyway, because
  resourced waits only `VOICE_PREEMPT_GRACE` (10s) and takes the 4090 for
  the game regardless. (mu-8: resourced calls the endpoint only when the
  per-user gate lets the game owner preempt the call's owner; a refused
  preemption never reaches the voice service — the call keeps the GPU.)

- Stale `/opt/jarvis-voice` (found 2026-12-07, m5-5p): the code is
  bind-mounted from the host, so a merged change does nothing until it is
  copied there. `/chat` kept bypassing the runtime (`class="voice"` never
  moved) until the copy; `/chat` goes through loopd only when the request
  names a `model`, otherwise `resolve_llm` may send it to the iGPU. With
  loopd stopped `/chat` still answers through the engine.
- Mic never worked: buffer size, sample rate, binary frames, raw PCM (5
  bugs, 2026-10-27 PR #69).
- HTTPS dropped by containerization → browser blocks the mic silently
  (2026-10-27, PR #90).
- No ffmpeg in the image → every `/voice` turn 500'd (found 2026-11-18,
  PR #263) although the webm fix (PR #78) relied on it since 10-27.
- The HA satellite speaks through HA's own TTS, not this service's
  edge-tts — tuning TTS here does not change the satellite voice
  (2026-11-16). It used to pay for that dead edge-tts pass on every
  turn; it now sends `X-Audio: 0` (2026-11-26). The engine behind that is
  `tts.kokoro` (this box's `kokoro-tts` container) since 2026-12-20, not
  google_translate or Piper — see specs/kokoro-tts.md.

## Voice call window

The call session (`CallSession` in `scripts/voice_service.py`,
docs/voice-call.md) is the source of truth for the window: trigger (or
`POST /voice/session/start`, card vc-6) → `POST
{RESOURCED_URL}/window/voice` with JSON `{"reason", "minutes", "engine"}`
(the minutes ride along for vc-3's deadline; `engine` is the call's engine,
passed to `jarvis-swap --voice-engine` — without it a "brain" call got the
box default Moshi; an older resourced reads only the X-Reason header) → resourced opens the swap window (`jarvis-swap out
--voice`: brain out, call engine up) → active; goodbye, 5-min idle
(`VOICE_SESSION_IDLE_S`) or the call's time limit → `end()` → `DELETE
/window/voice` → brain back. The window is opened and closed on
resourced's tick policy only — never from a round, never by hand. The
service takes no lease of its own: resourced stamps the window's GPU
lease (holder `voice`) with `kind: voice`, and its `link` to the call
page rides resourced's `VOICE_CALL_LINK` (absent when unset) — that is
what the Machines page (`/machines`) names the voice holder by.

- **Per-call time limit (card vc-6):** a call carries the minutes it
  started with — the page's picker (15/30/60/120/240, default 60) or the
  start endpoint's `minutes` (clamped 5..240 like resourced); the
  trigger-phrase path keeps the 60-min default (`VOICE_SESSION_MAX_S` //
  60). `POST /voice/session/extend` adds 15 at a time, capped at 240
  total from the call's start, moving both the local deadline and (best
  effort — 404/409/unreachable just logs) resourced's `voiceUntil` via
  `POST /window/voice/extend`. The idle watchdog ends the call at its own
  limit (`CallSession.call_max_s()`); `GET /voice/session` shows `until`
  (RFC3339) and `minutes_left`. Resourced's deadline tick and the
  watchdog maintain (duration + 30 min, vc-3) bound the VRAM side.
- **Per-call engine:** the start endpoint's optional `engine` overrides
  `VOICE_CALL_ENGINE` for that call; the bridge (Moshi/VoiceChat) is
  rebuilt when it differs. Without it the env value stands.

- `VOICE_CALL_ENGINE` (moshi|voicechat|brain, default moshi) — the conversational
  engine during the window. Read from `local.env` by BOTH this service
  and `scripts/jarvis-swap`, so one file switches both sides. `moshi` =
  the full-duplex model in the `moshi` container (`MOSHI_URL`, compose
  name `moshi:8998` from inside the network); `brain` = the legacy
  `engine-voice` on :11436 with the STT → LLM → TTS turn path;
  `voicechat` = NVIDIA VoiceChat (PR #397 / vc-2) in the `voicechat`
  container (`VOICECHAT_URL`, compose name `voicechat:8125` from inside the
  network), same live-bridge shape as moshi.
- Turns route to the call engine only while `state == active` and
  `window == "open"` and `call_engine_up()` reports the turn engine up —
  otherwise normal routing (iGPU fallback while the brain is out). A failed
  window acquire (409 / resourced unreachable) degrades the call to that
  same normal routing; the session keeps working without the window.
  `call_engine_up()` probes **`VOICE_ENGINE_URL/health`** (engine-voice,
  :11436) and nothing else, so it is only meaningful for a `brain` call:
  a moshi or voicechat window starts that container and not engine-voice,
  which makes it read `false` there even while the live bridge streams.
  `GET /voice/session`'s `engine_up` is that same probe — for a live
  engine read `live` instead, and the engine's own readiness from its
  spec (moshi: `GET /` 200 on :8124; voicechat: `/v1/realtime/health`).
- **MoshiBridge** (engine=moshi, docs/voice-call.md "Moshi mode"): one
  WebSocket to `MOSHI_URL/api/chat`, opened when the window opens.
  `/voice/ws` binary frames stream to moshi (16→24 kHz linear resample,
  sphn opus) and its reply streams back as the usual small 24 kHz WAV
  chunks; whisper stays the supervisor (trigger/goodbye/gating) and an
  in-call addressed turn gets kind `"live"` (no LLM/TTS). `POST /voice`
  and `/voice/json` are never live — in a moshi window they answer via the
  iGPU fallback. A connect failure or a mid-call moshi death degrades the
  call to that same normal routing; `/voice/session` shows `live`.
- **VoiceChatBridge** (engine=voicechat, docs/voice-call.md "VoiceChat
  mode"): same interface as MoshiBridge, held in the same `session.moshi`
  slot. One WebSocket to `VOICECHAT_URL/v1/realtime`; `session.update`
  carries the persona and exactly one tool, `send_to_brain(text)`.
  `/voice/ws` PCM goes in as 16 kHz PCM16 (no resample; silence is fed
  when the client is quiet, the server needs real-time input) and the
  24 kHz base64 deltas come back as the usual WAV chunks. A
  `response.function_call_arguments.done` runs `send_to_brain` as a
  background task (never blocks the audio) through `ask_chat` — the normal
  tool loop, iGPU while the brain is out — and answers with a
  `function_call_output` short result line ("Done — Scheduled job …").
  Whisper supervises as for moshi; a connect failure or mid-call death
  degrades to normal routing.
- End-to-end test: `scripts/voice_session_test.py`, run as an **igpu**-
  driver job (it stops the brain — a local round may never open the
  window): trigger, window open, engine ready (moshi: `/`, voicechat: `/v1/realtime/health`) and a live round trip over `/voice/ws` (live engines), one
  turn, quiet-turn gate, goodbye, window closed, brain back.
- `/voice/chat` never played the audio: the WS client checked
  `instanceof Blob` while binary frames arrive as ArrayBuffer
  (binaryType default). Fixed with `ws.binaryType = 'arraybuffer'` +
  ArrayBuffer handling (2026-11-26, unverified in a real browser).
