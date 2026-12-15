---
id: livekit-agent
name: LiveKit voice agent
summary: Thin livekit-agents worker for the LiveKit voice plan — joins the room, runs silero VAD + multilingual turn detection, and routes STT/TTS/tools to jarvis-voice and the LLM to the Strata brain.
group: face
kind: container
status: active
compose: [livekit-agent]
units: []
binaries: [scripts/livekit_agent.py, scripts/test_livekit_agent.py]
ports: []   # none published — a WebSocket client of livekit:7880 and an HTTP client of voice:8100
docs: [docs/work-board/livekit-voice-plan.md, docs/services.md]
depends_on:
  - to: livekit
    why: "the room server it connects to (LIVEKIT_URL ws://livekit:7880)"
  - to: voice
    why: "STT (/v1/audio/transcriptions), TTS (/v1/audio/speech) and the two tools (/tools/{schedule_job,search_jobs})"
  - to: engine
    why: "conversation LLM (AGENT_LLM_URL http://jarvis-engine:8080/v1, Bearer key from the strata key file)"
  - to: engine-voice
    why: "conversation LLM while the voice window is open (AGENT_CALL_LLM_URL http://engine-voice:11436/v1, probed per room)"
---

## Purpose

Card livekit-4 of the LiveKit voice plan
(docs/work-board/livekit-voice-plan.md): the Python voice agent. One file,
`scripts/livekit_agent.py` — a thin `livekit-agents` (pinned 1.6.10, the
newest 1.6.x) worker with no tool logic of its own: it joins whatever room
a participant is dispatched to (the browser page's room is `jarvis`), runs
the stock voice pipeline, and forwards everything to services that already
own the work:

- VAD: silero (ONNX bundled in `livekit-plugins-silero`).
- Turn detection: `livekit-plugins-turn-detector`, multilingual model
  (passed via `turn_handling={"turn_detection": ...}` — the bare
  `turn_detection=` kwarg is deprecated in 1.6.x).
- STT/TTS: jarvis-voice's OpenAI-compatible endpoints
  (`/v1/audio/transcriptions`, `/v1/audio/speech`, card livekit-1).
- LLM: the Strata brain on the same route `voice_service.py`'s
  `resolve_llm` uses for chat — `http://jarvis-engine:8080/v1`
  (container-internal port, NOT the host's 11434), model `jarvis-brain`,
  Bearer key from the strata key file.
- Tools: `schedule_job(title, instructions, class_)` and
  `search_jobs(query, k)`, each a `@function_tool` that speaks a short
  filler, then POSTs to `http://voice:8100/tools/<name>` (card livekit-2's
  endpoint; the JSON body uses the endpoint's argument name `class`).

The system prompt is the voice-call persona prompt, read at startup from
`scripts/voice_prompts/<profile>.txt` (same `JARVIS_VOICE` profile logic as
`voice_service.py`; the file is baked into the image).

## Interfaces

- Outbound only — no listening port:
  - WebSocket client of `livekit:7880` (`LIVEKIT_URL`), authenticating with
    `LIVEKIT_API_KEY`/`LIVEKIT_API_SECRET`.
  - HTTP client of `voice:8100` (`/v1/audio/*`, `/tools/*`) and
    `jarvis-engine:8080/v1` (`/chat/completions`, streamed).
- No room is pinned: LiveKit dispatches the worker to any room a
  participant joins.

## Configuration

- `LIVEKIT_URL` — `ws://livekit:7880` (compose environment).
- `LIVEKIT_API_KEY` / `LIVEKIT_API_SECRET` — from
  `~/.config/jarvis/local.env` (the service's `env_file`, never committed);
  the same keys the livekit server mints/validates.
- `AGENT_LLM_URL` (default `http://jarvis-engine:8080/v1`) and
  `AGENT_LLM_MODEL` (default `jarvis-brain`) — the brain route + model id,
  mirroring the voice service's `OLLAMA_URL` + `LOCAL_MODEL`.
- `AGENT_CALL_LLM_URL` (default `http://engine-voice:11436/v1`) — the call
  engine. Each room job probes its `/health` (2 s) at start: 200 → replies
  go there (the LiveKit page opens the voice window, which stops the brain
  and starts engine-voice, before it joins), else `AGENT_LLM_URL`.
- `VOICE_URL` (default `http://voice:8100`) — STT/TTS/tools base.
- `JARVIS_VOICE` (default `jarvis`), `VOICE_PROMPT` (override path) —
  persona/profile resolution copied from `voice_service.py`.
- `ENGINE_AUTH_TOKEN` env wins over the key file (same precedence as
  `voice_service.py`).

## Data

- Nothing persistent. The turn-detector weights (multilingual + english
  ONNX, `languages.json`, from the `livekit/turn-detector` HF repo) are
  downloaded at image build time into `HF_HOME=/opt/livekit-agent/models`
  and chowned to the runtime user; at runtime the plugin loads them
  `local_files_only=True` and never touches the network. The silero VAD
  ONNX ships inside the `livekit-plugins-silero` wheel.

## Deploy

    docker compose build livekit-agent && docker compose up -d livekit-agent

The image is built from `docker/livekit-agent/Dockerfile`
(`python:3.12-slim`, `livekit-agents[openai,silero,turn-detector]==1.6.10`,
`USER 1001:1001`); compose runs
`python3 scripts/livekit_agent.py start`. `jarvis-deploy-apply` picks the
new service up after the merge (it creates image-only services).

## Verify live

Before touching the file, run its unit tests — they need no LiveKit server,
no room, no brain and no jarvis-voice (`livekit.agents` / `livekit.plugins`
are stubbed in `sys.modules`; the tool forwards go to a throwaway loopback
HTTP server):

    python3 -m unittest scripts.test_livekit_agent      # 20 tests
    python3 -m unittest discover -s scripts -p 'test_*.py'   # with the rest

They pin the wiring that three blind fixes had to re-derive on the running
system: `turn_handling={"turn_detection": ...}` (1.6.x), `tts model=
"tts-1"` (#455 — the plugin default expects SSE and every turn died), the
`class` key the tools send (#455/voice's argument name), the STT/TTS/LLM
base URLs, and `download-files` exiting via `os._exit` (#458, the exit-134
finalization race). What they cannot cover is the audio path itself — a turn
Nathan actually hears still needs a client in the room, below.

    docker logs jarvis-livekit-agent 2>&1 | grep "registered worker"

The worker logs `registered worker` once it has connected to the LiveKit
server with the API keys.

Full end-to-end (a real call, no browser or microphone):

    docker cp scripts/livekit_call_verify.py jarvis-livekit-agent:/tmp/
    docker exec jarvis-livekit-agent python3 /tmp/livekit_call_verify.py

It mints a token from jarvis-voice `/livekit/token`, speaks a test
utterance into room `jarvis` as a `SOURCE_MICROPHONE` track (the SDK
default `SOURCE_UNKNOWN` is silently ignored by the agent), records the
reply and transcribes it back; exit 0 + non-empty `agent_reply_text` =
STT → LLM → TTS verified. A human-in-the-loop check is the browser page
`https://111.1.2.27:8443/livekit/` (TLS via livekit-proxy :7443). Details
and the per-stage log evidence: docs/livekit-voice.md.

## Failure modes

- **Crash-loops on keys**: `LIVEKIT_API_KEY`/`LIVEKIT_API_SECRET` missing
  from `~/.config/jarvis/local.env` (or `LIVEKIT_URL` wrong) — the worker
  cannot register; check `docker logs jarvis-livekit-agent`.
- **Turn detector raises about a missing model**: the build-time
  `download-files` step did not run or `HF_HOME` differs at runtime
  (`local_files_only=True` — it never re-downloads). Rebuild the image.
- **Build aborts with exit 134, "panic in a function that cannot
  unwind"** after `Finished downloading files`: the livekit.rtc FFI's
  tokio worker (`tokio-rt-worker`) called back into Python while the
  interpreter was finalizing. It is a rare race (deploy 74643f6..4711440).
  `livekit_agent.py download-files` therefore ends with `os._exit` (no
  finalization) and keeps the CLI's exit code. If it comes back, re-run
  the build; the weights were already written.
- **Tool calls fail**: jarvis-voice's `/tools/{name}` endpoints come from
  card livekit-2 (PR #426); against a voice image without them the tools
  404 and the agent reports the error to Nathan instead of queueing.
- **LLM 401**: the strata key file mount
  (`/var/lib/jarvis/engine:/opt/strata-key:ro`) is missing or the key was
  rotated — same file the voice service reads; a rotated key needs no
  change here (read at every startup, not cached in the image).
- The worker does NOT go through loopd's reserved chat slot the way
  `voice_service.py` can (`RUNTIME_URL`): `openai.LLM` speaks plain
  OpenAI `/chat/completions`, so the agent hits the engine directly and
  can queue behind worker load. If that matters, the routing belongs in a
  later card (or loopd grows an OpenAI-compatible endpoint).