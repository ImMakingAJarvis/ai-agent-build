# LiveKit voice: plan and job cards

Nathan (voice, 2026-12-12): the voice chat feels like a walkie-talkie (it
records, then auto-sends after ~5 s). Moshi feels natural but cannot call
tools. Implement **LiveKit Agents** so Jarvis talks in real time (VAD +
end-of-turn detection, barge-in, streaming TTS) *and* keeps its tools
(`schedule_job`, `search_jobs`). Plan here, built by the worker as jobs.

## Design (decided)

```
browser (/livekit/ on jarvis-voice :8443)
   │  WebRTC (wss via livekit-proxy :7443)
   ▼
livekit (server, :7880 ws, :7881 tcp, :50000-50100/udp)
   │  room "jarvis"
   ▼
livekit-agent (Python, livekit-agents 1.6.x)
   ├─ VAD: silero          ├─ turn detection: livekit turn-detector
   ├─ STT  → jarvis-voice  POST /v1/audio/transcriptions  (existing faster-whisper)
   ├─ LLM  → jarvis-engine:8080/v1 (Strata brain, Bearer key, chat slot — same path voice_service uses)
   ├─ TTS  → jarvis-voice  POST /v1/audio/speech           (existing edge-tts persona)
   └─ tools → jarvis-voice POST /tools/{schedule_job|search_jobs}
```

- jarvis-voice stays the owner of STT, TTS, persona and tools: it gets
  small OpenAI-compatible endpoints so the agent uses LiveKit's stock
  `openai` plugin (no custom STT/TTS code in the agent).
- The agent is thin: one file, no tool logic of its own.
- TLS: the browser page is HTTPS (mic needs a secure context), so the
  LiveKit websocket must be `wss://`. A Caddy container terminates TLS
  with the existing self-signed cert (`~/.config/jarvis/tls`).
- API key/secret live only in `~/.config/jarvis/local.env`
  (`LIVEKIT_API_KEY`, `LIVEKIT_API_SECRET`), never in the repo.
- The LLM call must use the same route and auth `voice_service.py`
  uses for chat on main (Strata at `http://jarvis-engine:8080`, Bearer
  key from `ENGINE_AUTH_FILE`, the reserved chat slot via loopd
  `RUNTIME_URL` if voice uses it) — chat always preempts worker load.
  Fallback to the iGPU engine like `resolve_llm` does.
- Written 2026-12-12 against origin/main 42014cb. Related prior work:
  docs/moshi-voice-plan.md (ELR-138..141), docs/voice-call.md.

## Jobs (queue order via `-depends`)

| id | driver | depends | what |
|---|---|---|---|
| livekit-1 | local | – | jarvis-voice: OpenAI-style STT/TTS endpoints |
| livekit-2 | local | – | jarvis-voice: `POST /tools/{name}` |
| livekit-3 | local | – | livekit server compose service + spec |
| livekit-4 | sonnet | 1,2,3 | livekit-agent service + spec |
| livekit-5 | sonnet | 3 | livekit-proxy (Caddy wss) + spec |
| livekit-6 | local | 3,5 | jarvis-voice: token endpoint + `/livekit/` page |
| livekit-7 | sonnet | 4,6 | end-to-end test, docs/livekit-voice.md |

Every card: read `specs/voice.md` (or the spec named) first; update or
add specs in the same PR; `go test ./specs/` must pass; one PR per card.

---

### livekit-1 — jarvis-voice: OpenAI-compatible STT and TTS endpoints

Files you may touch: `scripts/voice_service.py`, `specs/voice.md`,
new `scripts/test_voice_openai_compat.py`.

1. Add `POST /v1/audio/transcriptions` to `scripts/voice_service.py`.
   Multipart form: `file` (audio, any format `ensure_wav` accepts),
   `model` (ignored), optional `language` (ignored). Call the existing
   `await transcribe(audio_bytes)`. Return JSON `{"text": "<transcript>"}`.
2. Add `POST /v1/audio/speech`. JSON body: `input` (str, required),
   `voice` (str, ignored), `model` (ignored), `response_format` (str,
   default `"mp3"`). Call the existing `await synthesize(text)` and
   return the bytes with the matching media type (whatever `synthesize`
   produces — check it; if it returns WAV, return `audio/wav` and accept
   `response_format` `wav` or `mp3` but always send what you have, with
   the correct `Content-Type`).
