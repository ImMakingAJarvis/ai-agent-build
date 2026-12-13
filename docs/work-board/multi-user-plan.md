# Multi-user Jarvis: users, ownership, per-user bots, shared brain

Nathan (voice, 2026-12-12): other people (e.g. his partner, later
others, even another AI) should be able to use Jarvis. Everything gets an
**owner**: jobs, chats, calls, GPU leases. Each user has **their own
Discord bot** (not a shared one), with an easy flow to create it. Nathan
wants to **see who is reserving what**. Priorities must be configurable
per deployment (e.g. Nathan's game beats his partner's call). And the
brain should serve more than one person at once: raise Strata's
parallelism if it fits.

Written against origin/main 42014cb. Separate from the LiveKit,
plan-flow and VoiceChat plans; builds on the plan-flow settings page
(pf-1/pf-2/pf-7).

## Strata parallelism: what we know (2026-12-12, live box)

- Strata runs Qwen4-35B-A3B (MoE, ~3B active) with `PARALLEL` unset →
  "fit to the card" chose **2 slots** (`slots_effective 2`, 1 batch
  group). The 4090 shows 23.8 / 24.0 GiB used. `CONTEXT=256k`, q4_0 KV.
  The entrypoint accepts `PARALLEL` 1–8; `strata serve` also has
  `--batch-groups` and `--max-queue`.
- **Experts do not move between users.** All 35B of weights (every
  expert) are already resident in VRAM. Concurrent requests are batched:
  each decode step runs every active user's next token through the
  model in one pass, and each token is routed to its own experts. When
  two users' tokens hit the same experts, those weights are read once
  for both — which is why batching an MoE is cheap. Nothing is swapped
  in or out per user.
