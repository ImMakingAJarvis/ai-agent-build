---
id: github-bridge
name: GitHub bridge
summary: Receives GitHub webhook events and publishes them to the RabbitMQ events exchange for event-driven repo refreshes.
group: plumbing
kind: host-service
status: active
units: [github-bridge.service]
binaries: [cmd/github-bridge]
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
main, replacing the unconditional 5-minute timer.

The bridge publishes confirmed: every event goes out persistent
(`delivery_mode: 2`) on a channel in confirm mode, and the handler waits for
the broker's ack (10 s ceiling or the request context). The AMQP `MessageId`
is the webhook's `X-GitHub-Delivery` id, so consumers can dedupe
redeliveries. A publish the broker did not take (error, nack, or timeout)
returns 500 — GitHub retries the webhook, so nothing is reported delivered
that the broker did not accept.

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
  `github.push`). The payload is the full GitHub webhook JSON body — the
  routing key and body are the wire contract with the consumers
  (repo-refresh-listener, review-sweep, the plugin queues) and must not
  change.
- Messages are persistent (`delivery_mode: 2`) and carry `message_id` =
  the webhook's `X-GitHub-Delivery` header (redeliveries keep the same id).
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
   - Events: Pull requests (and any others you want)
6. Enable and start: `sudo systemctl enable --now github-bridge.service`.

The installer script `scripts/install_github_bridge.sh` does all of this.

## Verify live

- `systemctl status github-bridge` — active (running).
- `curl http://111.1.2.27:8103/healthz` — returns `ok`.
- `journalctl -u github-bridge -f` — watch for "published event" lines.
- Merge a test PR and check the logs show `github.pull_request` events.
- RabbitMQ management UI (http://111.1.2.27:15672) → Events exchange →
  check message rates for `github.#` routing keys.
- Persistent + id confirmed on the wire: bind a throwaway queue to
  `github.#`, fire a webhook (or `jarvis-mq event github.pull_request`),
  then the management API
  (`/api/queues/%2F/<queue>/get`) shows `delivery_mode: 2` and a
  `message_id`. Delete the throwaway queue after the check.

## Failure modes

- **Webhook secret mismatch**: GitHub sends 401; check the secret file
  matches the GitHub webhook settings.
- **RabbitMQ down**: publishes fail; the bridge logs the error and returns
  500 to GitHub (which retries). The bridge does not queue locally.
- **Confirm never arrives** (broker nack or the 10 s ceiling): same path —
  500, GitHub retries; the retry carries the same `X-GitHub-Delivery` id, so
  a consumer that already saw the event can dedupe it.
- **Port 8103 in use**: the service fails to start; check for conflicting
  services or change `GITHUB_BRIDGE_LISTEN`.
- **Webhook not registered**: GitHub never sends events; verify the webhook
  in the GitHub settings page.