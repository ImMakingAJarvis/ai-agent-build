# LiveKit voice — real-time voice with tools

LiveKit Agents gives Jarvis a real-time voice loop: silero VAD + turn
detection, barge-in, streaming TTS — while keeping the brain tools
(`schedule_job`, `search_jobs`). It complements the voice-call window
(docs/voice-call.md), which swaps the GPU for a conversational model but
cannot call tools. Plan and job cards:
docs/work-board/livekit-voice-plan.md.

## Design

```
browser (/livekit/ on jarvis-voice :8443)
   │  WebRTC (wss via livekit-proxy :7443)
   ▼
livekit (server, :7880 ws, :7881 tcp, :50000-50100/udp)
   │  room "jarvis"
   ▼
livekit-agent (Python, livekit-agents 1.6.x)
   ├─ VAD: silero          ├─ turn detection: livekit turn-detector
   ├─ STT  → jarvis-voice  POST /v1/audio/transcriptions  (faster-whisper)
   ├─ LLM  → jarvis-engine:8080/v1 (Strata brain, Bearer key)
   ├─ TTS  → jarvis-voice  POST /v1/audio/speech           (edge-tts persona)
   └─ tools → jarvis-voice POST /tools/{schedule_job|search_jobs}
```

jarvis-voice stays the owner of STT, TTS, persona and tools; the agent is
thin (one file, `scripts/livekit_agent.py`, no tool logic of its own — the
tools POST to the voice service). Tokens are minted by jarvis-voice
(`GET /livekit/token`, card livekit-6). Keys live only in
`~/.config/jarvis/local.env` (`LIVEKIT_API_KEY`, `LIVEKIT_API_SECRET`,
`LIVEKIT_KEYS`) — never in the repo.

