---
id: jarvis-stack
name: Stack boot unit (jarvis-stack)
summary: Oneshot that runs docker compose up -d for the whole stack at boot.
group: agent
kind: host-service
status: active
units: [jarvis-stack.service]
binaries: [scripts/install_stack.sh]
ports: ["— (oneshot)"]
docs: [docs/services.md, scripts/oss-inventory, scripts/oss-scrub-scan, scripts/oss-deadcode]
depends_on: []
---

## Purpose

Belt and braces over the containers' restart policies: at boot it runs
`docker compose -p ai-agent-build -f /home/agent/deploy/ai-agent-build/docker-compose.yml up -d`
as a oneshot with `RemainAfterExit=yes`.

## Interfaces

- `systemctl start jarvis-stack` re-runs `compose up -d` (also recreates
  deliberately stopped containers).

## Configuration

- The compose file in the deploy tree `/home/agent/deploy/ai-agent-build` (BOX-11; refreshed on every merge by `jarvis-repo-refresh`, never the agent's working checkout); project name
  `ai-agent-build`.
- `EnvironmentFile=-/home/agent/.config/jarvis/rabbitmq-pass.env` —
  docker-compose.yml interpolates `RABBITMQ_PASS` (`:?`); the file is
  written 0600 by `scripts/jarvis-rabbit-env` (specs/rabbitmq.md). The
  optional `-` keeps the unit loadable unprovisioned; compose then fails
  with the `:?` message.

## Data

- None.

## Deploy

    scripts/install_stack.sh

## Verify live

    systemctl status jarvis-stack --no-pager | head -5
    docker compose ps

## Failure modes

- Containers that dockerd starts before this unit can come up with no
  network (the 2026-11-05 zombie engine).
- **Profile-gated services are skipped by `up -d`.** A plain `docker compose
  up -d` does not start services behind a `profiles:` key, so `engine-voice`,
  `moshi`, `voicechat` (profile `voice`) and `wake-queue` (profile `optional`)
  are never created by this unit — intended. `plane-sync` also carries
  `profiles: ["loop"]` while running, so the boot unit skips it and it survives
  a reboot only through dockerd's `unless-stopped`; if its container is removed
  this unit will not bring it back (`docker compose --profile loop up -d
  plane-sync`).
- **No mount ordering for `/mnt/ssd1t`.** The unit is `After=docker.service`,
  and `docker.service` has a `RequiresMountsFor=/mnt/data2t` drop-in but none
  for `/mnt/ssd1t` — the disk holding the brain weights (`/mnt/ssd1t/
  strata-brain`) and the fstab-bound art/bench/vlm model dirs. `/mnt/ssd1t`
  mounts `nofail`, so a slow mount lets dockerd start against an empty path
  and the engine finds no model. Raised as a proposal; see docs/services.md
  "What a reboot does *not* protect".
