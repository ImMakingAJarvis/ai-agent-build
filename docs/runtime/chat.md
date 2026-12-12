# The chat path — POST /v1/chat

The loop runtime (loopd, port 9110; spec `specs/loopd.md`) answers one
chat turn on a slot of its own, beside the build ticks, without a
store job (cards m5-5d through m5-5h). The endpoint speaks the OpenAI
chat-completions shape, so a caller that talks to llama.cpp's
`/v1/chat/completions` today changes one URL, not its parsing.

The bearer token guards it like every other API route (401 without
`Authorization: Bearer <token>`); `/healthz` and `/metrics` are the only
exemptions. The examples use the box's LAN address; the port is
published on `127.0.0.1:9110` only in `docker-compose.yml` today, so
until it is published on the LAN the same curls run on the box itself
against `127.0.0.1:9110`.

## Endpoint

`POST /v1/chat` on the runtime (`http://111.1.2.27:9110/v1/chat`).

Request body (unknown fields — `model`, `id_slot`, `cache_prompt`, what
a llama.cpp client sends today — are ignored):

- `messages` (required, non-empty): `role` is `system`, `user`,
  `assistant` or `tool`, plus `content`, `tool_calls`, `tool_call_id`.
- `stream`: `false` (default) or `true`.
- `class`: `"chat"` (default) or `"voice"` — anything else is 400.
- `max_tokens`: capped at `chat_max_tokens` (default 1024) by the loop.
- `tools`: declared tools (`type: "function"`).
- `chat_template_kwargs.enable_thinking`: the reply's thinking flag.

Errors (JSON `{"error": "..."}`): 400 bad JSON, empty messages, an
unknown role or class; 413 a body over `chat_max_prompt_bytes`
(default 256 KiB); 503 `chat is busy` with `Retry-After: 2` when no
slot came free within `chat_wait_ms`; 502 `{"error":"engine: <msg>"}`
for any other failure before the first byte.

### stream false

```
curl -s -H "Authorization: Bearer $(cat ~/.local/share/jarvis/secrets/loopd-token)" \
     -H 'Content-Type: application/json' \
     -d '{"messages":[{"role":"user","content":"what is running?"}],"stream":false}' \
     http://111.1.2.27:9110/v1/chat
```

Reply, the OpenAI `chat.completion` shape:

```
{"id":"chat-2f9c01ab","object":"chat.completion",
 "choices":[{"index":0,
   "message":{"role":"assistant","content":"Two jobs are ready.","tool_calls":[...]},
   "finish_reason":"stop"}],
 "usage":{"prompt_tokens":412,"completion_tokens":7,"total_tokens":419}}
```

`finish_reason` is `stop`, or `tool_calls` with the calls in the
message's `tool_calls` (arguments as a JSON string). A tool call in the
reply is handed to the caller — it is never executed, queued or stored.

### stream true

```
curl -sN -H "Authorization: Bearer $(cat ~/.local/share/jarvis/secrets/loopd-token)" \
      -H 'Content-Type: application/json' \
      -d '{"messages":[{"role":"user","content":"what is running?"}],"stream":true}' \
      http://111.1.2.27:9110/v1/chat
```

The reply is server-sent events (`text/event-stream`, flushed after
every event) in the `chat.completion.chunk` shape: the first event
carries `delta: {"role":"assistant"}`, text events carry the new
content, the final chunk carries `finish_reason` and the `usage`, then
`data: [DONE]`. An error before the first event keeps the non-streamed
codes (503 + `Retry-After: 2`, 502); an error after the first event is
one `{"error":{"message":"..."}}` event, then `[DONE]`. Every string
passes the redactor on the way out, and a client that disconnects
cancels the chat.

## Slot rules

A chat lease carries owner `chat` (`slot.ChatOwner`) and the manager
never calls the job store for it — no snapshot, no state. The pick
order (`slot.Manager.AcquireChat`): a free slot warm for `chat` first
(the conversation reuses its own KV cache, warm, with no engine calls
at all — the warm prefix reuse), then the `chat_slot` (default 1, the
reserved chat slot) when it is cold, then any cold slot lowest number
first, and only then the free slot with the smallest `lastReleased`,
whose warm owner is evicted — except a `chat` cache is neither saved
nor recorded. On success the slot goes back with the reply's token
count, so the next turn of the conversation reuses the warm prefix; on
any error it goes back with 0, so the next chat does not trust a
half-written cache.

