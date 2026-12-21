---
id: kokoro-tts
name: Kokoro voice (Home Assistant TTS)
summary: CPU-only Kokoro neural text-to-speech that Home Assistant uses over the Wyoming protocol.
group: face
kind: container
status: active
compose: [kokoro-tts]
units: []
binaries: []
ports: ["10210 (all interfaces)"]
health: tcp://kokoro-tts:10210
docs: [docs/services.md]
depends_on: []
---

## Purpose

A more natural local voice for Home Assistant than its Piper add-on. It
runs on the CPU and reserves no GPU, so it needs no resourced lease and
never swaps the brain out.

## Interfaces

- Wyoming protocol (TCP) on :10210. In Home Assistant add the "Wyoming
  Protocol" integration with the box's LAN address and port 10210, then
  pick its voice in the Assist pipeline. The port has no authentication.

## Configuration

- Image `nordwestt/kokoro-wyoming:1.1.0` (third party; no license file
  found in its repo). Model and voices ship inside the image.
- `cpus: 4`, `mem_limit: 4g` so it cannot starve the other services.

## Data

- Nothing persistent.

## Deploy

    docker compose pull kokoro-tts && docker compose up -d kokoro-tts

The image is about 2.4 GB compressed.

## Verify live

    docker logs jarvis-kokoro-tts

The System map probes `tcp://kokoro-tts:10210` from the dashboard container
(a bare TCP connect counts as up) — the kokoro node's dot on /map goes green
there. In Home Assistant the voice shows up as the `tts.kokoro` entity.

Then speak a test sentence from Home Assistant's voice assistant settings.

## Failure modes

- Home Assistant cannot connect: the container is down, or :10210 is blocked.
- Slow replies: measured 2026-12-15 on the box CPU (4 cores), first sound 1.2 s for a short sentence, 2.4 s for a three-sentence reply (8.8 s of audio in 6.5 s).
