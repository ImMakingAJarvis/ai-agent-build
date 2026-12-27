---
id: jarvis-modelfetch
name: Model downloader (jarvis-modelfetch)
summary: Downloads GGUF models from Hugging Face to the model drive as code, and records where every model file lives.
group: resources
kind: host-service
status: active
units: [jarvis-modelfetch.service]
binaries: [scripts/jarvis-modelfetch, scripts/install_modelfetch.sh]
ports: ["— (no listener)"]
docs: [docs/benchmark-runner.md, docs/model-retention.md]
depends_on: []
---

## Purpose

Add a model to homeai from the dashboard, with no LLM in the path. The
Models section of `/benchmarks` finds a model and writes a request; this
service downloads it, because the dashboard container does not mount the
model drive. It also lists the models already on the drives. Downloading a
model does not load it, register it in `config/models.yaml` or create a
benchmark recipe.

## Interfaces

- `jarvis-modelfetch serve [--once]`, `jarvis-modelfetch list` (size and
  path of every model found).
- `DATA/requests/<unixnano>-<download|cancel>.json`, written by the dashboard
  (internal/dashboard/modelfetch.go):
  `{"action":"download","repo":"org/name","files":["x.gguf"]}` or
  `{"action":"cancel","id":N}`. Taken within 2 s; a bad one moves to
  `requests/rejected/` with a `.reason` file.
- `DATA/library.json`, rewritten every 2 s: `{updated, store, free_bytes,
  keep_free_bytes, downloads[], models[]}`. A download has `{id, repo, names,
  state, error, done_bytes, total_bytes, path}`, state one of `queued
  downloading checking done failed cancelled`. A model has `{name, path,
  files, size, repo, modified}`; the parts of a split model are one entry.
  The dashboard treats a file older than 60 s as the service being down.
- Hugging Face, HTTPS: `/api/models/<repo>?blobs=true` for the revision, sizes
  and sha256, then `/<repo>/resolve/<revision>/<file>`.

## Rules

- `.gguf` only. Names are checked so nothing can be written outside
  `STORE/library/<org>/<repo>/`. Downloaded files are never executed.
- One download at a time, into `<file>.part`. A dropped connection or a
  restart resumes it. The file gets its real name only after its sha256
  matches; on a mismatch it is deleted.
- Refused up front when it would leave less than 100 GB free.
- Cancelling deletes the partial file. Nothing else is ever deleted, and
  existing models are only read. Manual, owner-gated retention for models
  on the drives: `docs/model-retention.md` (keep-list, candidate rule).

## Configuration

- `MODELFETCH_STORE` (`/mnt/data2t/models`), `MODELFETCH_SCAN` (other places
  to list, colon separated), `MODELFETCH_KEEP_FREE_GB` (100),
  `MODELFETCH_DATA`, `MODELFETCH_POLL_S`, `MODELFETCH_HF_URL`.
- `/home/agent/.config/jarvis/modelfetch.env` (optional): `HF_TOKEN`, for
  gated models. It is sent to Hugging Face only, not to the host a download
  redirects to.
- Kill switch: `/var/lib/jarvis/modelfetch.disabled`.

## Data

- `~/.local/share/jarvis/modelfetch/`: `downloads.json` (the queue and the
  newest 20 ended downloads), `library.json`, `requests/`.
- `STORE/library/<org>/<repo>/<file>.gguf`, with `<file>.gguf.source.json`
  beside it: repository, revision, sizes, checksums.
- Log: `~/.local/state/jarvis/modelfetch.log`.

## Deploy

    scripts/install_modelfetch.sh     # binary + unit, enable, start

The first install is by hand, as for any new unit
(specs/jarvis-deploy-apply.md). The user `agent` needs write access to
`/mnt/data2t/models`.

## Verify live

    systemctl is-active jarvis-modelfetch && jarvis-modelfetch list
    curl -s http://111.1.2.27:8080/api/models/library   # alive:true, present:true

The list shows the brain's weights and the other models on the drives.

First install verified live 2026-12-22 (`scripts/install_modelfetch.sh`):
the unit is active and enabled; `library.json` appears within seconds and
is rewritten every 2 s (75 models found on the drives at install time,
973 GB free); `GET /api/models/files?repo=…` returns the quants with
label, size and a fit hint; and one real download through
`POST /api/models/download` (ggml-org/models,
`tinyllamas/stories15M-be.Q8_0.gguf`, 26,671,328 bytes) went queued →
downloading → done in ~6 s. The file landed at
`STORE/library/ggml-org/models/tinyllamas/` under its real name with a
`.source.json` beside it; its sha256 (`ddaf00a2…c6e24aa`) matches the
source metadata and was re-checked independently with `sha256sum`. That
27 MB test file is still in the library — harmless, delete by hand if
you want it gone.

## Failure modes

- The 2 TB drive is not mounted: the unit does not start, so nothing lands on
  the root disk. The page says the service is down.
- Hugging Face or the network is down: ten tries in a row without progress,
  then the download fails; "Try again" resumes from the partial file.
- A gated model without a token: the download fails and says so.
