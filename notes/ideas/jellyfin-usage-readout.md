# jellyfin-usage-readout — Nobody is watching: 22 days on a 51 MB placeholder, and the real gate is the NAS share

Measured 2026-11-26 (think job). Sources: Jellyfin SQLite DB
(`/var/lib/jarvis/jellyfin/config/data/jellyfin.db`, read-only), config log dir,
`docker-compose.yml`, `docs/reel/jellyfin-baseline.md`, `evb37-demo` container,
`docker stats`.

## What is in the library

- Three synthetic ffmpeg clips, 17.7 MB / 1.5 min each, **51 MB total**:
  `Reel Baseline Demo (2026)` (movie) + `Reel Baseline Show` S01E01/E02.
  All created 2026-11-04; DB `lastMediaAdded = 2026-11-04 18:11` — **no media
  added in 22 days**.
- No NAS mount exists: no CIFS/SMB in `mount`, `/mnt/jarvis` is empty. The
  `Jarviss` share was never created and the existing `Plex` share is
  access-denied for the NAS user (baseline doc, as of 2026-11-06 — still true
  now). **There is no real media on this machine at all.**

## What the logs and DB show since it came up (Nov 4)

- Full activity history (ActivityLogs, 77 rows) fits entirely in
  **Nov 4 18:12 → Nov 6 17:22**:
  - Setup: wizard + libraries Nov 4; one `Jellyfin Web` session (Nov 4, ~16 min).
  - Verification: 31 `agent-verify` sessions from `agent-box` on
    **Nov 6 15:45–17:19**; 2 playback starts + 10 stops inside those windows;
    S01E01 marked played (Nov 6 17:22).
  - **Since Nov 6: zero sessions, zero streams, zero logins. 20 days of nothing.**
- File logs retain only 3 days (Nov 24–26) — older ones are gone; the DB
  activity table is the reliable record. The visible days contain only
  scheduled tasks: daily "Scan Media Library" (0 s, finds nothing),
  trickplay / chapter-image / TMDB-episode refreshes (all "0" items).
  No stream lines.
- Sessions: 32 devices recorded, all `IsActive=0` — none active right now.
- The "reel demo" (`evb37-demo`, `reel:local`) is **not a media server**: it is
  the EVB-37 capability-worker demo (`echo.demo` capability, config at
  `/tmp/capworker-remote-demo`, port 8122 on the docker net only). It streams
  nothing from Jellyfin. So "real viewing on :8096 vs the reel demo" is
  0 vs 0.
- Idle cost of keeping it up: **185 MiB RAM, 0% CPU**.

## Broken thing found on the way

- **The admin credentials in `/home/agent/.config/jarvis/jellyfin.env` no
  longer authenticate**: `/users/authenticate` → 401 (retried with clean JSON
  to rule out escaping), and the saved `JELLYFIN_TOKEN` also 401s on API
  calls. The activity log records a `UserPasswordChanged` on Nov 4 18:21,
  minutes after the wizard completed — the env file apparently holds the
  pre-change password. The documented access path (baseline doc) is dead;
  this readout had to read the DB directly.

## Options / next steps

1. **Fix the credentials (small, doable in one job)**: stop the container,
   replace the admin password hash in `Users` (Jellyfin's PBKDF2-SHA256
   format), restart, then re-write `jellyfin.env` with the working password +
   a fresh API token. ~15 min. Without this, the next agent that touches
   Jellyfin (including the NAS swap) is stuck at 401.
2. **Unblock real media (Nathan's call)**: create the `Jarviss` share on the
   Synology, or grant the NAS user access to the `Plex` share. Then the
   baseline doc's 3 steps apply: mount read-only, add/swap the bind in
   `docker-compose.yml`, trigger `POST /Library/Refresh`. Until then, neither
   Jellyfin nor Reel has anything to show — usage stays zero by construction.
3. **Decide the split with numbers in hand (reel-vs-jellyfin)**: measured
   human-facing usage is 1.5 min of the agent's own verification. Keep stock
   Jellyfin as the plan's day-1 fallback/baseline (cheap: 185 MiB idle), or
   drop it from the stack while Reel's media server matures and re-add it at
   NAS-swap time. The decision changes nothing today; the numbers above are
   the input for it.
4. **Make usage visible without a think job**: add one line to
   `jarvis-stack-status` (or the weekly digest) — "jellyfin: last playback
   <date>, <n> active sessions" (both are one-row DB reads). This readout
   should not need re-running from scratch next month.

## Recommendation

Keep Jellyfin running but treat it as **dormant infrastructure**: usage is
zero by construction because no real media exists, and the gate is the NAS
share, not the server. Order: (1) fix the credentials so the documented path
works again; (2) push Nathan on the share (his side of option 2); (3) when the
share lands, run the baseline-doc swap + scan and re-measure with this same
method (DB activity table + last-playback from `UserData`). Only at that point
does reel-vs-jellyfin become a live question — who streams the real library —
and the answer will come from actual `VideoPlayback` events, not speculation.
