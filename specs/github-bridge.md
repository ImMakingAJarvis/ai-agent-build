---
id: github-bridge
name: GitHub bridge
summary: Receives GitHub webhook events and publishes them to the RabbitMQ events exchange for event-driven repo refreshes.
group: plumbing
kind: host-service
status: active
units: [github-bridge.service]
binaries: [cmd/github-bridge]
docs: [docs/review-bot.md]
ports: ["8103 (webhook receiver, /healthz)"]
health: http://host.docker.internal:8103/healthz
depends_on:
  - to: rabbitmq
    why: "publishes GitHub events to the events exchange (github.<event_type> routing keys)"
---

## Purpose

The GitHub → events path for event-driven mainline store refreshes. Receives
HMAC-verified GitHub webhook events (pull_request, push, etc.) and publishes
them to the RabbitMQ "events" topic exchange with routing key
`github.<event_type>`. Downstream consumers filter for what they need:
`repo-refresh-listener` watches `github.pull_request` with `action=closed`
and `merged=true` to trigger `jarvis-repo-refresh` when a PR merges into
main, replacing the unconditional 5-minute timer; `review-sweep`'s merge
listener watches the same key; and the `review-bot` plugin
(`specs/plugin-review-bot.md`) requires **two** event types to be
delivered — `github.pull_request` and `github.pull_request_review`
(the webhook must subscribe to both *Pull requests* and *Pull request
reviews*; without the review event the bot's loop never sees a verdict,
`docs/review-bot.md`).

The bridge is fire-and-forget: it publishes the event and returns; a broker
outage is logged but does not block the webhook response (GitHub retries).

## Interfaces

- `POST /webhook/github` — receives GitHub webhook events, verifies HMAC
  signature, publishes to the events exchange.
- `GET /healthz` — returns `ok` on line 1.

## Configuration

Environment (from `~/.config/jarvis/agent.env`):

- `GITHUB_BRIDGE_LISTEN` — listen address (default `:8103`).
- `GITHUB_BRIDGE_SECRET_FILE` — webhook HMAC secret file (default
  `~/.config/jarvis/github-webhook-secret`). The installer generates a
  32-byte hex secret; copy it to the GitHub webhook settings.
- `RABBITMQ_URL` — RabbitMQ URL (default `amqp://localhost:5672`).

## Data

- Publishes raw webhook payloads to the events exchange (topic) with
  routing key `github.<event_type>` (e.g. `github.pull_request`,
  `github.push`). The payload is the full GitHub webhook JSON body.
- No local state; the bridge is stateless.

## Deploy

1. Build: `go build -o /usr/local/bin/github-bridge ./cmd/github-bridge`.
2. Install unit: `sudo install -m 644 systemd/github-bridge.service
   /etc/systemd/system/github-bridge.service`.
3. Reload systemd: `sudo systemctl daemon-reload`.
4. Generate secret: `openssl rand -hex 32 > ~/.config/jarvis/github-webhook-secret`
   (chmod 600).
5. Register webhook on GitHub:
   - URL: `https://github.com/ImMakingAJarvis/ai-agent-build/settings/hooks`
   - Payload URL: `http://111.1.2.27:8103/webhook/github`
   - Content type: `application/json`
   - Secret: the value from the secret file
   - Events: **Pull requests** and **Pull request reviews** (the review
     bot's two events; plus any others you want)
6. Enable and start: `sudo systemctl enable --now github-bridge.service`.

The installer script `scripts/install_github_bridge.sh` does all of this.

## Verify live

- `systemctl status github-bridge` — active (running).
- `curl http://111.1.2.27:8103/healthz` — returns `ok`.
- `journalctl -u github-bridge -f` — watch for "published event" lines.
- Merge a test PR and check the logs show `github.pull_request` events.
- RabbitMQ management UI (http://111.1.2.27:15672) → Events exchange →
  check message rates for `github.#` routing keys.

## Failure modes

- **Webhook secret mismatch**: GitHub sends 401; check the secret file
  matches the GitHub webhook settings.
- **RabbitMQ down**: publishes fail; the bridge logs the error and returns
  500 to GitHub (which retries). The bridge does not queue locally.
- **Port 8103 in use**: the service fails to start; check for conflicting
  services or change `GITHUB_BRIDGE_LISTEN`.
- **Webhook not registered**: GitHub never sends events; verify the webhook
  in the GitHub settings page.