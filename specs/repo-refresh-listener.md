---
id: repo-refresh-listener
name: Repo refresh listener
summary: Batched merge trigger — drains queued GitHub merge events and runs jarvis-repo-refresh once per batch; the 5-minute timer is the backstop.
group: plumbing
kind: host-service
status: active
units: [repo-refresh-listener.service]
binaries: [cmd/repo-refresh-listener]
depends_on:
  - to: rabbitmq
    why: "consumes github.pull_request events from the events exchange"
  - to: github-bridge
    why: "github-bridge publishes the events this listener consumes"
---

## Purpose

Deploys soon after merges without deploying once per merge. Consumes
`github.pull_request` events from the RabbitMQ events exchange (bound to
the durable `repo-refresh-github` queue). Merges into main are
`action=closed`, `merged=true`, `base.ref=main`.

**The queue is drained per run** (Nathan, 2026-12-14). When an event
arrives, the listener keeps collecting until no new event has arrived for
`REFRESH_SETTLE` (default 30s), at most `REFRESH_SETTLE_MAX` (default 5m)
after the first one. It then runs `/usr/local/bin/jarvis-repo-refresh`
**once** for the whole batch and acks every event in it. The script
deploys everything up to `origin/main`, so one run covers all the merges.
A burst of merges is one deploy.

The 5-minute `jarvis-repo-refresh.timer` stays the deploy cadence and the
backstop (`specs/jarvis-repo-refresh.md`). A run with nothing new does
nothing, so the two never deploy the same range twice.

**Current state (2026-12-14, imp-20261214-62b510; owner decision 2026-12-21):**
the GitHub webhook this path depends on was never registered on the repo (the
app token gets 403 on the hooks API; registration is a manual step for a human
with repo admin). **The owner decided on 2026-12-21 to DROP the webhook leg —
"we're not opening our system"** — so no real webhook delivery will ever
arrive and no real merge will ever reach this listener from GitHub. The
listener and bridge keep running for local events (the local path
bridge → exchange → listener → refresh is verified with
`scripts/verify_github_bridge.sh`). `jarvis-repo-refresh.timer` (5 min) is
the working refresh path — not a backup — and stays at 5 min; the earlier
"stretch to ~30 min once a delivery is proven" plan is retired (never proven,
never will be). See `specs/jarvis-repo-refresh.md`. The listener must stay
enabled+active (found down 2026-12-16, restored 2026-12-20).

The listener is durable and dead-lettered: a failed refresh is requeued
(with a retry limit) and eventually dead-letters to
`dead.repo-refresh-github` for manual inspection.

## Interfaces

- Consumes from the `repo-refresh-github` queue (durable, dead-lettered),
  bound to the events exchange on `github.pull_request`.
- Executes `/usr/local/bin/jarvis-repo-refresh` (the J2 refresher script).
- No HTTP interface; this is a background consumer.

## Configuration

Environment:

- `RABBITMQ_URL` — RabbitMQ URL (default `amqp://localhost:5672`). On this
  host it comes from the systemd drop-in
  `/etc/systemd/system/repo-refresh-listener.service.d/rabbitmq.conf`
  (broker user `jarvis`), **not** from `~/.config/jarvis/agent.env` — the
  drop-in is easy to miss when debugging auth (the default URL has no
  credentials and the broker has no `guest` user, so a bare
  `amqp://localhost:5672` gets a 403).
- `REFRESH_SETTLE` — quiet time before a batch runs (Go duration or
  seconds; default `30s`).
- `REFRESH_SETTLE_MAX` — longest a batch waits after its first event
  (default `5m`).
- `REPO_REFRESH_SCRIPT` — path to the refresh script (default
  `/usr/local/bin/jarvis-repo-refresh`).

## Data

- Consumes raw GitHub webhook payloads (the full JSON body published by
  `github-bridge`).
- Parses `action`, `pull_request.merged`, `pull_request.base.ref` to filter
  for merges to main.
- No local state; the listener is stateless.

## Deploy

1. Build: `go build -o /usr/local/bin/repo-refresh-listener ./cmd/repo-refresh-listener`.
2. Install unit: `sudo install -m 644 systemd/repo-refresh-listener.service
   /etc/systemd/system/repo-refresh-listener.service`.
3. Reload systemd: `sudo systemctl daemon-reload`.
4. Enable: `sudo systemctl enable repo-refresh-listener.service`, then
   **restart**: `sudo systemctl restart repo-refresh-listener.service`.
   `enable --now` / `start` alone is a no-op on a running unit — after
   replacing the binary the old process keeps running the old code (2026-12-22:
   the #821 reconnect fix sat installed-but-inactive for ~12 h this way;
   `scripts/install_github_bridge.sh` now restarts).

The installer script `scripts/install_github_bridge.sh` installs both the
bridge and the listener together (and restarts them).

## Verify live

