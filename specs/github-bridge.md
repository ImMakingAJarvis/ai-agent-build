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
main, once per batch of merges (the listener drains its queue and runs
one refresh). The 5-minute `jarvis-repo-refresh.timer` stays the deploy
cadence either way.

**Current state (2026-12-14, imp-20261214-62b510; owner decision 2026-12-21):**
the webhook was never registered on the repo — the bridge ran since 2026-12-12
with zero deliveries (confirmed across 6+ merged PRs, #728–#733 among them)
while the host side stayed clean (LISTEN `*:8103`, no firewall rules, machine
holds 111.1.2.27/24 directly). Registration is a **manual step for a human
with repo admin** (the app token `ghapp-token` gets 403 on the hooks API).
**The owner decided on 2026-12-21 to DROP the GitHub webhook leg — "we're not
opening our system"** (port 8103 stays unexposed), so the GitHub → bridge leg
is not proven and never will be by webhook. Repo refresh depends solely on
the 5-minute `jarvis-repo-refresh.timer` (see `specs/jarvis-repo-refresh.md`).
The bridge keeps running for local/LAN event sources; the local path
(signed POST → verify → publish → listener → refresh) stays covered by
`scripts/verify_github_bridge.sh`.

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
5. ~~Register webhook on GitHub~~ — **RETIRED, owner decision 2026-12-21
   ("we're not opening our system"): do not register the hook, do not
   expose port 8103.** The steps are kept for reference only, should that
   decision ever be revisited. They were manual, by a human with repo
   admin (the app token gets 403 on the hooks API and cannot do this):
   - URL: `https://github.com/ImMakingAJarvis/ai-agent-build/settings/hooks`
   - Payload URL: `http://111.1.2.27:8103/webhook/github`
   - Content type: `application/json`
   - Secret: the value from the secret file (never print it into logs or
     chat — read the file yourself)
   - Events: **Pull requests** and **Pull request reviews** (the review
     bot needs both, `docs/review-bot.md`)
   - After adding: hooks page → Edit → recent deliveries must show a 200
     from the payload URL. A connection error means 111.1.2.27:8103 is not
     reachable from the internet (port forward / firewall; the LAN healthz
     answer is hairpin and proves nothing about inbound).
6. Enable and start: `sudo systemctl enable --now github-bridge.service`.

The installer script `scripts/install_github_bridge.sh` does everything
except step 5 (it prints the registration instructions; it never prints
the secret value).

## Verify live

- `systemctl status github-bridge` — active (running).
- `curl http://111.1.2.27:8103/healthz` — returns `ok` (hairpin; only
  proves the service is up, not that GitHub can reach it).
- `scripts/verify_github_bridge.sh` — end-to-end self-test of the local
  path with a properly signed synthetic event (bridge → exchange →
  listener → refresh). Exit 0 = local path verified.
- `journalctl -u github-bridge -f` — watch for "published event" lines;
  each now carries `remote` (source IP — github.com deliveries come from
  GitHub's ranges, scanners do not) and `delivery` (X-GitHub-Delivery,
  cross-referenceable in the hooks page recent deliveries).
- Merge a test PR (or replay a delivery) and confirm both the bridge and
  the listener log it with a real title/repo.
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