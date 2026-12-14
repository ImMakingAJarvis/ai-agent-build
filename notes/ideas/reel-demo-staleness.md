# reel-demo-staleness — evb37-demo is not a reel demo; it's an EVB-37 capworker dead on a 403 for ~5 days

The backlog premise (line 109 of `config/think-backlog.md`) assumed
`evb37-demo` is a reel deployment built 11-16 and asked whether it serves
stale reel code. It isn't one. The container name comes from the plan
task (EVB-37), and the `reel:local` image is only the base it happens to
run on.

## What it actually is

- `evb37-demo` (created 2026-11-16, the EVB-37/39 e2e demo from PR #254,
  merged) runs `/bin/capworker-remote -config /etc/jarvis/demo.yaml`.
  `docker top` shows that one process and nothing else — no reel binary,
  no web server, no reeld.
- The config (`/tmp/capworker-remote-demo/demo.yaml`) exposes exactly one
  capability: `echo.demo` (builtin echo, 5 s delay). It is a demo of the
  *remote capability-worker* path, not of Reel.
- `reel:local` (built 2026-11-06, 29 MB) is used purely as a base image;
  the entrypoint is overridden and the reel code in it never executes.
  The previous think job (`notes/ideas/jellyfin-usage-readout.md`,
  2026-11-26) already flagged this same misidentification; the 11-16
  audit had it too.

## Staleness, answered

- **Reel code in the image:** stale (11-06; the reel tip on main has had
  9+ commits since, incl. the metadata/TMDB/artwork series, PR #289) but
  **costs nothing** — no process serves it, and nothing else on the box
  uses `reel:local`.
- **The demo's own binary:** built 11-15 from the EVB-37 commits;
  `cmd/capworker-remote` has had no newer commits since (tip
  `5dca4f1`), so the running binary *is* the tip. Not stale.
- **But it is dead:** the broker was recreated ~5 days ago
  (`jarvis-rabbitmq` Up 5 days) and now has a single user (`jarvis`);
  the `remote-demo` user the demo authenticates as is gone. The container
  has logged `403 username or password not allowed` every ~5 s for about
  a week, while still self-reporting to the resourced service (9104)
  every 10 s. `echo.demo` has done no work since the broker recreation.
- **And it can't survive a restart:** the host bind source
  `/tmp/capworker-remote` was deleted (tmp cleanup). The process runs
  from the deleted inode; `docker restart` would crash-loop on a missing
  entrypoint.

## What it costs today

- 6.3 MiB RAM, 0 % CPU, 29 MB image.
- ~24 MB container state, mostly the 403-retry log (~2 MB/day, unbounded
  while it runs).
- A misleading resourced-ledger entry: `remote:demo` is advertised as a
  live device with ~73 GB free RAM (it sees host RAM). The ledger's
  `ExpireRemotes` drops it once reports stop — so removing the container
  self-cleans the registry within one stale window.

## Options

1. **Remove it (recommended).** `docker rm -f evb37-demo`,
   `rm -rf /tmp/capworker-remote-demo`, optionally `docker rmi
   reel:local`. ~5 min. Rationale: its purpose (EVB-37 e2e proof) is
   served and merged; it has been a 403 zombie for ~5 days; the host
   binary is gone; it is in no compose file and has no spec; the
   registry entry expires on its own. If a live remote-worker demo is
   ever needed, the rebuild below takes ~10 min.
2. **Fix and keep it.** Rebuild the binary to a durable path (not /tmp —
   e.g. `go build -o /opt/jarvis/bin/capworker-remote ./cmd/capworker-remote`),
   point the bind mount there, re-provision the user
   (`REMOTE_USER_PASSWORD=... rabbitmq/remote-user.sh demo echo.demo`),
   restart, verify with a real `jarvis-mq submit echo.demo`. Also add
   "re-run remote-user.sh" to the broker-recreation runbook, since a
   fresh broker silently kills any remote node. ~15 min + upkeep; benefit
   is a living demo of the EVB-37/39 remote path.
3. **Keep as-is.** No — dead retry loop, unbounded log growth, and a
   phantom device in the placement ledger. Worst of both worlds.
4. **"Keep the demo image on the tip of the reel branch."** Don't adopt
   this as a rule — it's predicated on the misidentification. When the
   phase-reel series actually ships a Reel demo deployment, the existing
   deploy rule already covers it: build from the branch tip in the same
   PR, `docker compose build <svc> && up -d <svc>`, verify live from the
   LAN address, spec in the same PR (a compose service without a spec
   fails `go test ./specs/`).

## Recommendation

Option 1: remove the container, its /tmp config, and (optionally) the
image. Also fix the backlog line so the next sweep doesn't re-raise the
false premise — the durable fact is: *evb37-demo = EVB-37 remote-worker
demo, not a Reel deployment; Reel has no running demo, and its day-1
baseline is Jellyfin on :8096.*
