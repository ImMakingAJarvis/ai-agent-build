---
id: engine-lan
name: Engine LAN gateway (OpenAI + Ollama compat)
summary: LAN-facing gateway on :11440 that exposes the brain's OpenAI /v1/* API and an Ollama-shaped /api/* translation so off-box clients can use the local model directly.
group: brain
kind: container
status: active
compose: [engine-lan]
units: []
binaries: [cmd/engine-lan]
ports: ["11440 (all interfaces; container jarvis-engine-lan)"]
health: http://engine-lan:11440/health
docs: []
depends_on:
  - to: engine
    why: "proxies /v1/* and translates /api/* onto the brain's OpenAI-compatible API"
---

## Purpose

The Strata brain is published on the host loopback only
(`127.0.0.1:11434`) and its `/v1/*` API needs a Bearer key, so nothing
off-box could reach the current local model. `engine-lan` opens that
surface on the LAN (`111.1.2.27:11440`) for direct clients — Nathan's
Hermes on the Mac was the first ask (job chat-1797065343-2a2c,
2026-12-12):

- **OpenAI shape** — `/v1/*` is proxied to the engine verbatim. The Bearer
  key is injected server-side and **replaces** any client-supplied
  `Authorization` (the gateway is the auth boundary, and it has exactly one
  upstream, so a client token can only be wrong — the engine 401s — or
  identical). This is what makes clients that send a placeholder bearer
  work; Ollama-compatible clients commonly send `Bearer ollama`. Streaming
  SSE goes straight through.
- **Ollama shape** — `/api/*` is translated onto the engine's OpenAI API
  so Ollama-protocol clients work too: `version`, `tags`, `ps`, `show`,
  `chat`, `generate` (streaming: SSE upstream, NDJSON to the client).
- It never restarts, stops or recreates the engine; it tolerates the brain
  being down (photo swap windows) and reports that honestly.

## Interfaces

- `GET /health` on :11440 — 200 while the gateway runs; the body carries
  the engine's `/health` payload or `"unreachable"`.
- `ANY /v1/*` — passthrough proxy to `jarvis-engine:8080` (key injection,
  SSE-safe).
- `GET /api/version`, `GET /api/tags`, `GET /api/ps`, `POST /api/show` —
  Ollama-shaped metadata read from the engine's `/v1/models` + `/health`.
- `POST /api/chat`, `POST /api/generate` — translated to
  `/v1/chat/completions`; `stream` (default true for chat/generate per
  Ollama convention) emits NDJSON chunks; `options.num_predict` →
  `max_tokens`, `temperature`, `top_p`, `stop` mapped; `format: "json"` →
  `response_format`. Any model name resolves to the loaded model
  (single-model gateway). The model's hidden reasoning streams as
  `delta.reasoning_content` upstream and is NOT surfaced in the ollama
  translation (content only) — a small `num_predict` budget can be
  consumed entirely by reasoning, leaving empty content. **Vision**: when
  the engine's `/health` reports `images:true`, Ollama `images` arrays
  (base64 or data URLs) are translated to OpenAI multimodal `image_url`
  content parts and forwarded; when `images:false` or absent, image
  requests are rejected with 400.
- `POST /api/embed`, `/api/embeddings` — 501 (the engine serves no
  embeddings). `/api/pull|push|copy|delete` — 404 (no model management).
- `GET /` — small JSON index.

## Configuration

Compose `engine-lan` env:

- `LISTEN_ADDR` — listen address, default `:11440`.
- `ENGINE_URL` — upstream base URL, default `http://jarvis-engine:8080`
  (compose network name; the host loopback mapping `127.0.0.1:11434` is
  NOT used).
- `API_KEY_FILE` — the engine's Bearer key file, default
  `/opt/strata-key/strata-api-key` (host `/var/lib/jarvis/engine/`,
  bind-mounted read-only). Missing file is non-fatal: `/v1/*` then
  answers the engine's own 401.
- `GATEWAY_VERSION` — string reported by `/api/version`
  (default `strata-0.2.37`).
- `MODEL_FAMILY`, `MODEL_QUANT`, `MODEL_PARAM_SIZE` — cosmetic
  `details` in `/api/tags` and `/api/show`.

## Data

Nothing persistent. The key file is read at startup only.

## Deploy

    docker compose build engine-lan && docker compose up -d engine-lan

This touches only the gateway container — never the engine (the brain
serves live rounds; recreating it would kill them). Confirm the running
image is the new build: `docker inspect -f '{{.Created}}'
jarvis-engine-lan` after the deploy.

## Verify live

From the host, on the LAN address the owner's clients use:

    curl -s http://111.1.2.27:11440/health
    curl -s http://111.1.2.27:11440/api/tags
    curl -s http://111.1.2.27:11440/v1/models        # keyless: gateway injects
    curl -s http://111.1.2.27:11440/api/chat -H 'Content-Type: application/json' \
      -d '{"model":"nemochonk-compact","messages":[{"role":"user","content":"say ok"}],"stream":false,"options":{"num_predict":8}}'

Also from inside the container (the image is distroless-slim, no curl —
use bash's /dev/tcp): `docker exec jarvis-engine-lan bash -c 'exec 3<>/dev/tcp/127.0.0.1/11440 && echo -e "GET /health HTTP/1.0\r\n\r" >&3 && head -1 <&3'`.

The gateway must join the LIVE stack's compose network: deploy it with
the running stack's project name (`docker compose -p ai-agent-build up
-d engine-lan` from the checkout that owns the stack), or DNS for
`jarvis-engine` will not resolve and every proxied call 502s.

## Failure modes

- **Open on the LAN, no client auth.** Anyone reachable at
  `111.1.2.27:11440` can use the brain (the gateway injects its key for
  every caller) and queue behind/ahead of agent rounds — the engine
  serves one request at a time. Deliberate for the owner's direct access;
  tighten by requiring a client Bearer key if that ever hurts. Note the
  corollary: because the gateway overwrites `Authorization`, a *wrong*
  client key is not rejected — it is ignored. There is no per-client auth
  to enforce today.
- **Brain down (swap windows, crash):** translated `/api/*` calls answer
  502 `engine unreachable`; `/v1/*` passthrough answers 502 via the
  proxy's error handler; `/health` stays 200 with
  `"upstream":"unreachable"`. Nothing to do — the window controller
  brings the brain back.
- **Key file missing/moved:** gateway logs at startup and continues;
  `/v1/*` gets the engine's 401, `/api/tags` 502s. Fix the mount or
  `/var/lib/jarvis/engine/strata-api-key`.
- **Vision requests** (`images` in chat/generate) are gated on the
  engine's `/health` `images` flag: when `true`, images are translated to
  OpenAI multimodal `image_url` parts and forwarded; when `false` or
  absent, requests are rejected with 400. The gateway caches the health
  result for 5 minutes, so a vision request may see a stale flag for up
  to that long after the engine restarts. Embeddings get 501.