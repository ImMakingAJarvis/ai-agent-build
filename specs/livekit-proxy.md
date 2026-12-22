---
id: livekit-proxy
name: LiveKit TLS proxy (wss for the browser)
summary: Caddy terminating TLS on :7443 with the self-signed voice cert and reverse-proxying to the livekit server, so the HTTPS browser page can use a wss:// LiveKit websocket.
group: face
kind: container
status: active
compose: [livekit-proxy]
units: []
binaries: []
ports: ["7443 (LAN — HTTPS/WSS, TLS termination for the LiveKit client websocket)"]
health: tcp://livekit-proxy:7443   # compose network name — see Verify live
docs: [docs/work-board/livekit-voice-plan.md, docs/services.md]
restart_on: [config/livekit/]
depends_on:
  - to: livekit
    why: "reverse_proxy target — the signaling WS on :7880 inside the compose network"
---

## Purpose

The TLS terminator for the LiveKit voice plan
(docs/work-board/livekit-voice-plan.md, card livekit-5). The browser
page is served over HTTPS by jarvis-voice (:8443) — the microphone
needs a secure context — so the LiveKit client's signaling websocket
must be `wss://` too. This container runs `caddy:2`, terminates TLS on
:7443 with the existing self-signed cert (`~/.config/jarvis/tls`, the
same cert jarvis-voice uses) and reverse-proxies to the livekit
server's signaling port (:7880) inside the compose network.

Only signaling passes through: WebRTC media (UDP 50000-50100) goes
directly to the SFU, which advertises it via ICE.

## Interfaces

- `https://<box>:7443/` → proxied to `livekit:7880` → plain-text
  `OK` (the check below); the same port carries the client signaling
  WebSocket (`wss://<box>:7443`), WebSocket-aware through the proxy.
- No dependencies of its own beyond `depends_on: livekit` (start order
  only; it serves whoever connects).

## Configuration

- `config/livekit/Caddyfile` (bind-mounted ro at `/etc/caddy/Caddyfile`):
  `:7443 { tls /certs/voice.crt /certs/voice.key; reverse_proxy
  livekit:7880 }`.
- Certs: `/home/agent/.config/jarvis/tls` bind-mounted read-only at
  `/certs` (host path absolute, like the other cert mounts in the
  compose file). `voice.crt` is 0644 and `voice.key` 0600 owned by
  `agent`; the caddy container runs as root and reads both.
- The Caddyfile lives in the repo, so a change reaches the container
  after `docker compose up -d livekit-proxy` (recreates on the file
  change? no — the file is bind-mounted ro; a plain `restart
  livekit-proxy` is enough for config edits, `up -d` for compose
  edits).

## Data

- Nothing persistent: TLS state and the reverse proxy are in-memory.
  No volumes beyond the two read-only mounts.

## Deploy

    docker compose up -d livekit-proxy

from the deploy tree (`/home/agent/deploy/ai-agent-build`, project
`ai-agent-build`; `jarvis-stack` runs `up -d` at boot). Image pinned by
tag only: `caddy:2` (per the plan card; caddy:2 is the stable 2.x
line).

Live-verified 2026-12-13 from the job worktree (project `livekit-5`,
proxy attached to the deploy tree's network so `livekit` resolved,
then taken down again so the container name does not collide with the
deploy tree's project on the post-merge `up -d`).

## Verify live

    curl -sk https://localhost:7443    # prints OK
    docker logs jarvis-livekit-proxy   # serving :7443, cert loaded, no errors

The map's probe for this node is `tcp://livekit-proxy:7443`. Every
`health:` target is dialled **from inside the dashboard container**
(`/api/map/health`), so it must name a compose service or
`host.docker.internal` — `localhost` there is the dashboard itself and
reads as "connection refused" for a perfectly healthy proxy (it did,
until 2026-12-22).

The cert is **self-signed**: the browser must trust it for :7443 too —
open `https://<box>:7443` once in the browser the voice page will use
and accept the certificate warning, otherwise the `wss://` connect
from the HTTPS page fails silently (mixed-content / unknown-issuer).
`curl -sk` skips verification and so does not prove browser trust.

## Failure modes

- Browser rejects `wss://` with an SSL error on first use → the cert
  was not accepted for :7443 in that browser; open
  `https://<box>:7443` and accept it (see Verify live).
- 502 from the proxy → `livekit` not reachable by name (server down,
  or the proxy is on a different compose network than the server).
- `tls` paths wrong in the Caddyfile → caddy exits at startup
  ("loading assets ... no such file"); check the `/certs` mount.
- Caddy caches config: after editing `config/livekit/Caddyfile`,
  `docker compose restart livekit-proxy` (the bind-mounted file is
  re-read on start).