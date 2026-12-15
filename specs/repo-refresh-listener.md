---
id: repo-refresh-listener
name: Repo refresh listener
summary: Optional fast path — on a GitHub merge event runs jarvis-repo-refresh early; the 5-minute timer is the deploy cadence.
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

An optional early trigger for `jarvis-repo-refresh`. Consumes
`github.pull_request` events from the RabbitMQ events exchange (bound to
the durable `repo-refresh-github` queue), filters for `action=closed`
with `merged=true` and `base.ref=main`, then executes
`/usr/local/bin/jarvis-repo-refresh`.

**The 5-minute timer is the deploy cadence, not this listener**
(`specs/jarvis-repo-refresh.md`; Nathan, 2026-12-14). Each timer run
deploys the whole range since the last deployed commit, so a burst of
merges is built and restarted once. Five minutes is short enough to
wait and long enough to batch several merges. This listener does not
replace the timer. When it gets events it refreshes on every single
merge, which defeats that batching.

Live state (2026-12-14): the unit is installed, enabled and running on
homeai, but the only merge event it has received was PR #351 on
2026-12-12. GitHub events are not reaching it, so every deploy since then
came from the timer. Do not "fix" the event path without asking Nathan;
if events start arriving, either add a debounce (refresh once after
merges have been quiet for a few minutes) or disable the unit:

    sudo systemctl disable --now repo-refresh-listener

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

- `systemctl status repo-refresh-listener` — active (running) while it
  is installed; deploys do not depend on it (check
  `systemctl list-timers jarvis-repo-refresh.timer` instead).
- `journalctl -u repo-refresh-listener -f` — watch for "merge detected"
  lines when a PR merges.
- RabbitMQ management UI (http://111.1.2.27:15672) → Queues →
  `repo-refresh-github` → check message rates and consumer count.
- Merge a test PR and check:
  1. `journalctl -u github-bridge -f` shows the webhook received.
  2. `journalctl -u repo-refresh-listener -f` shows "merge detected,
     triggering refresh".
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
  time (prefetch=1) and runs a refresh per merge; the refresher script uses
  flock to serialize concurrent runs. This is why the timer, not the
  listener, is the deploy cadence.
- **No events arrive** (the state since 2026-12-12): harmless, because the
  timer deploys every 5 minutes anyway.