---
id: review-broker
name: Review broker engine socket
summary: Review-only Unix-socket proxy with a fixed planner upstream and a serving-state gate.
group: agent
kind: cli
status: optional
compose: []
units: []
binaries: [cmd/review-broker]
ports: ["unix sock/engine.sock (0666)"]
depends_on:
  - to: planner
    why: "reads the planner state.json serving gate"
  - to: engine-tandem-planner
    why: "the fixed upstream is the planner review engine"
---

## Purpose

Serves the review broker's Unix socket and forwards only health and chat
completions to the fixed planner engine. A planner that is not serving reviews
is refused before any upstream request, so planning traffic cannot use the
review path.

## Interfaces

- Unix socket `sock/engine.sock`, created with mode `0666`.
- Allowed upstream routes: `GET /health` and `POST /v1/chat/completions`.
- Any other path or method returns `403 not allowed` without contacting the
  upstream.
- A missing, unreadable, or non-`reviews` planner state returns
  `503 reviewer is not serving`; an unreachable upstream returns
  `502 engine unreachable`.

## Configuration

- `Engine.Upstream` is fixed to `http://planner-engine:11437`; request query
  strings and headers never select an upstream.
- `Engine.StateFile` names the planner's `state.json`; only `serving: reviews`
  enables forwarding.
- `Engine.HTTP` is the injectable HTTP client; a nil client uses
  `http.DefaultClient`.
- `Listen` takes the socket path and creates its parent directory with mode
  `0755`.

## Data

- Reads the planner's `state.json`; the broker stores no review data itself.
- The Unix socket file is removed before listening and closed with the
  listener; it is safe to remove when the broker is stopped.

## Deploy

No compose service, host unit, or process entrypoint is included in this file
set, so there is no live install or restart step to claim. Build and test with:

    go build ./...
    go test ./cmd/review-broker/ -run TestEngineSocket

A future command entrypoint must define its own deploy and restart procedure.

## Verify live

NOT VERIFIED LIVE: no broker process is deployed by this change. The Unix
socket and fixed-upstream behavior are covered by `TestEngineSocket`; no
running-service check is claimed.

## Failure modes

- Missing, unreadable, malformed, or non-review state fails closed with 503
  and makes no upstream call.
- Disallowed routes and methods fail with 403 before the upstream call.
- An unreachable upstream returns 502 `engine unreachable`.
- An existing socket path is removed before `net.Listen`; cancellation closes
  the listener and stops serving.
