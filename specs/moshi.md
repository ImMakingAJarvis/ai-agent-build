---
id: moshi
name: Moshi voice server
summary: Kyutai's full-duplex speech-to-speech model, the default voice-call engine; runs only in a voice swap window.
group: brain
kind: container
status: optional
compose: [moshi]
units: []
binaries: []
ports: ["8124 (LAN)"]
health: http://moshi:8998/
docs: [docs/voice-call.md, docs/moshi-voice-plan.md]
depends_on: []
---

## Purpose

The conversational engine for voice calls (docs/voice-call.md): a 7B
temporal transformer plus the Mimi streaming audio codec (24 kHz in/out,
80 ms frames, ~160 ms theoretical latency), speaking to listening in one
model. bf16 wants ~16-18 GB of the 4090's VRAM, so it runs only inside a
voice swap window — `jarvis-swap out --voice` stops the brain first.
`VOICE_CALL_ENGINE=brain` in `~/.config/jarvis/local.env` switches calls
back to `engine-voice` (the 27B GGUF); the Moshi path is proven live
(2026-12-14: window opened, `moshi is ready (HTTP 200)`, a real call ran
and ELR-139's MOSHI acceptance test passed), so `moshi` is the default
again. `status: optional` here means profile-gated, not aspirational:
the container only exists inside a voice window and its idle exit is
by design.

## Interfaces

- `GET /api/chat` (WebSocket) on :8998 inside the container, :8124 from
  the LAN. The server sends `b"\x00"` first; then binary frames both
  ways — `b"\x01"` + raw opus packets (24 kHz mono, sphn codec) — and,
  server to client only, `b"\x02"` + UTF-8 (Moshi's inner-monologue
  text). One conversation at a time (a server-side lock); a second
  client connects but the server serialises.
- The built web UI (kyutai/moshi-artifacts `dist.tgz`, in-browser echo
  cancellation) is served on the same port at `/`.
- There is no `GET /health`: a 200 on `/` AFTER model load + warmup is
  the readiness signal (loading takes several minutes).
- Started and stopped by the voice window (`jarvis-swap out --voice` /
  `in`); resourced exposes `POST/DELETE /window/voice`.

## Configuration

- Compose profile `voice` — it never starts with `docker compose up -d`.
- `HF_REPO` — compose environment, `kyutai/moshiko-pytorch-bf16`
  (Moshiko, male, default); `kyutai/moshika-pytorch-bf16` is the female
  voice.
- `MOSHI_URL` in `scripts/voice_service.py` — where the voice service
  reaches the server (`http://moshi:8998` inside the network,
  `http://127.0.0.1:8124` from the host).
- `VOICE_CALL_ENGINE` (moshi|brain) in `~/.config/jarvis/local.env` —
  read by both `scripts/jarvis-swap` and the voice service.
- `MOSHI_LOAD_WAIT_S` (default 1200) in `scripts/jarvis-swap` — how long
  `out --voice` waits for the 2xx readiness before giving up; the first
  window also pays the ~15 GB HF download if it was not prefetched.
- `NO_TORCH_COMPILE: "1"` — compose environment. moshi wraps its hot
  modules in `torch.compile`; the image has no C compiler, so inductor's
  first CUDA JIT fails at warmup and the server exits 1. The var makes
  moshi run those modules in eager mode (no rebuild, no gcc, no inductor
  JIT cost in the first window). If eager is ever too slow for real-time
  24 kHz, the fix is `build-essential` in the image, not dropping the var.
- `shm_size: 8gb`, `runtime: nvidia`, `NVIDIA_VISIBLE_DEVICES: all`.

## Data

- `/opt/jarvis-moshi/hf` → `/root/.cache/huggingface`: the model
  (~15 GB) and the web UI download on first start; later windows only
  pay for the load.

## Deploy

Image: `docker compose build moshi` (from `docker/moshi/Dockerfile`,
torch 2.7.1 from the cu126 wheel index, `moshi==0.2.13` from PyPI).
Prefetch the weights outside a window with
`docker run --rm -v /opt/jarvis-moshi/hf:/root/.cache/huggingface
jarvis/moshi:local huggingface-cli download kyutai/moshiko-pytorch-bf16`.
The service itself is not started by hand — the voice window does it.

## Verify live

During a call window:

    curl -s -o /dev/null -w '%{http_code}' http://111.1.2.27:8124/

`200` = model loaded and serving (the page is the web UI). Outside a
window the container is absent and the map shows it down — expected.

## Failure modes

- 2026-12-04 (ELR-141): first window attempt exited 1 during warmup —
  `torch._inductor ... Failed to find C compiler`. moshi's
  `torch_compile_lazy` hit inductor's CUDA JIT and the cuda-runtime base
  image ships no gcc. Fixed with `NO_TORCH_COMPILE: "1"` (eager mode,
  commit f8da4da3); live-verified 2026-12-14 — warmup completed, the
  server reached `Running on http://0.0.0.0:8998`, the window reported
  `moshi is ready (HTTP 200)` and real call frames were served. Eager
  frame handling measured ~30 ms/frame, well inside the 80 ms budget.
- The container keeps its last exit code, and a clean stop and a failed
  start used to read the same in `jarvis-swap status` ("container:
  exited"). As of 2026-12-14 the line carries the exit code and age plus
  a note: `exited (0) … — idle by design` (the normal idle state — these
  engines are compose profile `voice` and never start on their own),
  `LAST EXIT FAILED (code 1)` (the warmup crash above — not seen since
  the eager-mode fix; `jarvis-moshi` last exited 0 on 2026-12-15), or
  `UNEXPECTED — a voice window is open and this engine is not up`. The
  dashboard's Machine panel carries the same reading on its
  voice-call card.
- Readiness has no dedicated endpoint: the dashboard's health probe on
  `/` reads DOWN until the model finishes loading (several minutes), so
  a fresh window shows red briefly.
- The model download happens in the first window if it was not
  prefetched — the window can run out of time; prefetch per Deploy.
