---
id: repo-refresh-listener
name: Repo refresh listener
summary: Consumes GitHub pull_request merge events from RabbitMQ and triggers jarvis-repo-refresh.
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

The merge-driven mainline store refresher. Consumes `github.pull_request`
events from the RabbitMQ events exchange (bound to the durable
`repo-refresh-github` queue), filters for `action=closed` with
`merged=true` and `base.ref=main`, then executes `/usr/local/bin/jarvis-repo-refresh`
to update the shared mainline stores.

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

Environment (from `~/.config/jarvis/agent.env`):

- `RABBITMQ_URL` — RabbitMQ URL (default `amqp://localhost:5672`).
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
4. Enable and start: `sudo systemctl enable --now repo-refresh-listener.service`.

The installer script `scripts/install_github_bridge.sh` installs both the
bridge and the listener together.

## Verify live

- `systemctl status repo-refresh-listener` — active (running), and
  `enabled` (it was found disabled on 2026-12-14 and would not have
  survived a reboot; re-enabled in imp-20261214-62b510).
- `scripts/verify_github_bridge.sh` — end-to-end self-test of the local
  path (signed synthetic event → bridge → exchange → listener → refresh).
  Does not cover the GitHub → bridge leg.
- `journalctl -u repo-refresh-listener -f` — watch for "merge detected"
  lines when a PR merges. A real delivery logs a non-empty `title` and
  `repo`; the only pre-2026-12-14 "merge detected" (pr=351) was a
  synthetic test payload with both empty.
- RabbitMQ management UI (http://111.1.2.27:15672) → Queues →
  `repo-refresh-github` → consumer count ≥ 1.
- Merge a test PR and check:
  1. `journalctl -u github-bridge -f` shows "published event" with a
     github.com-range `remote` and a `delivery` id (cross-check it in the
     hooks page recent deliveries).
  2. `journalctl -u repo-refresh-listener -f` shows "merge detected,
     triggering refresh" with a real title/repo.
  3. The refresher script runs (check `/var/lib/jarvis/repos/` mtimes or
     `journalctl -u jarvis-repo-refresh.service`).

## Deploy hook

After moving the deploy tree `jarvis-repo-refresh` runs `jarvis-deploy-apply -old <cur> -new <sha>` in a transient systemd unit (`JARVIS_DEPLOY_APPLY=0` disables); see `specs/jarvis-deploy-apply.md`.

## Failure modes

- **Refresh script fails**: the message is requeued (nack with requeue=true);
  after a few retries it dead-letters. Check the script manually
  (`/usr/local/bin/jarvis-repo-refresh`) and the dead-letter queue.
- **RabbitMQ down**: the listener cannot consume; the service exits and
  systemd restarts it (RestartSec=5).
- **Event parsing error**: malformed payloads are rejected (nack, no
  requeue) and dead-lettered. Check the GitHub webhook settings and the
  bridge logs.
- **Multiple merges in quick succession**: the listener processes one at a
  time (prefetch=1); the refresher script uses flock to serialize concurrent
  runs.