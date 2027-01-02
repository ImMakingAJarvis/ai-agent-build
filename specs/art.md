---
id: art
name: Art service (photo generation + gallery)
summary: Z-Image-Turbo text-to-image, FLUX.2 klein reference images and the Ideogram 4.6 Dev fp8 image editor on the 4090, plus the LAN photo gallery with a send form.
group: media
kind: container
status: optional  # up only inside a photo swap window — see Verify live
compose: [art]
binaries: [scripts/art_service.py, scripts/install_art.sh, scripts/install_klein.sh, scripts/install_ideogram.sh, scripts/jarvis-art, scripts/test_art_service.py]
deploy_on: [scripts/art_service.py, scripts/install_art.sh]
ports: ["8120 (LAN — gallery)"]
health: http://art:8120/health
docs: [docs/art-model.md, docs/brain-swap.md]
depends_on:
  - to: dashboard
    why: "the gallery's Assist and Send buttons call the dashboard photo API"
---

## Purpose

Photo generation. Z-Image-Turbo 6B for text-to-image; FLUX.2 [klein] 4B
lazy-loaded when a reference image is attached. Ideogram 4.6 Dev fp8
(9.3B) is the image editor, asked for with `"model": "ideogram"`: refs are
the images to edit (output keeps the first ref's size unless `size` is
given), no refs = text-to-image. It loads from Ideogram's own `ideogram4`
package (Diffusers has no fp8 loader), sits fully on the GPU (~20 GB, no
offload, 12 steps, prompt sent as written, snapback on) and is unloaded
before a Z-Image or klein generation. Needs ~12 GB free VRAM, so
it effectively runs only in a swap window (it waits for free VRAM, then
503s with free-vs-needed numbers). Serves the gallery at
`http://111.1.2.27:8120` with timestamps in the viewer's timezone.

## Interfaces

- `POST /generate {prompt, seed?, size?, steps?, model?, refs?}` —
  `model` is `zimage` (default), `klein` (default when refs are given) or
  `ideogram` (edit the refs / text-to-image); the reply and sidecar JSON
  carry `model`.
  `GET /health`, `GET /images`, `GET /img/<name>`, `POST /upload`,
  `GET /refs/N`, gallery `GET /`.
- Go client: `GenerateWith(ctx, prompt, size string, opt Options, refs
  []string)` accepts `Options{Model, Seed, HasSeed}`; `ModelZImage`
  (`"zimage"`) and `ModelKlein` (`"klein"`) are the allowed model names.
  `seed` is sent when `HasSeed` is true (a non-zero `Seed` also implies it);
  unknown models fail before HTTP. `Generate` and `GenerateRef` retain their
  existing request bodies.
- Sizes: aspect tokens (`16x9`, `9x16`) or pixels, long side ≤ 1024.

## Configuration

- `LISTEN_PORT`, `ART_VRAM_WAIT_S`, `ART_MIN_FREE_MB`.
- Ideogram: `ART_IDEOGRAM_DIR`, `ART_IDEOGRAM_STEPS` (12),
  `ART_IDEOGRAM_MIN_FREE_MB` (21000, first load only). The image pins the
  package with build arg `IDEOGRAM_REF` (default `main`). No Hive
  moderation keys are set, so nothing is sent off the box.
- Code is bind-mounted from `/opt/jarvis-art`.

## Data

- Models `/var/lib/jarvis/art/model` (Z-Image) and
  `/var/lib/jarvis/art/models` (klein), both on the 1 TB SSD; Ideogram
  in `/mnt/data2t/models/ideogram-4.6-dev-fp8` — the 2 TB drive is the
  model storage for new models (mounted read-only); outputs + sidecar JSON
  `/var/lib/jarvis/art/out`.

## Deploy

    scripts/install_art.sh        # copies art_service.py to /opt/jarvis-art; art starts only in a swap window

`deploy_on` makes `jarvis-deploy-apply` run this installer when the art
source or installer changes. It refreshes the pinned copy without starting
or restarting the container.

Klein weights: `scripts/install_klein.sh`. Ideogram weights:
`scripts/install_ideogram.sh` (gated — accept "Ideogram 4.6 Non-Commercial"
on the `ideogram-ai/Ideogram-4.6-dev-fp8` page with the box's HF account
first; ~18 GB, magic-prompt LoRA skipped). After a Dockerfile change:
`docker compose build art`.

## Verify live

Only meaningful inside a swap window: art is `status: optional` on the
map for exactly that reason — `jarvis-swap out` brings it up
(`docker compose up -d art bench`) and `jarvis-swap in` stops it again,
so "down" between windows is the normal state, not a fault. The map's
dot stays neutral for an optional node whose probe fails.

    curl -s 127.0.0.1:8120/health    # ideogram_weights / ideogram_loaded
    curl -s 127.0.0.1:8120/generate -H 'content-type: application/json' \
      -d '{"prompt":"make the square red","model":"ideogram","refs":["<staged>.png"]}'
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8120/

## Failure modes

- Instant 503 OOM while the brain held the VRAM (2026-11-05, PR #164).
- The container only runs during a window, so the gallery is unreachable
  otherwise (2026-11-09).
- Sync FastAPI endpoint returned an un-awaited coroutine on upload
  (2026-11-08).
- Model load needs ~33 GB RAM; with the brain up that risks OOM.
- A dead pipeline still reports `loaded:true` + `status:"ok"` with a
  non-empty `error` (2026-12-10: "pipeline load failed: CUDA error: out
  of memory") — `jarvis-swap`'s load check (`art_health_ok`) and
  `internal/art.Client.Health` require loaded:true AND status:"ok" AND
  no error, so such a window or worker wait aborts instead of being
  reported as successful.
- Ideogram is fully GPU-resident: it cannot run while the brain holds
  VRAM (503 after the wait), and a non-commercial licence covers it
  (fine for home use; no serving it to others).
- A stale `/opt/jarvis-art` can serve the old gallery renderer even after a
  merge (the 2026-12-12 raw-UTC proposal); `deploy_on` now refreshes the
  pinned copy on art source or installer changes.
