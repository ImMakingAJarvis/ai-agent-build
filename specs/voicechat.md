---
id: voicechat
name: VoiceChat voice-call server
summary: NVIDIA NemotronLabs VoiceChat 11B (full-duplex speech-to-speech with tool calling), the optional voice-call engine; runs only in a voice swap window.
group: brain
kind: container
status: optional
compose: [voicechat]
units: []
binaries: []
ports: ["8125 (LAN)"]
health: http://voicechat:8125/v1/realtime/health
docs: [docs/voice-call.md]
depends_on: []
---

## Purpose

The conversational engine for a dedicated VoiceChat call (the
"VoiceChat call engine" plan, 2026-12-12): NVIDIA's open-weight 11B
speech-to-speech model, served by NeMo-Speech.cpp (`nemo-speech serve`,
ggml + CUDA). The q4_k_m profile is the only one that fits a 4090
(converted bundle 11.1 GB, ~14.6 GB VRAM loaded, per the vc-1 spike), so
like moshi it runs only inside a voice swap window — `jarvis-swap out
--voice` with `VOICE_CALL_ENGINE=voicechat` stops the brain first. Its one
tool will be `send_to_brain(text)` (a later card); this card only adds the
service, the window wiring and the registry entry.

## Interfaces

- WebSocket `/v1/realtime` (alias `/realtime`) on :8125. Client sends
  `session.update` (input PCM16 16–48 kHz, `instructions`, `tools`), then
  audio; server answers with 24 kHz mono PCM16 in 80 ms
  `response.output_audio.delta` packets and the transcript/tool-call
  events (OpenAI Realtime shape). Full duplex: the server advances in
  160 ms steps and must be fed audio or silence in real time.
- `GET /v1/realtime/health` — readiness; 2xx once the bundle is loaded.
  `GET /v1/models` lists `nemotron-voicechat`.
- Started and stopped by the voice window (`jarvis-swap out --voice` /
  `in`). `jarvis-swap status` has a `voicechat (8125)` line.

## Configuration

- Compose profile `voice` — it never starts with `docker compose up -d`.
- `VOICE_CALL_ENGINE=voicechat` in `~/.config/jarvis/local.env` (or
  `jarvis-swap out --voice --voice-engine voicechat`) selects it; the
  default stays `moshi`.
- `VOICECHAT_BUNDLE` (default `/root/.cache/huggingface/voicechat-q4km`)
  and `VOICECHAT_ARGS` (extra `nemo-speech serve` flags, e.g. `--api-key`)
  — container environment, read by `docker/voicechat/entrypoint.sh`.
- `VOICECHAT_LOAD_WAIT_S` (600) in `scripts/jarvis-swap` — how long
  `out --voice` waits for the health 2xx.
- `NEMO_SPEECH_REF` — Dockerfile build arg (default `main`); pin it to a
  commit when the image is first built.
- `runtime: nvidia`, `NVIDIA_VISIBLE_DEVICES: all`, `shm_size: 8gb`.
- Registry: `voicechat-11b` in `config/models.yaml` (enabled, role
  executor, capability `voice-call`, gpu) so it shows in the model list.
- Licence: OpenMDW-1.1, no field-of-use limit (the vc-1 spike report (PR #396)).

## Data

- `/opt/jarvis-voicechat/hf` → `/root/.cache/huggingface`: the HF
  download of `nvidia/NVIDIA-NemotronLabs-VoiceChat-11B` and the converted
  bundle `voicechat-q4km` (11.1 GB).

## Deploy

Image: `docker compose build voicechat` (multi-stage: CUDA 13 devel builds
NeMo-Speech.cpp for sm_89, CUDA 13 runtime ships the binary).
Prefetch + convert OUTSIDE a window (the entrypoint refuses to convert):
download the model into `/opt/jarvis-voicechat/hf`, then run NeMo-Speech.cpp's
`convert_model.py nvidia/NVIDIA-NemotronLabs-VoiceChat-11B --outfile
/opt/jarvis-voicechat/hf/voicechat-q4km` (profile `q4_k_m`, the default).
The service itself is not started by hand — the voice window does it.

## Verify live

NOT YET VERIFIED LIVE (needs the 4090 free = a window, and the bundle):
during a window with `VOICE_CALL_ENGINE=voicechat`,

    curl -s -o /dev/null -w '%{http_code}' http://111.1.2.27:8125/v1/realtime/health

`200` = loaded and serving; `jarvis-swap status` shows the same line.
Outside a window the container is absent and the map shows it down —
expected.

## Failure modes

- vc-1 spike: the server loaded and ran in 14.6 GB but never heard its
  input (digital-silence output, constant user transcript). Until that is
  resolved the engine is not call-ready; keep `VOICE_CALL_ENGINE=moshi`.
- Missing bundle: the entrypoint exits 1 at once and `out --voice` fails
  its readiness wait — prefetch per Deploy.
- Never leave it running next to the brain: `jarvis-swap in` and the
  game/capability conversions `docker stop jarvis-voicechat`.
