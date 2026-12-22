---
id: audio-transcribe-worker
name: audio.transcribe worker (Whisper, CPU)
summary: Transcribes audio clips on the CPU with faster-whisper, alongside the brain.
group: capability
kind: container
status: active
compose: [audio-transcribe-worker]
binaries: [cmd/audio-transcribe-worker]
ports: ["— (no listener)"]
docs: [docs/benchmarks/audio-transcribe-whisper-benchmark.md, docs/event-driven.md]
depends_on:
  - to: rabbitmq
    why: "consumes cap.audio.transcribe"
  - to: resourced
    why: "RAM lease per consume session"
---

## Purpose

EVB-22. faster-whisper small (int8) on the CPU — chosen over whisper.cpp
at 3.6× the speed and equal or better WER. No GPU, so it never needs a
window. Per-clip JSON + txt + index.json in the Result.

## Interfaces

- Consumes `cap.audio.transcribe`; input refs are audio files. Submit with
  `--input-ref <clip>` (repeatable), `--out-dir <dir>`, `--reply-to
  flow.<job-id>`, `--corr <id>`; the Result carries `count`, `segments`,
  `total_duration_s` and `index_file`.
- The out dir must be somewhere the container can write: `/home/agent/
  .local/share/jarvis` is bind-mounted in, so anything under it works.

## Configuration

- `AT_THREADS`, `RABBITMQ_URL`, `RESOURCED_URL`, `CAPABILITIES_FILE`.
- `AT_OUT_DIR` — artifact root for requests that carry no out dir. Default
  `~/.local/share/jarvis/artifacts`; the live worker writes per-run
  subdirectories under `…/artifacts/cap-audio.transcribe/<run>/`.
- Models from `/opt/jarvis-whisper` (ro), one CT2 directory per model
  (`models/small/{model.bin,config.json,tokenizer.json,vocabulary.txt}`),
  selected by `AT_MODEL` (default `small`).

## Data

- Per request, in the out dir: `<stem>.json` (the faster-whisper result —
  `file, language, language_probability, duration, segments[], text,
  model_load_seconds, transcribe_seconds, threads, beam_size`),
  `<stem>.txt` (the plain-text transcript), and `index.json` (one entry per
  clip with both paths plus the full text). The Result's `artifacts` are
  those paths; the idempotency marker is `.done-<corr>`.
- The transcripts are **not** in the vector graph: the memory service
  indexes job dirs, kanban and repo docs, not capability artifacts. A
  transcript becomes searchable only when a round quotes it into its own
  notes or transcript.

## Deploy

    docker compose build audio-transcribe-worker && docker compose up -d audio-transcribe-worker

## Verify live

Submit a known clip and compare the transcript:

    jarvis-mq submit audio.transcribe --input-ref <clip.wav> --reply-to flow.check-$(date +%s) --corr t1
    jarvis-mq results flow.check-<ts>      # claims the Result; read it once

Measured 2026-12-21 (EVB-22 fixtures, `~/.local/share/jarvis/e2e-audio-
transcribe/`): gettysburg-16k.wav (161 s) → 13 segments, 19 s wall incl.
2.1 s model load; cam-frontdoor mp4 with an aac track (20 s) → 2 segments
in 3 s. Both returned status ok with the json/txt/index triple.

## Failure modes

- Without the `av.open` kwarg fix in the image, requests dead-lettered
  (2026-11-10).
- An input with **no audio stream** (a video-only mp4) used to raise an
  opaque PyAV `IndexError: tuple index out of range`, burn all three
  attempts and dead-letter as `transcribe <path>: exit status 1`
  (measured 2026-12-21). transcribe.py now probes for an audio stream
  first and exits 75; the worker answers that with a terminal error Result
  (`reason: no_audio_stream`) and no retry.
- `jarvis-mq results <queue>` **claims** the messages it prints — calling
  it twice loses the Result the first call already took. Read it once.
