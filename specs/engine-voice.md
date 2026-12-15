---
id: engine-voice
name: Voice call engine
summary: A second copy of the brain with a short context, started only for a voice call window.
group: brain
kind: container
status: optional
compose: [engine-voice]
ports: ["11436 (127.0.0.1)"]
health: http://engine-voice:11436/health
docs: [docs/voice-call.md]
depends_on: []
---

## Purpose

The conversational model for a voice call (Nathan, 2026-11-18): the 27B
GGUF with a fresh short context (`--parallel 1 --ctx-size 32768`) so a
call gets fast, short turns. It runs inside a voice swap window: the
brain steps out and this engine takes the GPU. It is a llama.cpp
carve-out — its own image and model path, untouched by the Strata brain.

## Interfaces

- OpenAI-style API + `GET /health` on :11436.
- Started by `jarvis-swap out --voice`; resourced exposes
  `POST/DELETE /window/voice`.

## Configuration

- Compose profile `voice` — it never starts with `docker compose up -d`.
- Own llama.cpp image `jarvis/engine:local` (no longer shared with the
  brain), reading `/opt/jarvis-engine/models/jarvis-brain.gguf` (ro) —
  the old brain model.

## Data

- None of its own (reads `/opt/jarvis-engine/models/jarvis-brain.gguf`).

## Deploy

Its image is `jarvis/engine:local` (the old brain image — the Strata
brain does not use it). It is started and stopped by the voice window,
not by hand.

## Verify live

During a call window:

    curl -s 127.0.0.1:11436/health

Outside a window it is expected to be absent (the map shows it down).
`jarvis-swap status` says so rather than leaving a bare "exited": the
`call (11436)` line carries the exit code and age plus a note —
`idle by design (compose profile "voice")` for a clean stop,
`LAST EXIT FAILED (code N)` for a failed start, `UNEXPECTED — a voice
window is open and this engine is not up` when the window asked for voice
and nothing answered. The dashboard's Machine panel shows the same
reading on its voice-call card (`/html/machine`).

## Failure modes

- New on 2026-11-18; nothing recorded yet.
- Port 11436 is also the default for `ft serve` (FreeToken MoE benches) —
  do not run both.