## Preemption

Chat waits for a slot at most `chat_wait_ms` (default 15 s) before the
API answers 503. While it waits it offers a ready `chat` candidate to
`sched.Preempt` against the running ticks (card m5-5e): a victim is
eligible when it has run at least `min_run_ms` (default 30 s) and the
candidate's priority is at least `priority_gap` (default 20) above the
victim's base — with the default priorities (`voice` 100, `chat` 90,
`fix` 70, `build` 50, `background` 20) a chat may preempt a build or a
fix, never a chat. Non-reserved preemptions are limited by the swap
budget (default 3 per slot in any 10 minutes); a preemption of a lent
reserved slot the candidate qualifies for is exempt from the budget,
the gap and `min_run_ms`. See docs/runtime/scheduler.md.

The victim's tick is cancelled in its model round: the partial reply is
discarded, the slot goes back with the pre-tick token count and the
job goes back to ready — the build resumes on its next tick from its
warm slot (its KV cache is still in the slot) or from its saved
snapshot. Each preemption publishes one `chat.preempt` event on
`GET /v1/events` (data: `job`, `slot`, `class`) and counts in
`jarvis_loop_chat_preempt_total`.

## Callers and their fallbacks

| Caller | Runtime path | Fallback |
|---|---|---|
| `jarvis-reply` (`cmd/jarvis-reply`) | `LOOPD_URL` + `LOOPD_TOKEN_FILE` → `POST /v1/chat` at chat priority (m5-5k) | engine `/v1/chat/completions`, `id_slot` = `CHAT_SLOT_ID` or `--slot` (default 1) |
| `jarvis-chat` / Hermes (`cmd/jarvis-chat`) | `withRuntime` → `models.Client.RuntimeURL` (`LOOPD_URL`, m5-5j/m5-5l) | engine through the hermes `ChatSlot` pin (`id_slot` = `CHAT_SLOT_ID`, default 1) |
| `voice` (`scripts/voice_service.py`) | `RUNTIME_URL` → `POST /v1/chat` at voice priority (`class: "voice"`, stream off, m5-5m) | engine `id_slot` path (`id_slot` = `CHAT_SLOT_ID`, default 0); or the iGPU engine direct via `resolve_llm` (worker busy or brain down) — that route never goes through the runtime |

Every caller treats any runtime failure — connection error, timeout, a
non-200 status, or an empty reply — as "use the engine": one warning
line, then the unchanged engine request. With the runtime URL unset
each caller is engine-only. The audit table:
docs/runtime/engine-callers.md.

## Configuration

Runtime config file (`$LOOPD_CONFIG`, default
`~/.config/jarvis/loopd.yaml`):

- `chat_slot` — default 1; the reserved slot a chat takes first, must
  be in `slots`.
- `chat_wait_ms` — default 15000; the slot wait before 503 busy.
- `chat_max_tokens` — default 1024; the cap on one reply's
  `max_tokens`.
- `chat_max_prompt_bytes` — default 262144; the `POST /v1/chat` body
  cap (413 beyond it).
- `loopd.token_file` — default `/run/loopd/token`; the bearer token
  that guards the endpoint (bind-mounted read-only in compose; the
  callers mount the same file).
- `sched.priority_gap`, `sched.min_run_ms`, `sched.swap_budget`,
  `sched.swap_window_ms`, `sched.priorities`, `sched.reservations` —
  the preemption rules above (docs/runtime/scheduler.md).

## Metrics and events

On `GET /metrics`:

- `jarvis_loop_chat_total{class, outcome}` — one per chat request;
  `outcome` is `ok`, `busy` (no slot within `chat_wait_ms`), `canceled`
  (the client's context ended) or `error`.
- `jarvis_loop_chat_wait_seconds{class}` — the time from the request to
  the slot lease (the whole wait for a busy chat).
- `jarvis_loop_chat_preempt_total` — build ticks a chat took back to
  free a slot.

On `GET /v1/events`: one `chat.preempt` event per preemption, data
`{"job": <the victim>, "slot": <n>, "class": "chat"|"voice"}`.
