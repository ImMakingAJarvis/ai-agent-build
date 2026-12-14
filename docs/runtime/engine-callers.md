# Engine callers — who talks to the brain

The brain is the llama.cpp server in the `jarvis-engine` container,
port 11434 (spec: `specs/engine.md`). It runs two parallel slots: slot
0 is the work slot (build rounds), and the reserved chat slot is
`CHAT_SLOT_ID` (default 1 — read through `models.ChatSlotFromEnv` in
`internal/models/slot.go`). A caller
is **pinned** when its file reaches the engine through
`models.Client.ChatSlot` / hermes `ChatSlot` or sends `id_slot` in the
request; it is **unpinned** otherwise, and its requests take any idle
slot. A caller is **runtime-first** (card m5-5n) when it asks the loop
runtime's `POST /v1/chat` first (loopd, docs/runtime/chat.md) and keeps
the engine call as its fallback; the pin of the fallback still holds.

This page lists every caller of the brain. A test keeps the table true:
`scripts/audit-engine-callers.sh` prints the table from the code, and
`scripts/audit-engine-callers_test.sh` fails when the table below
differs from the script's output, so the doc cannot drift.

## Table

<!-- audit-table:begin -->
```
cmd/worker|cmd/worker/main.go:509|unpinned|planworker.NewClientEngine -> models.Client.ChatPlan (uncapped, no id_slot)
internal/planworker|internal/planworker/engine.go:66|unpinned|models.Client.ChatPlan via ClientEngine — long-form plan, no slot pin
cmd/jarvis-ha|cmd/jarvis-ha/main.go:15|unpinned|GET /v1/models model poll only (no chat)
scripts/voice_service.py|scripts/voice_service.py:53|runtime-first|brain-route turns POST /v1/chat at voice priority; engine id_slot fallback (id_slot = CHAT_SLOT_ID, default 0) or the iGPU engine via resolve_llm
cmd/jarvis-chat|cmd/jarvis-chat/main.go:95|runtime-first|hermes chats through the runtime; engine id_slot fallback (hermes ChatSlot, CHAT_SLOT_ID default 1)
cmd/jarvis-reply|cmd/jarvis-reply/main.go:327|runtime-first|POST /v1/chat at chat priority; engine id_slot fallback (id_slot = CHAT_SLOT_ID or --slot, default 1)
cmd/superagent|internal/superagent/model.go:47|pinned|superagent.OllamaModel -> models.Client.ChatSlot (id_slot = CHAT_SLOT_ID)
```
<!-- audit-table:end -->

## cmd/worker

The worker's B2 planning pipeline reaches the brain through
`planworker.NewClientEngine` (cmd/worker/main.go:509): the registry's
:11434 endpoint is mapped to `ENGINE_URL`/`OLLAMA_URL` for the compose
network, and every planning turn goes out through
`planworker.ClientEngine.Chat` via `models.Client.ChatPlan` — no slot
pin and no `max_tokens` cap (a PLAN.md is longer than a chat reply, and
the brain is Strata, which schedules its own requests). The worker's
own `models.NewClient()` (main.go:77) is only the Ollama idle-unloader
probe and sends no chat.

## internal/planworker

