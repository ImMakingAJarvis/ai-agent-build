# Hermes Agent as Jarvis's chat front end — plan, updated for today's stack

**Epic:** HERMES-1 — "Hermes Agent Conversational Front End" (board item from
2026-12-10). **Replanned 2026-12-14.** The original plan job
(`plane-plan_epic-cc1e1352-…`) failed on 2026-12-13 because it asked for
`qwen3.8-27b`, which is disabled; this document replaces its output.

## What Nathan wants

Nathan (2026-12-14): "I like the idea of having Hermes as the chatbot so it
can learn and use all of the cool features." Hermes Agent (Nous Research, MIT)
becomes the thing he talks to: it keeps its own memory and skills, and when
there is real work it submits a job to our runtime instead of doing it itself.
The runtime keeps the GPU, the queue, scheduling and priorities.

## What changed since the 2026-12-10 plan

| 2026-12-10 plan said | Today | Effect on the plan |
|---|---|---|
| Install from `hermesagent.com/install.sh` | The official project is **`hermes-agent.nousresearch.com`**, repo `github.com/NousResearch/hermes-agent` | hrm-1 installs from the official repo at a pinned tag. **Never use the `hermesagent.com` URL.** |
| Brain = Qwen 3.8 27B on llama.cpp | Brain = `qwen4-35b-a3b` on Strata (`specs/engine.md`), Bearer-key gated | Hermes never talks to the engine; it talks to loopd |
| Phase 3: build `hermes-llm-proxy` from scratch | loopd already serves `POST /v1/chat` — OpenAI shape, tools, SSE streaming, `class: chat` priority, client disconnect cancels, 503 + `Retry-After` when busy (`runtime/api/chat.go`) | hrm-2 is a small adapter: the standard `/v1/chat/completions` and `GET /v1/models` paths |
| Phase 2: smoke test directly against the engine, then switch | Not needed: loopd is ready first | hrm-3 tests through loopd from day one |
| MCP server `jarvis-mcp` | Still missing (nothing in `cmd/` serves MCP) | hrm-4 builds it |

Hermes needs a model with at least 64K context (its docs); the brain is 256K.

## Rules for every card

- Read the spec of every service you touch first (`specs/`); update it in the
  same PR; a new service gets `specs/hermes.md`.
- `go build ./... && go vet ./... && go test ./...` green;
  `jarvis-impact --base origin/main` before the PR with an `## Impact checked`
  section; one PR per card; never commit `notes/**`.
- Hermes runs as the `agent` user (the user the runtime runs as) under its
  own pinned toolchain in `~/.hermes`. No Python code of ours: glue is Go or
  bash.
- Nothing listens on anything but `127.0.0.1`. The box stays outbound-only.
- Hermes is never updated automatically. An update is a card.

## Decisions for Nathan (before hrm-5)

Defaults apply if he says "use defaults".