3. Both endpoints must go through the same auth as `/stt` and `/tts`
   (look at how `stt_endpoint` / `tts_endpoint` are declared and copy it).
4. `specs/voice.md`: add both paths to the Interfaces list.
5. Test file `scripts/test_voice_openai_compat.py` (pytest, uses
   `fastapi.testclient.TestClient`, monkeypatches `transcribe` and
   `synthesize` to return fixed values) checking status 200, JSON text,
   and Content-Type.

Check: `python3 -m pytest scripts/test_voice_openai_compat.py -q` and
`go test ./specs/` pass.

### livekit-2 — jarvis-voice: tool endpoint

Files: `scripts/voice_service.py`, `specs/voice.md`,
`scripts/test_voice_openai_compat.py`.

1. Add `POST /tools/{name}`. Body: JSON object of the tool's arguments.
   Look the name up in the existing tool-handler dict (the one mapping
   `"schedule_job": tool_schedule_job, "search_jobs": tool_search_jobs`).
   Unknown name → 404 `{"error": "unknown tool"}`. Otherwise
   `result = await handler(args)` → 200 `{"result": result}`.
2. Same auth as `/chat`.
3. Add `GET /tools` returning `VOICE_TOOLS` (the list, as is).
4. `specs/voice.md`: add both to Interfaces.
5. Tests: monkeypatch the handler dict with a fake async handler; check
   200 + result, 404 for an unknown tool, and that `GET /tools` lists
   `schedule_job`.

Check: same pytest file passes; `go test ./specs/` passes.

### livekit-3 — LiveKit server service

Files: `docker-compose.yml`, new `config/livekit/livekit.yaml`, new
`specs/livekit.md`, `docs/services.md`.

1. `config/livekit/livekit.yaml`:
   ```yaml
   port: 7880
   rtc:
     tcp_port: 7881
     port_range_start: 50000
     port_range_end: 50100
     use_external_ip: false
     node_ip: ${LIVEKIT_NODE_IP}   # if env expansion is unsupported, leave it out and document it
   logging:
     level: info
   ```
   Keys are NOT in this file. LiveKit reads `LIVEKIT_KEYS="key: secret"`
   from the environment.
2. Compose service `livekit` (after `voice`):
   ```yaml
   livekit:
     image: livekit/livekit-server:v1.9   # pin the newest v1.x tag; check Docker Hub
     container_name: jarvis-livekit
     restart: unless-stopped
     command: ["--config", "/etc/livekit.yaml"]
     env_file:
       - /home/agent/.config/jarvis/local.env
     environment:
       LIVEKIT_KEYS: "${LIVEKIT_API_KEY}: ${LIVEKIT_API_SECRET}"
     ports:
       - "7880:7880"
       - "7881:7881"
       - "50000-50100:50000-50100/udp"
     volumes:
       - ./config/livekit/livekit.yaml:/etc/livekit.yaml:ro
   ```
   If compose cannot expand the variables from env_file (it can't — compose
   interpolates from the shell/.env, not env_file), instead set
   `LIVEKIT_KEYS` directly in `local.env` and drop the `environment:` block.
   Document which you did in the spec.
3. On the box, add to `~/.config/jarvis/local.env` (do NOT commit):
   `LIVEKIT_API_KEY=jarvis`, `LIVEKIT_API_SECRET=<openssl rand -hex 32>`,
   `LIVEKIT_KEYS=jarvis: <same secret>`. Never print the secret in the
   transcript or the PR.
4. `specs/livekit.md` from `specs/_template.md`: id `livekit`, group
   `face`, kind `container`, compose `[livekit]`, ports, health
   `http://livekit:7880` (returns "OK"), depends_on none.
5. One line in `docs/services.md`.

Check: `go test ./specs/` passes; on the box
`docker compose up -d livekit && curl -s localhost:7880` prints `OK`.

### livekit-4 — livekit-agent service (driver: sonnet)

Files: new `scripts/livekit_agent.py`, new
`docker/livekit-agent/Dockerfile`, `docker-compose.yml`, new
`specs/livekit-agent.md`, `docs/services.md`.

- Python, `livekit-agents[openai,silero,turn-detector]` pinned to the
  newest 1.6.x; use that version's docs for the exact API
  (`AgentSession`, `Agent`, `function_tool`, worker entrypoint).
