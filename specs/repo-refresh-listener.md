---
id: repo-refresh-listener
name: Repo refresh listener
summary: Batched merge trigger — drains queued GitHub merge events and runs jarvis-repo-refresh once per batch; the 5-minute timer is the backstop.
group: plumbing
kind: host-service
status: disabled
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

**The queue is drained per run** (Nathan, 2026-12-14): when an event
arrives the listener keeps collecting until no new event has arrived for
`REFRESH_SETTLE` (default 30s), at most `REFRESH_SETTLE_MAX` (default 5m)
after the first one. It then runs `/usr/local/bin/jarvis-repo-refresh`
**once** for the whole batch and acks every event in it. The script
deploys everything up to `origin/main`, so one run covers all the merges.
A burst of merges is one deploy.

The 5-minute `jarvis-repo-refresh.timer` keeps running as the backstop
(`specs/jarvis-repo-refresh.md`). A run with nothing new is a no-op, so
the two never deploy the same range twice.

Live state (2026-12-14): **disabled** on homeai. The GitHub repo has **no
webhook configured**, and homeai (111.1.2.27) is LAN-only, so GitHub
cannot reach `github-bridge` on :8103. The one merge event the listener
ever saw (PR #351, 2026-12-12) was not from GitHub. Until a public route
and a repo webhook exist, the timer does every deploy. To turn it on:
add the route (tunnel), add the webhook with the bridge's secret, then
`sudo systemctl enable --now repo-refresh-listener`.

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
4. Enable and start: `sudo systemctl enable --now repo-refresh-listener.service`.

The installer script `scripts/install_github_bridge.sh` installs both the
bridge and the listener together.

## Verify live

- `systemctl is-enabled repo-refresh-listener` — disabled; deploys do
  not depend on it (check
  `systemctl list-timers jarvis-repo-refresh.timer` instead).
- `journalctl -u repo-refresh-listener -f` — watch for "merges detected"
  lines when a PR merges.
- RabbitMQ management UI (http://111.1.2.27:15672) → Queues →
  `repo-refresh-github` → check message rates and consumer count.
- Merge a test PR and check:
  1. `journalctl -u github-bridge -f` shows the webhook received.
  2. `journalctl -u repo-refresh-listener -f` shows "merges detected,
     triggering one refresh" with the batch's PR numbers.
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
- **Multiple merges in quick succession**: one batch, one refresh
  (prefetch 200; the settle window collects them). The refresher script's
  flock serializes it with the timer.
- **Refresh fails**: every merge event in the batch is requeued, so the
  next batch retries them together.
- **No events arrive** (2026-12-12 until it was disabled): harmless,
  because the timer deploys every 5 minutes anyway.