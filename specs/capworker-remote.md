---
id: capworker-remote
name: Remote capability worker
summary: Runs a capability worker on another machine against this box's broker with a least-privilege user.
group: capability
kind: cli
status: optional
binaries: [cmd/capworker-remote]
ports: ["— (outbound AMQP)"]
docs: [docs/remote-capworker.md]
depends_on:
  - to: rabbitmq
    why: "consumes its cap.* queue as a remote user"
---

## Purpose

EVB-37. Lets another computer serve a capability (location
`remote:<host>`). The broker user is created by
`rabbitmq/remote-user.sh` with only the grants the reply path needs.
The script also accepts explicit permission regexes for a user with
custom grants (`remote-user.sh <username> <configure-regex>
<write-regex> <read-regex>`); the password comes from
`REMOTE_USER_PASSWORD` (piped to rabbitmqctl on stdin, never printed).

## Interfaces

- Consumes the configured `cap.*` queue; publishes Results to the
  request's `flow.*` queue (it may declare it).

## Configuration

A YAML config file (see docs/remote-capworker.md for the full layout).
Never commit it — it holds the password.

**Broker endpoint.** `amqps://node-<name>:<password>@111.1.2.27:5671/`.
Server-TLS only: no client certificate is presented; the broker runs
`verify = verify_none` / `fail_if_no_peer_cert = false`. The worker
verifies the broker's certificate against the shared Jarvis CA.

**CA file.** The worker reads `broker.tls.ca_file` and loads it into
`tls.Config{RootCAs}` via `internal/queue` (`DialOpts.CACert`). Point it
at the Jarvis CA cert published by `scripts/jarvis-ca`:

- Host: `/etc/jarvis/jarvis-ca.crt`
- Container-visible (data-dir mount): `/home/agent/.local/share/jarvis/tls/jarvis-ca.crt`

A bad `ca_file` (unreadable, not PEM) fails the dial — it does not fall
back to the system root pool.

**Node credentials.** Created by `scripts/jarvis-node add <name>`. The
password is stored in the secrets store as `rabbitmq-node-<name>` (and
`postgres-node-<name>` for the database). Read with:

    jarvis-secrets get rabbitmq-node-<name>

**Revocation.** `scripts/jarvis-node revoke <name>` removes the
broker user and secrets entry; the worker stops connecting immediately.

## Data

- None on this box.

## Deploy

Built and copied to the remote machine per docs/remote-capworker.md.

## Verify live

From the remote machine with the worker running:

    jarvis-mq call <cap> --input msg=ok      # on this box

## Failure modes

- Results nacked until the user had write on `amq.default` and read on
  `flow.*` (2026-11-15).
