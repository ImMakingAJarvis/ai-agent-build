---
id: reel
name: Reel (open source Plex clone)
summary: In-repo Go media server (reel/), CI-green through plan job -5; parked and not deployed.
group: media
kind: cli
status: disabled
compose: []
units: []
binaries: [reel/cmd/reeld]
ports: ["8122 (default REEL_ADDR, only when run)"]
docs: [reel/README.md, docs/reel/decisions.md, docs/reel/jellyfin-baseline.md]
depends_on: []
---

## Purpose

Reel is the repo's from-scratch open-source Plex clone (Gate 1 decisions in
`docs/reel/decisions.md`: Go, MIT, 4090 box). The code in `reel/` is real and
CI-green through plan job -5 (scaffold + OpenAPI v0 + CI, library scanner via
queue, TMDB metadata + artwork cache), but the epic is parked: job -6 (web
UI) failed and jobs -7..-16 are dep-blocked behind it, so Gate 2+ (parity
report, replace/fork call) has not run. Nothing is deployed — Jellyfin
(`specs/jellyfin.md`) remains the household's live server. This spec records
the module's real state so a future round does not mistake CI-green for
"done".

## Interfaces

- `reeld` HTTP API on `REEL_ADDR` (default `:8122`); the OpenAPI v0.1
  contract is `reel/openapi.yaml`; `GET /health`.
- Scan jobs: publishes persistent `reel.scan` messages on the stack's `tasks`
  exchange and consumes its own `reel.scan` queue (one queue, prefetch 1).
- Follows resourced stream events on the `events` exchange (`stream.started`
  with `game: true` pauses scans, `stream.stopped` resumes) and polls
  resourced `GET /state` once at startup.
- Run by hand: `REEL_ADDR=:8122 REEL_DB=/data/reel.db ./reeld`, or the image
  from `reel/Dockerfile`.
- CI: `.github/workflows/reel-ci.yml` — build, vet, lint, tests with a
  coverage profile, OpenAPI spec validation, Docker image build, and a
  contract test against a booted server.

## Configuration

- `REEL_CONFIG` — optional JSON file (fields `addr`, `db_path`, `amqp_url`,
  `resourced`).
- Env overrides: `REEL_ADDR`, `REEL_DB`, `RABBITMQ_URL`, `REEL_RESOURCED`.
- `TMDB_API_KEY` or `REEL_TMDB_KEY` — metadata lookups; without a key scans
  run without metadata. Env only, never committed.
- `REEL_CACHE_DIR` — TMDB cache dir (default `<db dir>/cache`); the NAS
  media mounts are read-only, so the cache lives next to the database.

## Data

- SQLite database (default `reel.db`): users, libraries, items, `item_meta`
  (fetched metadata), `scans` rows.
- On-disk TMDB cache: one JSON file per lookup under `REEL_CACHE_DIR`.
- Safe to delete: the database and cache are disposable. Media files on the
  NAS are never modified — a partial mount must not delete library items.

## Deploy

Not deployed — no compose service, no systemd unit (`specs/github.md`:
"Not deployed from this repo"). To run it by hand:

    cd reel && go build ./cmd/reeld
    REEL_ADDR=:8122 REEL_DB=/tmp/reel.db ./reeld

or `docker build -t reel -f reel/Dockerfile reel`. A real deploy would be a
compose service plus a board move on RCL-1, decided by the owner — not by a
round.

## Verify live

Nothing runs today, so the live check is CI plus a local boot of the
contract test:

    cd reel && go test ./internal/api/ -run TestContract -v
    GH_TOKEN=$(ghapp-token) gh run list --workflow reel-ci.yml --limit 5

CI-green means build, vet, lint, tests with coverage, OpenAPI validation,
the Docker image build and the contract test all passed.

## Failure modes

- The epic stalled at plan job -6 (web UI — browse, search, admin): status
  failed; jobs -7..-16 are parked dep-blocked behind it, and Gate 2+ has not
  run.
- Broker down at startup: reeld retries every 2 s and serves the API
  meanwhile (scans stay queued); a broker death mid-run is recovered by
  resubscribing (the queue is durable).
- TMDB rate limiting: 429 is waited out via `X-RateLimit-Reset` /
  `Retry-After` and retried (≤3 waits); a fetch failure leaves the item
  without metadata and never fails the scan.
