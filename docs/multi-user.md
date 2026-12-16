# Multi-user Jarvis — design (card mu-1)

Decided 2026-12-12 for the plan in `docs/work-board/multi-user-plan.md`.
This is the contract mu-2..mu-9 build to. Where a card's text in the plan
and this document differ, this document wins; change it in the PR that
changes the interface.

Scope: users, ownership, identity per entry point, per-user bots,
fairness, privacy, auth. Strata parallelism is mu-7's measurement and is
not decided here.

## 1. User record

One record per person or agent. Stored by `internal/users` (mu-2) in a
single JSON file `~/.local/share/jarvis/users.json` (a JSON list, written
tmp + rename).

```json
{
  "id": "nathan",
  "display_name": "Nathan",
  "kind": "human",
  "role": "owner",
  "discord_user_id": "123456789012345678",
  "bot": {"name": "Jarvis", "secret": "discord-bot-nathan"},
  "priority": 100,
  "created_at": "2026-12-12T00:00:00Z"
}
```

| field | type | rule |
|---|---|---|
| `id` | string | short slug `^[a-z][a-z0-9-]{1,23}$`, unique, immutable. It is the owner value everywhere. |
| `display_name` | string | shown in the UI, Discord notes and spoken notices. |
| `kind` | `human` \| `agent` | an `agent` user is another AI. It has no voice and no dashboard login; it uses the CLI (`$JARVIS_USER`) and, if it has one, a bot. |
| `role` | `owner` \| `member` | exactly one `owner` (Nathan). `Save` refuses a file with zero or two owners. |
| `discord_user_id` | string | the user's Discord snowflake (string, never a number: JSON float loss). Empty allowed for an `agent` without Discord. Unique when set. |
| `bot` | object or null | `name`: the Discord application name; `secret`: the **name** of the key in the secrets store (`jarvis-secrets get <secret>`). The token is never in `users.json`, never in the repo. Null = the user has no bot yet. |
| `priority` | int | higher wins. Default `50` for a member, `100` for the owner. Used by fairness (§5) and preemption (§5). |
| `created_at` | RFC 3339 UTC | set by `Add`. |

`Load` on a missing file returns one default user: `nathan`, `human`,
`owner`, `priority 100`, `bot {name: "", secret: ""}` with the existing
bot token still read the old way (§4). That keeps a box with no
`users.json` working exactly as today.

Go interface (mu-2, package `users`): `type User struct` with the json
tags above; `type Bot struct{Name, Secret string}`;
`Load(path string) ([]User, error)`, `Save(path string, us []User) error`,
`Get(us []User, id string) (User, bool)`,
`ByDiscordID(us []User, did string) (User, bool)`,
`Add(us []User, u User) ([]User, error)` (duplicate id or duplicate
discord id refused), `Update(us []User, id string, fn func(*User)) ([]User, error)`
(`id` and `created_at` cannot change), `Owner(us []User) User`,
`DefaultPath() string` (honours `$JARVIS_USERS_FILE`, else the path above),
`const DefaultOwner = "nathan"`, and `Resolve(owner string) string`
which returns `DefaultOwner` for the empty string — **every reader of an
`owner` field calls `users.Resolve`**.

CLI (mu-2): `jarvis-users list | show <id> | add -id -name -kind -role
-discord [-priority N] | set <id> key=value`. `set` accepts
`display_name`, `discord_user_id`, `priority`, `bot.name`, `bot.secret`;
it refuses `role=owner` for a second person. No `rm` in v1 (records are
referenced by old jobs); a user is retired with `set <id> disabled=true`
(extra field `disabled bool`, omitted when false, blocks login and bot
start, keeps history readable).

## 2. Ownership

`owner` is a user id (string). **Empty means `nathan`**, resolved when
read, never by rewriting old files — so the migration is a no-op: nothing
that exists today is touched and everything reads as Nathan's.