- `AgentSession(vad=silero.VAD.load(), turn_detection=<multilingual
  turn detector>, stt=openai.STT(base_url="http://voice:8100/v1",
  api_key="unused", model="whisper-1"), llm=openai.LLM(base_url=
  $AGENT_LLM_URL, model=$AGENT_LLM_MODEL, api_key=<Bearer key read from
  the file voice uses>)` — read `resolve_llm` / the chat path in
  `scripts/voice_service.py` first and copy its URL, model name, key
  file mount and slot handling exactly (do not guess `engine:11434`), tts=openai.TTS(base_url=
  "http://voice:8100/v1", api_key="unused", voice="jarvis"))`.
- Agent instructions: copy the call system prompt from
  `voice_service.py` (the short, conversational one used during a voice
  call) into the agent at startup by reading it, or duplicate it with a
  comment pointing at the source.
- Two `@function_tool`s, `schedule_job(title, instructions, class_)` and
  `search_jobs(query, k)`, each POSTing to
  `http://voice:8100/tools/<name>` with httpx and returning `result`.
  Say a short filler ("One sec, scheduling that.") before the call.
- Joins room `jarvis` (or any room it is dispatched to).
- Dockerfile: `python:3.12-slim`, pip install, run
  `python livekit_agent.py download-files` at build time (turn detector
  + silero weights), USER 1001:1001, compose `command: ["python3",
  "scripts/livekit_agent.py", "start"]`. Env: `LIVEKIT_URL=
  ws://livekit:7880`, keys from `local.env`.
- Spec `specs/livekit-agent.md` with depends_on livekit, voice, engine.
  Mount the engine key file read-only the same way the voice service does.

Check: `go test ./specs/` passes; on the box the container logs
"registered worker"; LiveKit's CLI `lk room join` or the playground can
hear it.

### livekit-5 — livekit-proxy: wss for the browser (driver: sonnet)

Files: `docker-compose.yml`, new `config/livekit/Caddyfile`, new
`specs/livekit-proxy.md`.

- `caddy:2` container `jarvis-livekit-proxy`, port `7443:7443`,
  Caddyfile: `:7443 { tls /certs/voice.crt /certs/voice.key;
  reverse_proxy livekit:7880 }`, mount `~/.config/jarvis/tls` read-only
  at `/certs`.
- Spec with depends_on livekit.
- Note in the spec: the browser must trust the self-signed cert for
  :7443 too (open `https://<box>:7443` once and accept it).

Check: `curl -sk https://localhost:7443` prints `OK`.

### livekit-6 — token endpoint and browser page

Files: `scripts/voice_service.py`, `docker/voice/Dockerfile`, new
`scripts/livekit.html`, `specs/voice.md`.

1. Dockerfile: add `livekit-api` to the pip install line.
2. `GET /livekit/token?identity=nathan` (same auth as `/chat`): build an
   `AccessToken(LIVEKIT_API_KEY, LIVEKIT_API_SECRET)` with identity,
   grant `room_join=True, room="jarvis"`, TTL 1h. Return
   `{"token": jwt, "url": $LIVEKIT_PUBLIC_URL}` (env, e.g.
   `wss://111.1.2.222:7443`). Missing keys → 503.
3. `GET /livekit/` serves `scripts/livekit.html`: one button
   "Talk to Jarvis" → fetch token → `livekit-client` (UMD from
   `https://cdn.jsdelivr.net/npm/livekit-client/dist/livekit-client.umd.min.js`)
   `room.connect(url, token)`, `room.localParticipant.setMicrophoneEnabled(true)`,
   attach remote audio tracks to an `<audio autoplay>`. Show
   connected/agent-speaking state and live transcripts if the room sends
   them. A "Hang up" button disconnects.
4. Add `/livekit/` to the same auth-exempt page rule `/voice/chat` uses.
5. Spec: Interfaces + `LIVEKIT_*` env vars, depends_on livekit.

Check: `go test ./specs/` passes; `curl -sk
https://localhost:8443/livekit/token?identity=t` returns a token.

### livekit-7 — end-to-end check and docs (driver: sonnet)

- `docs/livekit-voice.md`: what it is, the diagram above, how to open
  it, how to restart, known limits.
- Run it: open `https://<box>:8443/livekit/` (or the playground), say
  "what jobs ran today?" (must call `search_jobs`) and "schedule a test
  job called livekit smoke test" (must call `schedule_job`; then
  `jarvis-jobs skip` it). Record results in the doc.
- Link the doc from `docs/voice-call.md` and the specs' `docs:` lists.