| # | Decision | Default |
|---|---|---|
| D1 | Where Hermes sits | **Decided 2026-12-14: inside `jarvis-chat`.** `jarvis-chat` stays the Discord bot (same token, gateway, `!` commands, reply-to-round routing, images, conversation log, other users' bots). Its plain-language replies come from Hermes instead of a direct brain call. Hermes's own Discord gateway is **not** used. |
| D2 | Hermes's own memory | On, with write approval |
| D3 | Self-written skills | On, with write approval |
| D4 | Hermes terminal tool | **Off.** Work goes through jobs (hrm-4) |
| D5 | Where it answers | Wherever `jarvis-chat` answers today (unchanged) |
| D6 | Install user | `agent` |

## Jobs

| id | driver | depends | what |
|---|---|---|---|
| hrm-1 | local | – | install Hermes from the official repo at a pinned tag, nothing connected |
| hrm-2 | local | – | loopd: `POST /v1/chat/completions` + `GET /v1/models` for OpenAI clients |
| hrm-3 | local | hrm-1, hrm-2 | point Hermes at loopd, run the four smoke tests from the CLI |
| hrm-4 | local | hrm-2 | `jarvis-mcp`: an MCP server so Hermes can submit and track jobs |
| hrm-5 | – (owner) | – | Nathan: decisions D2–D4 (D1, D5, D6 settled) |
| hrm-5b | local | hrm-3 | run Hermes headless as a local service another program can call |
| hrm-6 | local | hrm-4, hrm-5, hrm-5b | `jarvis-chat` sends plain-language replies through Hermes (flag, with fallback) |
| hrm-7 | sonnet | hrm-6 | one week of real use, then a verdict (measures the brain under chat load) |

### hrm-1 — install Hermes, pinned, nothing connected (driver: local)

Files: `scripts/install_hermes.sh` (new), `docs/hermes/VERSION.md` (new),
`deploy/hermes/config.example.yaml` (new), `specs/hermes.md` (new,
`status: trial`).

- Read the official install page first:
  `https://hermes-agent.nousresearch.com/docs/getting-started/installation`.
- Pick the latest **release tag** of `github.com/NousResearch/hermes-agent`
  and install that tag (clone at the tag, then the repo's own installer from
  that checkout, non-interactive, no browser/computer-use extras). Do not pipe
  a script from the web into a shell.
- Record `hermes --version` and `git -C ~/.hermes/hermes-agent rev-parse HEAD`
  in `docs/hermes/VERSION.md`.
- `cp -a ~/.hermes ~/.hermes.pristine`. Copy `~/.hermes/config.yaml` to
  `deploy/hermes/config.example.yaml` with every secret removed.
- No model provider, no gateway, no MCP yet.
- Check: `hermes --help` exits 0; `ss -ltnp` shows no new listener;
  `bash -n scripts/install_hermes.sh`; `go test ./specs/` green.

### hrm-2 — OpenAI paths on loopd (driver: local)

Files: `runtime/api/server.go`, `runtime/api/chat.go`,
`runtime/api/chat_test.go`, `specs/loopd.md`.

- In `server.go`, register `POST /v1/chat/completions` on the **same handler**
  as `POST /v1/chat`, behind the same bearer-token guard.
- Add `GET /v1/models`, guarded, returning
  `{"object":"list","data":[{"id":"<brain model id>","object":"model","owned_by":"jarvis"}]}`
  where the id is the loop's own model (`Deps` already knows it; add a field if
  it does not).
- `chatRequestMessage.Content` is a string today. OpenAI clients may send
  content as an array of parts (`[{"type":"text","text":"…"}]`). Accept both:
  join the text parts with `\n`; reject non-text parts with a 400 whose body is
  OpenAI-shaped (`{"error":{"message":…,"type":"invalid_request_error"}}`).
- Tests first in `chat_test.go`: (a) `/v1/chat/completions` returns the same
  reply as `/v1/chat` for the same body; (b) array content is accepted and
  joined; (c) an image part is a 400; (d) `GET /v1/models` lists the model;
  (e) both new routes 401 without the token.
- Spec: `loopd.md` Interfaces lists both routes.
- Check: `go test ./runtime/api/ ./specs/` green.

### hrm-3 — Hermes talks to loopd (driver: local)

Files: `deploy/hermes/config.example.yaml`, `docs/hermes/smoke-test.md` (new),
`specs/hermes.md`.

- Give Hermes its own loopd token (`~/.hermes/.env`, mode 0600, never in git)
  and a custom endpoint provider `jarvis` → `http://127.0.0.1:9110/v1`, model
  = the id from `GET /v1/models`, `context_length` = **one slot's** context
  on the brain engine (the engine's total context divided by its parallel
  slots, from the `engine` service's Strata flags in `docker-compose.yml` and
  `specs/engine.md`; `config/runtime.yaml` `chat_slot` says which slot chat
  uses). Read it; do not guess. Hermes needs at least 64K. Use
  Hermes's own config syntax from its "Custom Endpoint" docs page.
- From the `hermes` CLI, run and record in `docs/hermes/smoke-test.md`:
  1. "Say hello world."
  2. a 3-step reasoning question;
  3. a harmless built-in tool call — **check the tool actually ran** (Hermes's
     docs warn weak models can claim a tool call they never made);
  4. a long chat past ~70% of `context_length`, to see compression kick in.
- Confirm in loopd's log that the requests ran at class `chat`.
- If test 3 fails, stop and post the evidence as a board comment; do not tune
  the engine in this card.
- Check: the smoke-test doc has all four results with log excerpts.

### hrm-4 — `jarvis-mcp`, jobs for Hermes (driver: local)

Files: `cmd/jarvis-mcp/main.go` (new), `internal/jarvismcp/` (new, with
tests), `specs/jarvis-mcp.md` (new), a `systemd/jarvis-mcp.service` or compose
service (follow how loopd's other host-side helpers are run; say which in the
spec).

- Go, with the official SDK `github.com/modelcontextprotocol/go-sdk` (check its
  current API in its README first). Streamable HTTP on
  `127.0.0.1:<port>/mcp`, bearer token `JARVIS_MCP_TOKEN`.