- `systemctl is-enabled repo-refresh-listener` — deploys do not depend
  on it (check `systemctl list-timers jarvis-repo-refresh.timer`
  instead).
- `scripts/verify_github_bridge.sh` — end-to-end self-test of the local
  path (signed synthetic event → bridge → exchange → listener → refresh).
  Does not cover the GitHub → bridge leg.
- `journalctl -u repo-refresh-listener -f` — watch for "merges detected,
  triggering one refresh" lines with the batch's PR numbers. A real
  delivery has non-empty titles and repo; the pr=351 line had both empty
  (synthetic).
- RabbitMQ management UI (http://111.1.2.27:15672) → Queues →
  `repo-refresh-github` → consumer count ≥ 1.
- Reconnect (does not disturb the broker — point a second copy at a dead
  port and watch it keep trying instead of exiting):

      go build -o /tmp/rrl ./cmd/repo-refresh-listener
      RABBITMQ_URL=amqp://localhost:59999 timeout 13 /tmp/rrl
      # expect repeated "subscribe failed, retrying" every 5 s and no exit;
      # the process is still alive when timeout kills it (exit 124).
- Reconnect, connection lost mid-run (the #821 path; the broker itself is
  never touched — the test copy talks to it through a local socat proxy and
  the proxy is killed and restored). Run as `agent` with the broker URL
  from the drop-in above, port swapped to 15673:

      socat TCP-LISTEN:15673,reuseaddr TCP:127.0.0.1:5672 &   # no fork!
      RABBITMQ_URL=amqp://jarvis:<pw>@127.0.0.1:15673/ \
        REPO_REFRESH_SCRIPT=/bin/true /tmp/rrl &
      # expect "repo-refresh-listener ready", then kill the socat:
      # "subscription lost, reconnecting" within ~1 s, and a second
      # "ready" ~5 s later once the proxy is back up (backoff 5 s).
      # Gotchas: no-fork socat serves ONE connection — never probe its port
      # with a TCP connect (the probe consumes that connection and kills the
      # proxy before the listener dials; check with `ss -ltnH` instead), and
      # a forked socat's child outlives the parent kill, so nothing gets
      # severed and the test proves nothing. Verified live 2026-12-22
      # against the deployed binary: loss detected in 0.5 s, re-subscribed
      # 5.5 s later, process alive throughout.
- Merge a test PR and check:
  1. `journalctl -u github-bridge -f` shows "published event" with a
     github.com-range `remote` and a `delivery` id (cross-check it in the
     hooks page recent deliveries).
  2. `journalctl -u repo-refresh-listener -f` shows "merges detected,
     triggering one refresh" with the batch's PR numbers.
  3. The refresher script runs (check `/var/lib/jarvis/repos/` mtimes or
     `journalctl -u jarvis-repo-refresh.service`).

## Deploy hook

After moving the deploy tree `jarvis-repo-refresh` runs `jarvis-deploy-apply -old <cur> -new <sha>` in a transient systemd unit (`JARVIS_DEPLOY_APPLY=0` disables); see `specs/jarvis-deploy-apply.md`.

## Failure modes

- **RabbitMQ down at start**: the listener retries every 5 s
  (`reconnectBackoff`) and logs `subscribe failed, retrying`; it does not
  exit, so it comes up on its own when the broker returns.
- **Broker connection dies mid-run** (broker restart, network drop): the
  deliveries channel closes and the listener re-subscribes in-process —
  new dial, re-declare, re-bind, same durable queue — after a 5 s
  backoff, logging `subscription lost, reconnecting`. Events that arrive
  while it is down wait in the durable queue. Verified live 2026-12-22
  with the socat-proxy test above (loss detected in 0.5 s, re-subscribed
  5.5 s later). No real broker disconnect had occurred since the fix
  merged (rabbitmq up since 2026-12-21T14:58Z, 0 restarts).
  This path used to `return nil` and exit **0**, which `Restart=on-failure`
  does not restart: on 2026-12-21 the listener sat dead from 06:58 to
  12:52 with the queue unconsumed and nothing alerting on it. The same
  lesson is recorded in `internal/queue/consumer.go`.
- **Refresh script fails**: the message is requeued (nack with requeue=true);
  after a few retries it dead-letters. Check the script manually
  (`/usr/local/bin/jarvis-repo-refresh`) and the dead-letter queue.
- **Event parsing error**: malformed payloads are rejected (nack, no
  requeue) and dead-lettered. Check the GitHub webhook settings and the
  bridge logs.
- **Multiple merges in quick succession**: one batch, one refresh
  (prefetch 200; the settle window collects them). The refresher script's
  flock serializes it with the timer.
- **Refresh fails**: every merge event in the batch is requeued, so the
  next batch retries them together.
- **No events arrive** (2026-12-12 until it was disabled): harmless,
  because the timer deploys every 5 minutes anyway.