Cards: livekit-1 (#425, merged) STT/TTS endpoints · livekit-2 (#426) tool
endpoint · livekit-3 (#427, merged) the SFU · livekit-4 (#430) the agent ·
livekit-5 (#433) the wss proxy · livekit-6 (#434) token + browser page ·
livekit-7 (this doc) end-to-end check.

## How to open it

- Browser page: `https://111.1.2.27:8443/livekit/`, then "Talk to Jarvis".
  **Usable from a browser** (verified 2026-12-14 through the owner's path:
  page 200; `/livekit/token` answers `wss://111.1.2.27:7443` — the LAN
  address, not the Plane host; a raw WS upgrade to
  `wss://111.1.2.27:7443/rtc` with a minted token answers
  `101 Switching Protocols` through the Caddy proxy, a garbage token
  `401`). The livekit-client library appends the `/rtc` path itself; the
  LiveKit server answers plain `GET /` with `OK` (healthcheck), which is
  why a wrong-path probe can look like a working-but-unupgradable socket.
- One-time per browser, **both origins** — the cert is self-signed and a
  browser shows no prompt for a failing `wss://` handshake (it just fails):
  1. open `https://111.1.2.27:8443/livekit/` and accept the warning;
  2. open `https://111.1.2.27:7443/` (prints `OK`) and accept its warning —
     the page's websocket is a different origin (port 7443), and without
     this step "Talk to Jarvis" fails with a generic connect error (the
     page now names this step in the error message).
- On-box (how this doc's e2e was run): join room `jarvis` at
  `ws://livekit:7880` with a token from
  `http://voice:8100/livekit/token?identity=<name>`. The Python SDK's
  `LocalAudioTrack` publishes as `SOURCE_UNKNOWN`, which livekit-agents'
  audio input silently ignores — custom clients must publish with
  `rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE)`
  (the browser mic publishes as MICROPHONE natively).

## How to verify a call live (no browser, no microphone)

`scripts/livekit_call_verify.py` places a real call: it mints a room-join
JWT from `/livekit/token` (the browser page's own path), synthesizes a test
utterance through the persona TTS, publishes it into room `jarvis` and
records the agent's reply, then transcribes the recording back through
`/v1/audio/transcriptions`. Exit 0 with a non-empty `agent_reply_text`
means STT → LLM → TTS all worked; the per-stage log lines name where a
failed run stopped.

    docker cp scripts/livekit_call_verify.py jarvis-livekit-agent:/tmp/
    docker exec jarvis-livekit-agent python3 /tmp/livekit_call_verify.py

Two traps it encodes (both cost a debugging round each):

- publish with `TrackPublishOptions(source=SOURCE_MICROPHONE)` — the
  Python SDK default `SOURCE_UNKNOWN` is silently ignored by the agent's
  audio input (above);
- the agent's idle track is **pure silence**, so "audio received" is not
  "agent replied" — wait for the first non-silent frame.

Between runs, wait for the room to close (`docker logs jarvis-livekit`,
limit 4) — a lingering room steals the dispatch (limit 4).

## How to restart

    docker compose up -d livekit livekit-agent voice     # from the deploy tree

The agent worker registers on start ("registered worker" in
`docker logs jarvis-livekit-agent`); it is dispatched to whatever room a
participant joins, so no room is pinned. The agent code is baked into its
image (no bind mount) — a code change needs an image rebuild
(`docker/livekit-agent/Dockerfile`). The LiveKit server keeps nothing
persistent; a restart empties rooms.

## Known limits and findings (2026-12-13 e2e)

1. **TTS: the agent must ask for `model="tts-1"`.** livekit-agents 1.6.10's
   openai TTS plugin defaults to `gpt-4o-mini-tts`, which uses
   `stream_format="sse"`; jarvis-voice `/v1/audio/speech` always returns
   raw MP3, so the SSE parser finds no events and every turn dies with
   `APIError: no audio frames were pushed` (tts.py:405) — the agent thinks,
   calls its tools, but never speaks. Fix: `model="tts-1"` in
   `openai.TTS(...)` (tts-1 ∈ `AUDIO_STREAM_MODELS` → raw audio stream
   format). Now in `scripts/livekit_agent.py` on main (the e2e used an
   in-place patch in the running container, lost when the agent was
   recreated from main).
2. **`schedule_job` cannot work from the voice container today.** The tool
   endpoint works (the agent's POST arrives and the handler runs), but
   `tool_schedule_job` shells out to `jarvis-jobs`, which is not in the
   voice image, and the job-store mount is `:ro` (docker-compose.yml), so
   even a copied binary cannot write: `FileNotFoundError: 'jarvis-jobs'` →
   500. Pre-existing — it breaks every voice `schedule_job` path, not just
   LiveKit. Follow-up: put the CLI in the image and make the store writable
   (or give voice a queue API). The agent handled the 500 gracefully
   ("the scheduler returned an internal error, nothing's queued").
3. **No wss path for browsers** until livekit-proxy (#433) is deployed; the
   node also advertises its container IP in ICE candidates unless
   `NODE_IP=<box LAN IP>` is in local.env (specs/livekit.md) — without it
   LAN browsers fail with "could not establish pc connection".
4. **Room linger / ghost agent**: after a client leaves, the agent session
   closes but the room stays ~20 s; joining while the old agent participant
   is present dispatches nothing. Wait for "room closed"
   (`docker logs jarvis-livekit`) between test runs. Also: the agent links
   to the **first** participant in the room — a listener joining first
   steals the link and the agent ignores the speaker.

## E2E results (2026-12-13, UTC)

Run from inside the agent container against room `jarvis`
(`ws://livekit:7880`), utterances pre-generated as 48 kHz WAV and played
through a published mic track; replies recorded from the room.

- **21:26 (pre-TTS-fix)** — "what jobs ran today?": heard → STT 200 →
  brain → `POST /tools/search_jobs` 200 (21:26:55) → ~10 × TTS 200, but
  zero audio frames emitted (limit 1): the agent never spoke. Replies
  recorded as pure silence.
- **21:36 (post-fix)** — "schedule a test job called livekit smoke test":
  agent spoke the filler + answer (recorded, peak −3.2 dBFS) and called
  `POST /tools/schedule_job` (21:36:05) — handler ran, returned 500
  (limit 2), so **no job was created** and there was nothing to
  `jarvis-jobs skip`. The agent said, verbatim (STT of the recording):
  *"One sec scheduling that… that didn't take, the scheduler returned an
  internal error. So nothing's queued. Want me to try again?"*
- **21:39 (post-fix)** — "what jobs ran today?" again: `search_jobs` 200
  (21:39:06, 21:39:10), 17 × TTS 200, real reply audio (94 s, peak
  −2.5 dBFS). Verbatim (STT of the recording): *"One sec, looking that
  up… I can't get a clean date-stamped list from the search, but today's
  activity shows a think refill job that shipped notes with no code, plus
  a chat job that hit a merge conflict and re-verified it's mergeable.
  Want me to dig into any of those specifically?"*

So the full chain **hear → VAD/turn → STT → brain → tool → TTS → spoken
reply in the room** is verified live, with the two caveats above (TTS fix
must land with #430; `schedule_job` blocked by the voice container's
missing CLI + read-only store).

### Re-verified 2026-12-14 (post #455/#458/#462, current images)

The agent container had been recreated from main (TTS fix #455 baked in,
build-abort fix #458, page URL fallback #462) and the 5 h of logs showed
registration only — no call. Re-ran the chain with
`scripts/livekit_call_verify.py` from inside the agent container, twice
(05:01 and 05:02 UTC): both runs got a real spoken reply within ~8 s of
the utterance — voice-service logs show the agent's STT
(`POST /v1/audio/transcriptions` ×2) then TTS (`POST /v1/audio/speech` ×2)
bracketing the first non-silent reply frame, and the recording
transcribed as *"Loud and clear, Nathan, the call's working fine."* /
*"Loud and clear, Nathan voicelinks working fine."* The chain works on
the current deploy; the two failed attempts before it were client-side
(`SOURCE_UNKNOWN` publish — see the verify section above), not agent gaps.
`agent_name` is still empty in the worker registration (the `Agent()` is
constructed without `name=`) — cosmetic, proposal filed.

## Deploy state this check ran against (verification deploy)

- `/opt/jarvis-voice` = livekit-6 (`75ffd4e`) + cherry-picked livekit-2
  tools (`4595216`); backup `voice_service.py.bak-livekit7-20261213`,
  `DEPLOYED_FROM` marker updated. PRs #426/#434 still open — on merge,
  the deploy tree refresh makes this consistent.
- Agent container: livekit-4 image with the in-place `model="tts-1"` patch
  (limit 1) — ephemeral, see above.
- livekit-proxy (#433) down; the e2e client connected to the SFU directly.