---
id: bench
name: T2I benchmark service (jarvis-bench)
summary: Picks the next art model — candidate models × fixed prompt set, blind swipe voting, per-model metrics (in progress).
group: media
kind: container
status: optional  # up only inside a photo swap window — see Verify live
compose: [bench]
binaries: [scripts/install_bench.sh]
deploy_on: [bench/, scripts/install_bench.sh]
ports: ["8121 (127.0.0.1)"]
health: http://bench:8121/health
docs: [docs/art-model-options.md]
depends_on: []
---

## Purpose

The text-to-image benchmark (T2I plan, Plane project T2I). Skeleton +
20-prompt set so far: FastAPI, SQLite, YAML model/prompt config. It runs
in the swap window alongside art.

## Interfaces

- `GET /` — self-contained HTML status page (model/prompt counts,
  status breakdown, last run, config errors, grid of recent bench
  images). No external assets; timestamps render in the viewer's local
  zone. Loopback-only like the port binding.
- `GET /health` (includes GPU free VRAM), `GET /api/status`.
- `GET /api/images` — recent generated PNGs in `/var/lib/jarvis/bench/imgs`
  (name, size, mtime; newest first, `limit` ≤ 200).
- `GET /img/{name}` — one generated PNG (basename-safe regex, no traversal).

## Configuration

- `BENCH_HOST`, `BENCH_PORT`. Kill switch: `touch
  /var/lib/jarvis/bench.disabled` (idles, API 503).
- Code from `/opt/jarvis-bench` (reuses the `jarvis/art:local` image).

## Data

- DB `~/.local/share/jarvis/bench/bench.db`; images and weights
  `/var/lib/jarvis/bench/{imgs,models}`.

## Deploy

    scripts/install_bench.sh      # copies code and input assets to /opt/jarvis-bench

`deploy_on` makes `jarvis-deploy-apply` run this installer when bench code,
assets or the installer changes. It refreshes the pinned copy without
starting or restarting the container; the next swap window uses it.

## Verify live

Only meaningful inside a photo swap window: bench rides along with art
(`jarvis-swap out` starts both, `jarvis-swap in` stops both), so it is
`status: optional` and the System map keeps its dot neutral between
windows instead of counting it down.

    curl -s 127.0.0.1:8121/health
    # the status page, checked from inside the container (the art image
    # has no curl):
    docker exec jarvis-bench python3 -c \
      "import urllib.request; r = urllib.request.urlopen('http://127.0.0.1:8121/'); print(r.status, r.headers['content-type'])"

## Failure modes

- The installer did not deploy `bench/imgs`, so input assets never
  reached the runtime (fixed 2026-11-17, PR #257).
- A stale `/opt/jarvis-bench` can keep loading the old sample prompt set
  after the 20-prompt merge (2026-12-12); `deploy_on` now refreshes it on
  bench code, asset or installer changes.
