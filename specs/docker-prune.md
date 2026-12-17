---
id: docker-prune
name: Docker prune (6-hourly)
summary: Every 6 hours, deletes the Docker build cache and dangling images so deploys never fill the system disk.
group: plumbing
kind: timer
status: active
compose: []
units: [jarvis-docker-prune.service, jarvis-docker-prune.timer]
binaries: [scripts/jarvis-docker-prune, scripts/install_docker_prune.sh]
ports: []
health: ""
docs: []
---

## Purpose

Docker's build cache grew past 160 GB and filled the system drive on
2026-12-16, stalling deploys ("no space left on device") and corrupting
RabbitMQ's state. Nobody minds slower image builds, so the cache is wiped
on a schedule instead of kept.

## Interfaces

- `/usr/local/bin/jarvis-docker-prune` (from `scripts/jarvis-docker-prune`):
  prints disk use, runs `docker builder prune -af` and `docker image prune -f`
  (dangling images only), prints disk use again. `DRY=1` only reports.
- `jarvis-docker-prune.timer`: 00:20, 06:20, 12:20 and 18:20 daily, up to 5 min
  random delay, `Persistent=true`. Runs `jarvis-docker-prune.service` as
  `agent` (docker group).
- It never runs `image prune -a`: unused tagged images are the rollback
  targets of `jarvis-deploy-apply` (a rollback failed with "No such image"
  on 2026-12-16).
- `jarvis-deploy-apply` also runs `docker builder prune -af` once, right
  before it builds container images (specs/jarvis-deploy-apply.md).

## Configuration

- `DRY=1` (set in the unit's `Environment=`) — report only, remove nothing.
- No env files, no secrets.

## Data

- Nothing persistent. Removes Docker build cache and dangling images only.

## Deploy

    scripts/install_docker_prune.sh      # needs sudo, run once by hand
    journalctl -u jarvis-docker-prune.service -n 20

Undo: `sudo systemctl disable --now jarvis-docker-prune.timer`.

## Verify live

    systemctl list-timers 'jarvis-docker-prune*' --no-pager
    journalctl -u jarvis-docker-prune.service -n 20   # before/after disk use

## Failure modes

- Volumes are never touched (the 105 GB of Docker volumes hold databases).
- A prune running during a build skips the cache that build is using.
