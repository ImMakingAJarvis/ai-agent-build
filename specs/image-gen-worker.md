---
id: image-gen-worker
name: image.generate worker
summary: Capability adapter over the art service — generates a photo inside a swap window and replies with the PNG path.
group: capability
kind: container
status: active
compose: [image-gen-worker]
binaries: [cmd/image-gen-worker]
ports: ["— (no listener)"]
docs: [docs/event-driven.md, docs/brain-swap.md]
depends_on:
  - to: rabbitmq
    why: "consumes cap.image.generate"
  - to: art
    why: "waits for the model, then POST /generate"
  - to: resourced
    why: "12 GB GPU lease — needs_brain_out, so it runs in a window"
---

## Purpose

EVB-20. Consumes `cap.image.generate`, waits (bounded) for the art model
to load, generates (a reference image routes to the klein model), copies
the PNG into the request's out dir and replies with the artifact path,
seed, size and time. `jarvis-photo` forwards `!photo` jobs to it.

## Interfaces

- Consumes `cap.image.generate`; reply on the request's flow queue.
- Optional `model` input: `zimage` or `klein`; any other value is an error.
  With neither `model` nor `refs`, the request still uses Z-Image. With
  `refs` and no explicit `model`, the existing Klein routing is retained.
- Optional `seed` input: an integer (JSON numbers, Go integers, or a decimal
  string); it is forwarded only when present and valid.

## Configuration

- `ART_URL=http://art:8120`, `RABBITMQ_URL`, `RESOURCED_URL`,
  `CAPABILITIES_FILE`.

## Data

- PNGs in the request's out dir; the art service keeps its own copy. The
  SDK's `.done-<correlation_id>` marker caches completed Results; timeout
  Results are published without a marker so a retry can run again.

## Deploy

    docker compose build image-gen-worker && docker compose up -d image-gen-worker

## Verify live

Queue a photo (`!photo a blue square` or `jarvis-jobs add ... -tags photo
-prompt "a blue square"`), let the window open, then check the DM and
`docker logs --tail 20 jarvis-image-gen-worker`.

## Failure modes

- A message without a prompt, with an unknown `model`, or with a non-integer
  `seed` burns its retry budget and dead-letters (by design). At the budget
  the SDK publishes a terminal error Result to the request's ReplyTo before
  dead-lettering, so the waiting forwarder fails with the real reason instead
  of timing out on silence.
- The art service refuses with "not enough free VRAM … (waited 90s for
  the brain to go idle)" when a generation is consumed while the brain is
  still up — e.g. a worker holding a GPU lease granted in an earlier
  window/brain state (job dash-1797872308-c389, 2026-12-21). The refusal
  burns an attempt; three of them dead-letter the request (with the
  notify above).
- Leftover messages on `cap.image.generate` keep a window open with
  nothing useful to do (2026-11-12) — purge stale requests.
- A photo retry reused a correlation id while an older pickup-timeout
  `.done` marker still existed (2026-12-31). The worker replayed that old
  timeout without generating; timeout markers are now ignored and not
  written, while completed Results remain idempotent.