- Tools, kept small: `submit_job` (title, instructions, class
  build|fix|background, driver default `local`), `job_status` (id → status,
  summary, PR link), `list_jobs` (status filter, newest 20). They call loopd's
  HTTP API — never write the job store files directly.
- Tests: each tool against a fake loopd; auth enforced; listener is
  localhost-only.
- Check: `go test ./internal/jarvismcp/ ./specs/` green; a manual
  `submit_job` with a "say hello world" job reaches the store as `ready`.

### hrm-5 — Nathan's step

- Answer D2–D4 (or "use defaults"). D1 is decided: Hermes runs inside
  `jarvis-chat`, same bot. D5 is `jarvis-chat`'s existing behaviour. No new
  Discord app.

### hrm-5b — Hermes as a headless local service (driver: local)

Files: `scripts/install_hermes.sh`, `deploy/hermes/config.example.yaml`,
`docs/hermes/service.md` (new), `specs/hermes.md`.

- From Hermes's official docs, find how another program sends it a message
  and gets the reply, keeping a **session per Discord user** so its memory and
  skills work across messages. Prefer, in order: an OpenAI-compatible API
  server mode, then any documented HTTP/API mode, then a one-shot CLI call
  with a session id. Quote the doc page you used.
- Run that mode as a systemd **user** service for `agent` (linger on),
  listening on `127.0.0.1` only, with a bearer token in `~/.hermes/.env`.
- Hermes's own messaging gateways (Discord etc.) stay **off**: `jarvis-chat`
  owns Discord.
- Add the `jarvis` MCP server (hrm-4) to Hermes's config; memory/skills with
  write approval (D2, D3); terminal tool off (D4).
- Check: `curl` with the token sends "Say hello world." and gets a reply; a
  second call in the same session can recall the first; `ss -ltnp` shows the
  listener on `127.0.0.1` only; `systemctl --user -M agent@ status` active.

### hrm-6 — `jarvis-chat` talks through Hermes (driver: local)

Files: `cmd/jarvis-chat/` (the plain-language reply path), its tests,
`specs/chat.md`, `specs/hermes.md`.

Read `specs/chat.md` first. Name clash: `jarvis-chat`'s action layer is
already called "hermes" (`hermes.CallCapability`, "Hermes actions") — that is
our code, not Hermes Agent. Call the new client `hermesagent` and say so in
both specs.

- New env `HERMES_AGENT_URL` (+ token file). Unset = today's behaviour exactly.
- When set, the **plain-language** reply path for the owner's messages sends
  the message (with the image caption already injected, as today) to Hermes
  with session id = the Discord user id, and posts Hermes's answer.
- Everything else is unchanged and stays in `jarvis-chat`: `!` commands, a
  reply to a bot message going to the round's inbox, image download +
  `image.describe`, the conversation log in
  `notes/conversations/discord-<date>.md`, other users' bots, NoBrakes.
- Hermes down, timeout (60 s) or error → fall back to today's brain path for
  that message and log one warning line.
- The existing "Hermes actions" (enqueue_job, set_automode, …) are what
  Hermes reaches through `jarvis-mcp` (hrm-4); list any action `jarvis-mcp`
  lacks as a follow-up card rather than dropping it.
- Tests first: env unset → old path; set → message goes to a fake Hermes with
  the user id as session; fake Hermes 500 → fallback reply; a `!build` and a
  reply-to-bot message never reach Hermes.
- Rollout: set `HERMES_AGENT_URL` in the live env and restart `jarvis-chat`;
  rollback = unset it and restart.
- Check: `go test ./cmd/jarvis-chat/ ./specs/` green; live, a DM "hello
  world" is answered by Hermes (its log shows the request), `!pause` still
  works, and the day's `discord-<date>.md` has both turns.

### hrm-7 — a week of real use, then a verdict (driver: sonnet — measures the brain under chat load)

- Collect: chat latency (first token) from loopd's log, how often chat waited
  on a busy slot, jobs Hermes submitted and how they ended, any memory/skill
  writes it asked for.
- Verdict in `docs/hermes/verdict.md`: keep as the chat front end / keep
  beside the existing `jarvis-chat` bot / drop. On keep, say what retires.

## Open questions

1. Decided: Hermes runs inside `jarvis-chat` (D1). Later, other users' bots
   can get Hermes too (one session per user); that is a follow-up, not v1.
2. Hermes vs the DSA trial (dsh): both are outside agents on our queue. They do
   not conflict — Hermes is the chat front end, dsh a job driver — but hrm-7's
   verdict should mention any overlap.