| record | where `owner` lives | set by | card |
|---|---|---|---|
| agent job | `Spec.Owner` in `job.json` (`json:"owner,omitempty"`) | `jarvis-jobs add -owner`, chat, voice schedule_job, plan upload, plane-bridge (→ `nathan` until mu-5) | mu-3 |
| kanban task | `owner` in the task JSON | dashboard create (logged-in user), `jarvis-kanban` (`$JARVIS_USER`) | mu-3 (field + CLI), mu-9 (filter) |
| chat session | `owner` on each history record; history files are per user | the bot that received the message | mu-5 |
| voice call | `owner` on the voice window and call log | the caller's session (§3) | mu-4 |
| GPU lease / window | `owner` in the lease and window state and events | requester; default `nathan` | mu-4 |
| plan upload / plan item | `owner` in the plan's JSON | the uploader | mu-9 |
| memory chunks | `owner` in chunk `meta` | the indexer, from the source record | mu-5 |
| notes (`done/system/asked`) | not owned; they stay Nathan's standing record | – | – |

Rules:
- A job's owner never changes after creation. A child job (a split, a
  review, a follow-up) inherits the parent's owner.
- Machine-originated jobs (scheduler, the weekly-audit plugin, improve
  loop, reviews of the owner's own PRs) are `nathan`'s, as today.
- The owner field is data, not authority: authorization is decided at the
  entry point from the authenticated user (§3), never from a client-sent
  `owner` — except the CLI and trusted in-box callers (§3).

## 3. Identity per entry point

Each entry point turns its authentication into one user id **once**, at
the edge, and passes it down as `owner`.

| entry | how the user is found | fallback |
|---|---|---|
| Discord bot | the bot that received the event *is* the user (`bot.secret` → user id, bound at startup). A DM from a `discord_user_id` that is not that bot's user is refused with a one-line notice. | the legacy single bot = `nathan` |
| Dashboard | the logged-in user from the session cookie (mu-9). | login off (today): every request is `nathan`, owner role |
| Voice | the caller's session: the voice window is opened with an `owner` (`POST /window/voice` body `{"owner": "<id>"}`); the voice client is bound to a user at pairing time by the user's `discord_user_id` or a per-user voice token in the secrets store (decided in the voice plan, out of scope here). | no owner given → `nathan` |
| CLI | `-owner <id>` flag, else `$JARVIS_USER`, else `nathan`. Unknown id → exit 2 with "unknown user". | – |
| Agent rounds | a round runs as its job's owner: the runner exports `JARVIS_USER=<job owner>` into the round env, so everything the round enqueues inherits it. | – |

The CLI and in-box HTTP callers (resourced, loopd, dashboard backends on
the LAN) are trusted to name an owner: they run on the box under the
agent account. The privacy rule (§6) is enforced in the dashboard and
chat layers, where a user is authenticated, not in the store.

## 4. Per-user bots

**Decision: one `jarvis-chat` process, one Discord client per user
(N clients).** Not one container per bot.

Reasons:
- Zero new moving parts per user: no compose service, spec, image,
  health probe or port per person. Adding a user is a data change
  (`users.json` + one secret), which is what mu-6 needs to automate from a
  dashboard page. One container per bot would mean editing compose and
  restarting from a web flow.
- The expensive resources are shared anyway: the brain engine client, the
  memory client, RabbitMQ, the agentjob store, loopd. N containers would
  each hold copies of that wiring.
- discordgo clients are cheap (one websocket each); at the scale of "a
  partner, a few friends, another AI" this is a handful of sockets.
- Adding or removing a user's bot does not restart anyone else's: the
  daemon starts and stops one client at a time (a reload on SIGHUP and on
  a `users.json` mtime change, polled every 30 s).

Costs accepted: one panic can take every bot down (each client's handler
runs under `recover`, logging the user id, so a bad message from one user
cannot kill the others); chat's single container restart briefly drops
all bots (they reconnect in seconds).

Mechanics for mu-5:
- At startup and on reload, `jarvis-chat` loads `users.json`, and for each
  non-disabled user with a `bot.secret` reads the token with the same
  reader the dashboard secrets store uses (`~/.local/share/jarvis/secrets/<name>`,
  mounted ro into the container) and opens a client. A missing secret
  logs `bot for <id>: secret <name> not found` and skips that user only.
- The legacy bot (token from `discord.env`) stays and runs as `nathan`
  until Nathan's record carries `bot.secret`; if both exist, the record
  wins and the legacy token is ignored.
- Every handler takes a `userCtx{User}` created from the client it came
  from; there is no package-level "the owner". Daemon commands
  (`!build`, `!fix`, `!photo*`, …) stamp `owner` on what they enqueue.
- Owner-only commands (`!restart`, `!restart-service`, `!automode`,
  `!fullauto`, `!keepgoing`, `!pause`, `!opus*`, `!igpu`) are refused for
  `member` with "owner only". Members get `!build`/`!fix` (class and
  driver defaults unchanged, cloud drivers not available), `!photo*`, and
  plain chat. A mode change stays a switch (standing rule).
- Chat history, the conversation log
  (`notes/conversations/discord-<date>.md` gets a `[user]` tag; Nathan's
  existing lines are untouched) and memory search are per user (§6).
- Replies from a bot go only to that user's DM channel. Job result
  notices go to the job owner's bot, not Nathan's.
- Rate guard: per user, 10 messages/min into the brain; over → one notice.

The "Add user" flow (mu-6) writes the record and the secret, then pokes
the reload endpoint (`POST /reload` on chat's existing dashboard port is
not assumed; mu-6 uses the mtime poll, so no new port).

## 5. Fairness and priority

Today order is class (fix → build → background), then priority, then
age. Class stays the first key. New order for `jarvis-jobs next` (mu-8):

1. **class** (unchanged);
2. **owner round-robin** among owners that have a *ready* job in that
   class: the owner whose most recent *started* job is oldest goes first
   (never-started = oldest). Owners with nothing ready are skipped, so a
   lone user is never slowed;
3. **effective priority** of the job (job priority + the owner's per-user
   bump, below);
4. age.

Per-user priority: `priority` on the user record is the base. The
settings page (pf-1 store, edited in mu-8) holds per-deployment overrides
under key `users.<id>.priority` (int) and `users.<id>.can_preempt_gpu`
(bool; default true for the owner role, false for members). Effective job
priority = `Spec.Priority` + `user priority − 50` (so a member at 50
changes nothing; Nathan at 100 gets +50). Bumps never cross classes.

Round-robin state: `last_started` per owner, derived from job state files
(`started_at` of the latest job per owner), not a new store — it survives
restarts and needs no migration.

**GPU preemption (the game rule).** resourced decides GPU contention
between tenants (voice call, game, capability windows). A request from
owner A may preempt a running tenant of owner B when all hold:
- A's `can_preempt_gpu` is true;
- A's effective user priority > B's;
- the tenant is preemptible: a **game** and the **owner role** may
  preempt a **voice call**, a photo window or a capability lease; nothing
  preempts a running game except the game's own owner leaving, and a
  Sunshine stream never preempts anything (standing rule: only a Steam
  game takes the 4090).
Preemption ends B's lease with the existing revoke path, and a spoken or
DM notice names who and why ("Nathan started a game; your call ended").
Equal priority never preempts: the holder keeps it and the new request
queues FIFO as today. Same-owner requests are unchanged.

The brain's Strata slots are shared by the job loop and chat; slot
assignment per user is mu-7/mu-8's to define from the measurement, and
fairness for them is the round-robin above.

## 6. Privacy

- **Member**: sees and acts on only records whose `owner` is theirs —
  jobs, kanban tasks, chat history, calls and call logs, plans, leases.
  They may see *that* the GPU is held (tenant and owner name only, the
  "who holds what" panel shows the owner display names to everyone so
  contention is explainable), but not job titles, prompts, transcripts or
  chat of others.
- **Owner**: sees everything, plus the users, settings and secrets pages.
- **Agent** users: same as members.
- Memory search (`/search`) takes an optional `owner`; chat and the
  dashboard pass the authenticated user. A member's search returns chunks
  whose `meta.owner` equals them. `repo-doc` chunks (docs, specs) have no
  owner and are visible to all; job/transcript/queue chunks carry the
  job's owner. The owner's searches are unscoped. Missing `meta.owner`
  reads as `nathan` — old chunks stay Nathan-only for members.
- Enforcement lives at the edges that authenticate (dashboard handlers,
  chat), as a single helper `users.CanSee(viewer User, owner string) bool`
  (owner role → true; else `Resolve(owner) == viewer.id`). All list and
  detail handlers call it; a detail request for another's record answers
  404, not 403 (no existence leak).
- Secrets: members have no access to the secrets store page; a user's bot
  token is written by the owner-run Add-user flow only (mu-6).
- Logs and notes never carry bot tokens; `users.json` carries no secret.

## 7. Auth (dashboard)

- **Until mu-9 lands**: login stays off (PR #395), the dashboard is
  LAN-only and every request is `nathan`/owner. Do not add another login
  before mu-9.
- **mu-9**: Discord OAuth2 authorization-code flow. Each user already has
  Discord, so no passwords. Scope `identify` only. Client id and secret
  live in the secrets store (`discord-oauth-client-id`,
  `discord-oauth-client-secret`); redirect URI is the LAN address
  (`http://111.1.2.27:8080/auth/callback`, never localhost).
- The callback fetches `/users/@me`, maps `id` → `users.ByDiscordID`; an
  unknown Discord id is refused ("ask Nathan to add you"). No
  self-registration.
- Session: a signed cookie `jarvis_session` (HMAC-SHA256, key in the
  secrets store `dashboard-session-key`, generated on first start if
  absent), payload `{user_id, issued_at, expires_at}`, 7-day expiry,
  `HttpOnly`, `SameSite=Lax`, `Secure` only when served over TLS. `state`
  param checked against a short-lived cookie on callback. Logout clears it.
- Role gates: `/users`, `/settings`, `/secrets`, `/map` write actions —
  owner only. Everything else filters by §6.
- **LAN bypass flag**: env `DASHBOARD_AUTH=off|on` (default `off` until
  Nathan turns it on). With `off`, every request is `nathan`. It exists
  so the rollout cannot lock Nathan out; turning it on is Nathan's call.
- Timestamps in the UI are rendered with moment in the viewer's timezone
  (standing rule).

### 7.1 Audit of the auth surface, 2026-12-12 (job chat-1797123979-3db0)

Nathan asked for the login to be fixed; on being shown the three auth
surfaces he chose to **wait for mu-9** rather than build an interim one.
What was measured, so mu-9 starts from facts and not from memory:

| surface | state on the box | evidence |
|---|---|---|
| dashboard `:8080` | **no login at all** — `DASHBOARD_AUTH` is unset, so `authActive()` is false and every request is `nathan`/owner | `/`, `/map`, `/secrets`, `/healthz` all answer 200 from `111.1.2.27` with no credentials; the container logs `credentials present but login is off (DASHBOARD_AUTH != on)` |
| loopd `/ui/` | **login works** — sign in with the bearer token, get a session cookie | `POST /ui/login` → 302 `/ui/` + `loopd_ui=…; Path=/ui/; HttpOnly; SameSite=Lax; Max-Age=43200`; wrong password → 401 |
| mu-9 (Discord OAuth) | **not started** — blocked on two things, both outside the repo | see the list below |

Two things mu-9 inherits from this audit:

1. **The shared password is still the bootstrap placeholder.** The
   dashboard container carries `DASHBOARD_USER=jarvis` and
   `DASHBOARD_PASS=CHANGE-ME-dashboard` from
   `~/.config/jarvis/dashboard.env` (PR #390 wired the file in; PR #395
   then stopped credentials alone from switching the middleware on). It
   is inert while login is off, but it is the literal placeholder string
   it was created with and was never rotated, so it must be dropped
   before `DASHBOARD_AUTH=on` is ever set — a dashboard "protected" by an
   unrotated placeholder is not protection. It is not in the repo (not in
   `bootstrap.env.example`), so this is the only place the fact is
   recorded. mu-9 replaces the password entirely with Discord OAuth.
2. **loopd's login is unreachable from the LAN.** It works, but loopd
   listens on `127.0.0.1:9110`, so a phone or laptop never reaches
   `/ui/login`. The non-loopback listen (card c51f532) requires TLS and
   certificates exist at `~/.config/jarvis/tls/loopd.{crt,key}`, but the
   listener is not switched over. That is a separate decision from mu-9 —
   a dashboard login Nathan can use from his phone does not make loopd's
   UI reachable, and the two should not be conflated.

What mu-9 needs before its first line of code:

- `internal/users` (mu-2) — the OAuth callback maps a Discord id through
  `users.ByDiscordID`, and that store does not exist yet.
- A Discord application from Nathan, with
  `http://111.1.2.27:8080/auth/callback` registered as a redirect (never
  localhost — standing rule), and its id and secret stored as
  `discord-oauth-client-id` / `discord-oauth-client-secret` via
  `jarvis-secrets add`. Neither secret is in the store today.

Both cards are already in the agent queue as `ready` (job `mu-2`,
driver local; job `mu-9`, driver sonnet), so nothing needs to be queued
for mu-9 to happen — it needs the two prerequisites above, and mu-2 to
land first.

## 8. Interfaces the follow-up cards must match

Names are exact so the cards do not drift.

**mu-2 — `internal/users`, `cmd/jarvis-users`, `specs/jarvis-users.md`**
- Types/functions as in §1 (`User`, `Bot`, `Load`, `Save`, `Get`,
  `ByDiscordID`, `Add`, `Update`, `Owner`, `DefaultPath`,
  `DefaultOwner`, `Resolve`, `CanSee`).
- Env `JARVIS_USERS_FILE` (path override), `JARVIS_USER` (CLI identity).
- Tests: default on missing file; add/get round trip; duplicate id and
  duplicate discord id refused; `ByDiscordID`; two owners refused;
  `Resolve("")=="nathan"`; `CanSee` table.

**mu-3 — owner on jobs (and kanban)**
- `agentjob.Spec.Owner string \`json:"owner,omitempty"\``; read through
  `users.Resolve`. `Store` list filter: `ListOpts.Owner string`
  (empty = all).
- CLI: `jarvis-jobs add -owner <id>` (default `$JARVIS_USER`, else
  `nathan`; unknown id → exit 2), `jarvis-jobs list -owner <id>`, an
  OWNER column. Round env gets `JARVIS_USER=<owner>`.
- `/api/jobs` JSON adds `owner`; the jobs table gets an Owner column.
- Kanban task JSON gets `owner`; `jarvis-kanban add -owner`.
- No data migration. Existing callers pass nothing (→ `nathan`).

**mu-4 — owner on leases/windows and "who holds what"**
- Lease and window structs gain `Owner string \`json:"owner,omitempty"\``;
  `POST /lease` body and `POST /window/voice` body accept `"owner"`;
  `GET /state` returns it; events `lease.*`/`window.*` carry it.
- Dashboard panel "GPU & slots now": rows of tenant, owner display name,
  since, until (calls), and per Strata slot the running job id + owner.
  Visible to every logged-in user (§6, names only).

**mu-5 — per-user bots**
- As §4: N clients in `jarvis-chat`, `userCtx`, `members` command gate,
  per-user history/log tag/memory scoping, mtime-poll reload (30 s).
- Chat history files: `~/.local/share/jarvis/chat/<user>.json` for
  non-owner users; Nathan's existing history location is unchanged.
- Specs: chat, jarvis-discord (token read path, per-user clients).

**mu-6 — Add-user flow (dashboard, owner only)**
- Writes the user record with `users.Add` and the token with the
  existing secrets store under the name `discord-bot-<id>`, setting
  `bot.secret` to that name. The token field is a password input, never
  logged, never echoed, never put in a URL.
- Invite URL: `https://discord.com/oauth2/authorize?client_id=<id>&scope=bot&permissions=<DM + send + read history>`
  (client id is public; shown, not secret).
- "Test" shows online/offline from chat's per-user client state, read via
  the dashboard's existing chat health path (mtime poll picks the bot up
  within 30 s).

**mu-7 — Strata parallelism** (independent of this design; picks `PARALLEL`
and keeps `config/runtime.yaml` `slots`/`chat_slot` consistent).

**mu-8 — fair scheduling + priority**
- Ordering and effective priority exactly as §5.
- Settings keys `users.<id>.priority`, `users.<id>.can_preempt_gpu`.
- resourced preemption per §5 with a notice; tests: round-robin across
  two owners; lone owner unaffected; class still first; a member's call
  preempted by the owner's game; equal priority queues, no preempt.

**mu-9 — dashboard login and roles** — as §7, with `users.CanSee` on every
list/detail handler (§6) and `DASHBOARD_AUTH`.

## 9. Deliberately not decided

- Voice pairing mechanism (which voice client is which user): the voice
  plan; mu-4 only needs the `owner` field on the window.
- Per-user disk or token quotas: not needed at this scale; revisit if a
  member's jobs crowd the loop (fairness §5 is the guard).
- Per-user cloud-model budgets: cloud stays opt-in by the owner
  (standing rule); members cannot name cloud drivers.
- Strata slot count: mu-7.