- **KV cache (the "context memory") is per conversation**, not shared
  between users, except an identical prefix (same system prompt) can be
  reused if the engine does prefix caching. Unknown for Strata:
  whether the 256K context is one pool shared by the slots (allocated as
  needed, like vLLM's paged KV / llama.cpp `--kv-unified`) or reserved
  per slot. That decides whether 3–4 slots fit. mu-7 measures it.

## Gaps

1. No user records; nothing has an owner.
2. One Discord bot (jarvis-chat) for everyone; no per-user bots, no
   onboarding.
3. No "who holds what" view (leases, windows, running jobs, calls).
4. Scheduling is per job class, not fair between users; priorities are
   global.
5. Strata parallelism is the auto pick (2); unmeasured above that.
6. The dashboard has no login or roles (open on the LAN).

## Jobs (design first)

| id | driver | depends | what |
|---|---|---|---|
| mu-1 | sonnet | – | design doc: users, roles, ownership, auth, bots, fairness |
| mu-2 | local | mu-1 | `internal/users` store + `jarvis-users` CLI |
| mu-3 | local | mu-2 | `owner` on jobs (store, CLI, dashboard column) |
| mu-4 | local | mu-2 | `owner` on GPU leases/windows + "who holds what" panel |
| mu-5 | sonnet | mu-3 | per-user Discord bots in jarvis-chat |
| mu-6 | sonnet | mu-5 | "Add user" onboarding flow (create bot, store token, invite) |
| mu-7 | sonnet | – | Strata parallelism measurement (2/3/4 slots) and pick |
| mu-8 | sonnet | mu-3,pf-8 | fair scheduling + per-user priority in settings |
| mu-9 | sonnet | mu-2 | dashboard login and roles |

Every card: read the spec of each service you touch first, update specs
in the same PR, `go test ./...` passes, one PR per card. Never write a
token or secret into the repo, a job, a note or a PR.

---

### mu-1 — design (driver: sonnet)

Write `docs/multi-user.md` (one PR, no code). Decide and write down:
- **User record**: `id` (short slug), `display_name`, `kind`
  (`human` | `agent`), `role` (`owner` | `member`), `discord_user_id`,
  `bot` (name + secret key name in the secrets store, never the token),
  `priority` (int), `created_at`. Nathan is the one `owner`.
- **Ownership**: which records get `owner` (jobs, kanban tasks, chat
  sessions, voice calls, GPU leases/windows, plan uploads); default
  `nathan` for everything that exists today (migration = no-op default).
- **Identity per entry point**: Discord bot → its user; dashboard →
  logged-in user (mu-9); voice → the caller's session; CLI → `-owner`
  flag, default from `$JARVIS_USER`.
- **Per-user bots**: one Discord application per user, run by the same
  jarvis-chat process (N clients) or one container per bot — pick one,
  with reasons.
- **Fairness**: within a class, round-robin across owners with ready
  jobs; per-user priority bumps; the owner role can preempt (game rule).
- **Privacy**: members see their own jobs/chats; the owner sees all.
- **Auth**: dashboard login via Discord OAuth (each user already has
  Discord) with a session cookie; LAN-only stays as is until then.
List the follow-up cards' exact interfaces so mu-2..mu-9 match.

### mu-2 — users store and CLI

Files: new `internal/users/users.go`, `users_test.go`, new
`cmd/jarvis-users/main.go`, new `specs/jarvis-users.md`.
Store: one JSON file `~/.local/share/jarvis/users.json` (list of the
mu-1 record; write tmp + rename). Functions: `Load`, `Save`, `Get(id)`,
`ByDiscordID(id)`, `Add`, `Update`. `Load` on a missing file returns one
default user `nathan` (role owner). CLI: `jarvis-users list | show <id>
| add -id -name -kind -role -discord | set <id> key=value`.
Tests: default on missing file, add/get round trip, duplicate id
refused, ByDiscordID.
Check: `go test ./internal/users/ ./specs/`.

### mu-3 — owner on jobs

Files: `internal/agentjob` (Spec + state), `cmd/jarvis-jobs/main.go`
(`add -owner`, `list -owner <id>`, owner column), the dashboard jobs
table + `/api/jobs` JSON, `specs/jarvis-jobs.md`, `specs/dashboard.md`.
`owner` string, empty on old jobs = `nathan` when read. `jarvis-jobs add`
default owner: `$JARVIS_USER`, else `nathan`. Every place that creates
a job today (voice schedule_job, chat, plan upload, plane-bridge) passes
`nathan` for now (mu-5 changes chat).
Check: `go test ./internal/agentjob/ ./cmd/jarvis-jobs/ ./internal/dashboard/`.

### mu-4 — owner on GPU leases + "who holds what"

Files: `internal/resources` (lease struct), `cmd/resourced` (lease and
window state include `owner`; `POST /window/voice` and capability lease
requests accept `owner`, default `nathan`), dashboard panel "GPU & slots
now" on the main page: each lease/window with tenant, owner, since,
until (calls), and the running job per Strata slot with its owner.
Specs: resourced, dashboard.
Check: `go test ./internal/resources/ ./cmd/resourced/ ./internal/dashboard/`.

### mu-5 — per-user Discord bots (driver: sonnet)

Per mu-1's choice. Each bot reads its token from the secrets store by
the user's `bot` key name; every message it handles carries that user's
id as owner (jobs, chat history kept per user, memory search scoped per
mu-1's privacy rule). Nathan's existing bot keeps working unchanged as
user `nathan`. Specs: chat, jarvis-discord.

### mu-6 — "Add user" flow (driver: sonnet)

Dashboard page (owner only): step 1 name/kind; step 2 a checklist with
links to the Discord Developer Portal to create the application and bot
(what to tick: bot scope, message content intent); step 3 paste the bot
token into a password field that goes straight to the existing secrets
store (`internal/dashboard/secrets.go`) — never logged or echoed; step 4
the generated invite URL (client id + permissions) and a "test" button
that starts the bot and shows online/offline. Writes the user record via
`internal/users`.

### mu-7 — Strata parallelism (driver: sonnet)

Measure, then choose. Run only when no local round is running (or in a
`jarvis-swap` maintenance window), and always leave the brain healthy.
For `PARALLEL` = 2, 3, 4 (compose env `PARALLEL` on the `engine`
service, restart the container): record VRAM used, the effective slots
and context per slot from `strata status --json` and the startup log,
single-stream and all-slots-busy tokens/s with `strata bench`, and
time to first token. Answer in `docs/engine-choice.md` ("Strata
parallelism"): is KV one shared pool or per slot, does a long 67K-token
round in one slot shrink the others, and the throughput curve. Set the
best value in compose (keep the chat slot reservation in
`config/runtime.yaml` consistent: `slots` and `chat_slot`). Specs:
engine, loopd.

### mu-8 — fair scheduling and per-user priority (driver: sonnet)

`jarvis-jobs next`: within the top class, pick the owner whose last
started job is oldest (round-robin), then priority, then age. Settings
page (pf-1 store): per-user priority and "can preempt GPU" (owner role
default yes). resourced (pf-8 list): a GPU request from a user with
higher priority may preempt an equal tenant from a lower one (e.g.
Nathan's game ends his partner's call, with a spoken notice). Tests for
the round-robin and the cross-user preemption.

### mu-9 — dashboard login and roles (driver: sonnet)

Discord OAuth2 login (authorization-code flow; client id/secret in the
secrets store), signed session cookie, `owner`/`member` roles from
`internal/users`. Members see only their own jobs, plans, chats and
leases; the owner sees everything and the settings/users pages. Keep a
LAN-only bypass behind a config flag until Nathan turns it off.