`ClientEngine.Chat` (internal/planworker/engine.go:66) is the adapter
every local-engine planning call goes through. It posts
`/v1/chat/completions` through `models.Client.ChatPlan`: no
`max_tokens` cap (ChatSlot's 1024 would truncate a plan), no
`chat_template_kwargs` thinking override and no `id_slot` — the brain
is Strata, which has no slots to pin and serves one resident model for
every caller (docs/engine-choice.md). An empty `content` (a model that
spent the whole completion on reasoning) is an error, not an empty plan.
The cloud path (`API.Chat` in cloud.go) does not touch the brain.

## cmd/jarvis-ha

Publishes the Jarvis headline sensors to Home Assistant on an interval
(`HA_ENGINE_URL`, default `http://localhost:11434`). It reaches the
engine only to read which model is loaded — `ha.LoadedModel` GETs
`/v1/models` and falls back to `/api/ps` — and sends no chat
completions and no slot pin.

It sends no chat, so there is no pin to add; a guard test
(cmd/jarvis-ha/slot_test.go) records that the model poll makes no
`/v1/chat/completions` request. A chat path added later must pin with
`id_slot = models.ChatSlotFromEnv()` as in m4-6b.

## scripts/voice_service.py

The voice/text chat service (port 8100). It resolves the brain through
`OLLAMA_URL` (default `http://localhost:11434`) and sends each turn to
`/v1/chat/completions` with the voice tool schema,
`enable_thinking` off and a short `max_tokens`. Every turn's body is
built by `chat_payload(messages)`, which adds `id_slot` = `CHAT_SLOT_ID`
read at call time (default 0 — the container sets no `CHAT_SLOT_ID`,
unlike the Go readers' default 1), so voice turns run on the named
slot instead of taking any idle one (m4-6d).

Runtime path (card m5-5m): when `RUNTIME_URL` is set (compose points it
at `http://jarvis-loopd:9110`), brain-route turns go first to the
runtime's `POST /v1/chat` at voice priority (`class: "voice"`, stream
off, bearer token from `RUNTIME_TOKEN_FILE` read at call time); on any
failure — connection error, timeout, a non-200 status, or no choices —
the same turn goes to the engine unchanged (the `id_slot` body above).
The iGPU fallback route (`resolve_llm` sends the turn to
`FALLBACK_OLLAMA_URL` while the worker is busy or the brain engine is
down) and a pinned call engine stay direct on the engine — they never
go through the runtime (docs/runtime/chat.md).

## cmd/jarvis-chat

The Discord bot. It builds the hermes agent with
`ChatSlot: models.ChatSlotFromEnv()` (cmd/jarvis-chat/main.go:150; the
second construction site is hermes_runner.go:49), and hermes routes its
chat calls through `models.Client.ChatSlot`, sending `id_slot` for the
slot `CHAT_SLOT_ID` names (default 1).

Runtime path (cards m5-5j, m5-5l): `withRuntime`
(cmd/jarvis-chat/main.go:100) points every model client at the loop
runtime — `LOOPD_URL` and the bearer token from `LOOPD_TOKEN_FILE`
through `models.RuntimeFromEnv` — so the bot's chat asks the runtime's
`POST /v1/chat` first at chat priority; on any failure it falls back to
the engine through the `id_slot` pin above, unchanged. When `LOOPD_URL`
is unset the client is engine-only (docs/runtime/chat.md).

## cmd/jarvis-reply

Sends a single-line reply to the owner's prompt. It posts
`/v1/chat/completions` with `id_slot` set from `--slot`, then
`CHAT_SLOT_ID` (read by `models.ChatSlotFromEnv`), then the default 1
(cmd/jarvis-reply/main.go:68, 133) — the reserved chat slot, so a
reply never queues behind the work slot's long round.

Runtime path (card m5-5k): when `LOOPD_URL` is set (the token from
`LOOPD_TOKEN_FILE`, both read by `models.RuntimeFromEnv`), the reply
goes first to the runtime's `POST /v1/chat` at chat priority; on any
failure — connection error, timeout, a non-200 status, or an empty
reply — it prints one line to stderr and sends the unchanged
`id_slot` request to the engine. When `LOOPD_URL` is unset the reply
is engine-only (docs/runtime/chat.md).

## cmd/superagent

The super agent loop (docs/superagent.md). It runs each step through
`superagent.OllamaModel.Chat` (internal/superagent/model.go), which
posts `/v1/chat/completions` through `models.Client.ChatSlot` with
`id_slot` set to `models.ChatSlotFromEnv()` — the reserved chat slot
(`CHAT_SLOT_ID`, default 1) — so the agent's turns never queue behind
the work slot's long round. The engine URL comes from
`--engine`/`ENGINE_URL`/`OLLAMA_URL` (default `http://localhost:11434`).
