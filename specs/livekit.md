---
id: livekit
name: LiveKit server
summary: LiveKit SFU (signaling + media) for the LiveKit voice plan — the room server the voice agent and the browser connect to.
group: face
kind: container
status: active
compose: [livekit]
units: []
binaries: []
ports: ["7880 (LAN — signaling HTTP/WS; wss via livekit-proxy :7443)", "7881 (LAN — RTC/ICE TCP fallback)", "50000-50100/udp (LAN — media, RTP)"]
health: http://livekit:7880
docs: [docs/work-board/livekit-voice-plan.md, docs/livekit-voice.md, docs/services.md]
restart_on: [config/livekit/]
depends_on: []
---

## Purpose

The LiveKit server (SFU) for the LiveKit voice plan
(docs/work-board/livekit-voice-plan.md, card livekit-3): the room server
the browser page (via the TLS proxy, livekit-proxy) and the Python
livekit-agent (specs/livekit-agent.md, card livekit-4) connect to — room
`jarvis`, WebRTC media. This card only adds the server itself; the agent,
the proxy and the voice-service endpoints are separate cards (the proxy
shipped as card livekit-5, `specs/livekit-proxy.md`).

## Interfaces

- `GET /` on :7880 — plain-text `OK` (the health probe; the same port
  carries the client signaling WebSocket).
- :7881/tcp — RTC/ICE TCP fallback; :50000-50100/udp — media (RTP),
  per `config/livekit/livekit.yaml`.
- No dependencies of its own (`depends_on` empty): it serves whoever
  connects; the livekit-agent (card livekit-4) is the only client for now.

## Configuration

- `config/livekit/livekit.yaml` (bind-mounted ro at `/etc/livekit.yaml`):
  `port: 7880`, `rtc.tcp_port: 7881`, `rtc.port_range_start/end:
  50000/50100`, `use_external_ip: false`, `logging.level: info`.
- Keys are NOT in the yaml: the server reads `LIVEKIT_KEYS` from the
  environment. Compose interpolates `${VARS}` from the shell/.env only —
  never from `env_file` — so `LIVEKIT_KEYS` is set directly in
  `~/.config/jarvis/local.env` (the service's env_file, not committed).
  The format must be exactly `key: secret` **with the space after the
  colon**, double-quoted in the file (`LIVEKIT_KEYS="key: secret"`) because
  bash also sources it — the server rejects `key:secret` ("Could not parse keys, it
  needs to be exactly, \"key: secret\", including the space") and
  crash-loops. `LIVEKIT_API_KEY` / `LIVEKIT_API_SECRET` in the same file
  are used by the livekit-agent (card livekit-4) to authenticate its
  worker connection; this service does not read them.
- No `node_ip` in the config: livekit-server does NOT expand `${VAR}`
  inside the yaml (it parses the literal as an IP and refuses to start —
  tested 2026-12-12), and the box IP must not be hardcoded into a repo
  file. Set it per box instead: `NODE_IP=<box LAN IP>` in local.env
  (livekit-server reads `$NODE_IP`, same as `--node-ip`), then
  `docker compose up -d --force-recreate livekit`. Unset, the node
  advertises its container IP (172.18.0.x) in ICE candidates — fine for
  on-box clients, but LAN browsers fail with "could not establish pc
  connection" (signaling works, media does not; seen 2026-12-14).

## Data

- Nothing persistent: rooms and participants are in-memory; a restart
  empties them. No volumes beyond the read-only config file.

## Deploy

    docker compose up -d livekit

from the deploy tree (`/home/agent/deploy/ai-agent-build`, project
`ai-agent-build`; `jarvis-stack` runs `up -d` at boot and re-runs on
`systemctl start jarvis-stack`). Image pinned:
`livekit/livekit-server:v1.14.0` (the newest v1.x tag on Docker Hub as
of 2026-12-12).

Live-verified 2026-12-12 from the job worktree (project `livekit-3`),
then taken down again so the container name `jarvis-livekit` does not
collide with the deploy tree's project on the post-merge `up -d`.

## Verify live

    curl -s localhost:7880        # prints OK
    docker logs jarvis-livekit    # "starting LiveKit server" line, no key/config errors

The card's check (`docker compose up -d livekit && curl -s
localhost:7880` → `OK`) passed on 2026-12-12: server log shows
`version 1.14.0, portHttp 7880, rtc.portTCP 7881, portICERange
[50000, 50100]`.

## Failure modes

- `node_ip: ${LIVEKIT_NODE_IP}` in the config → "could not parse config:
  invalid ip ${LIVEKIT_NODE_IP}" and a crash loop (no env expansion in
  the yaml). Removed; see Configuration.
- `LIVEKIT_KEYS` without the space after the colon → "Could not parse
  keys" crash loop. The format is `key: secret`, exactly.
- `LIVEKIT_KEYS=key: secret` **unquoted** in `local.env` → every local
  brain round fails in 1 s with exit 127 (`agent-local` sources
  `local.env` in bash, which runs the secret as a command). Quote it:
  `LIVEKIT_KEYS="key: secret"` — compose's env_file and systemd strip the
  quotes, so the server still gets the space. (2026-12-13: livekit-4/5
  failed this way and the local queue stalled ~14 h.)
- env_file changes need `docker compose up -d --force-recreate livekit`
  (or down/up) — a plain `restart` keeps the old environment.
- Node advertises the container IP until `NODE_IP` is set in local.env:
  LAN browsers get unreachable ICE candidates for media (signaling still
  works; the page says "could not establish pc connection").