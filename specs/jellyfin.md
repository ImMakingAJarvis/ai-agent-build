---
id: jellyfin
name: Jellyfin (Reel baseline)
summary: Stock Jellyfin media server with NVENC — the day-1 Plex alternative for the Reel plan.
group: media
kind: container
status: active
compose: [jellyfin]
ports: ["8096 (LAN)"]
health: http://jellyfin:8096/health
docs: [docs/reel/jellyfin-baseline.md, docs/reel/decisions.md]
depends_on:
  - to: nas
    why: "real media library: the NAS Plex share is reachable but empty (2026-12-21); demo library in use"
---

## Purpose

Reel P0 (2026-11-04, PR #151): Jellyfin 12.4 with 4090 NVENC transcoding,
Movies and TV libraries. Currently serves a demo library; the NAS media
share is a later swap-in.

## Interfaces

- Web UI and API on :8096 — `http://111.1.2.27:8096` from the LAN (this
  box; **not** 111.1.2.222, which is the NAS/Plane box and does not serve
  8096). 12.x API: no `/api` prefix, `Authorization: MediaBrowser ...`
  header. Only `/System/Info/Public` and `/web/` are keyless.

## Configuration

- Config `/var/lib/jarvis/jellyfin/config`; admin creds in
  `~/.config/jarvis/jellyfin.env` (never committed). **Those creds are
  stale — see Failure modes.**

## Data

- Config dir above; media read-only from `/var/lib/jarvis/jellyfin/demo`
  (3 synthetic clips, 51 MB). The NAS is *not* a data source yet: the
  mounted `/mnt/jarvis` is `JarvissFolder` (backups/setup, spec `nas`), and
  the NAS's media share `Plex` is empty.

## Deploy

    docker compose up -d jellyfin

## Verify live

    curl -s 127.0.0.1:8096/health
    curl -s http://111.1.2.27:8096/System/Info/Public   # keyless; confirms version

Admin-API checks (library folders, item counts, `POST /Library/Refresh`)
need a working token; with the stale one they all return 401.

## Failure modes

- **Admin API 401 with the recorded credentials** (found 2026-12-21):
  `/System/Info`, `/Library/VirtualFolders` and `/Items` all reject the
  stored `JELLYFIN_TOKEN`, and `/Users/Authenticate` rejects the stored
  user/password too. The server itself is healthy (`/System/Info/Public`
  200). Re-issue the token from the Web UI and refresh
  `~/.config/jarvis/jellyfin.env`; until then no admin-API verification or
  library rescan can run.
- **No real media**: the NAS media share `Plex` is empty and `/mnt/jarvis`
  holds backups, not media (2026-12-21). The demo library is therefore the
  in-use state, per the job's fallback clause. An older record here named
  the share `Jarviss`/`jarvissdrive` and called `Plex` access-denied — both
  wrong now; see `docs/reel/jellyfin-baseline.md` → Libraries.
