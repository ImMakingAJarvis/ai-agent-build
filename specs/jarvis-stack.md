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
