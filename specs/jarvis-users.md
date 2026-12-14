---
id: jarvis-users
name: Users store (jarvis-users CLI, internal/users)
summary: The multi-user store — one JSON file of user records (owner/member, per-user bot) and the CLI to list, show, add and edit them.
group: agent
kind: cli
status: active
binaries: [cmd/jarvis-users]
ports: ["— (CLI)"]
docs: [docs/multi-user.md]
---

## Purpose

- `internal/users` (card mu-2) is the store every later multi-user card
  builds on: one record per person or agent, owned by nothing — records
  elsewhere (jobs, chats, calls, GPU leases) carry an `owner` field that
  names a user id. The contract is `docs/multi-user.md` §1.
- `Load` on a missing file returns one default user (`nathan`, human,
  owner, priority 100), so a box with no `users.json` works exactly as
  before; nothing rewrites old files. An empty `owner` field resolves to
  `nathan` via `users.Resolve` when read.
- `jarvis-users` is the operator CLI: `list`, `show <id>`,
  `add -id -name -kind -role -discord [-priority N]`,
  `set <id> key=value`. No `rm` in v1 — records are referenced by old
  jobs; a user is retired with `set <id> disabled=true`.

## Interfaces

- Go package `internal/users`: `User`/`Bot` structs with the JSON tags of
  the design doc; `Load`, `Save`, `Get`, `ByDiscordID`, `Add`, `Update`,
  `Owner`, `DefaultPath`, `Resolve`, `DefaultUser`, `DefaultOwner`, and
  `CanSee(viewer, owner)` — the §6 privacy helper the dashboard calls on
  every job/plan/queue list and detail (mu-9).
- Scheduling resolution (mu-8): `UserOverride{Priority *int;
  CanPreemptGPU *bool}` (JSON `priority`, `can_preempt_gpu`; stored in
  `settings.json` under `users.<id>`, owned by `internal/settings`) and
  `Effective(id, us, overrides) (priority int, canPreempt bool)` — base
  priority is the record's `priority` (0 → role default), an override
  replaces it; `can_preempt_gpu` defaults by role (owner yes, member
  no) and an override replaces it. An id absent from the records
  resolves to `NeutralPriority` (50) and no preempt right, so a corrupt
  or missing store degrades to uniform behavior. Exported constants
  `PriorityOwner` (100) / `PriorityMember` (50).
- `Bot` also carries `client_id` (mu-6) — the Discord application id,
  public, used to build the bot invite URL. It is written by the
  dashboard's add-user flow (`POST /api/users`); `jarvis-users set` does
  not expose it yet.
- CLI subcommands as above; `set` accepts `display_name`,
  `discord_user_id`, `priority`, `role`, `bot.name`, `bot.secret`,
  `disabled`, and refuses `role=owner` for a second person.
- Invariants: exactly one `owner` (`Save` refuses zero or two); user ids
  are unique slugs `^[a-z][a-z0-9-]{1,23}$`, immutable; `created_at` is
  immutable; discord ids are unique when set.

## Configuration

- `JARVIS_USERS_FILE` — overrides the store path (tests and alternate
  boxes). Unset: `~/.local/share/jarvis/users.json`.
- No env files, no network. The bot `secret` field holds the *name* of a
  key in the secrets store (`jarvis-secrets get <secret>`), never the
  token.

## Data

- `~/.local/share/jarvis/users.json` — a JSON list of user records
  (schema: `docs/multi-user.md` §1), written tmp + rename. No tokens or
  secret values, only the name of the secret key.
- The file is optional: absent or empty, every reader sees the default
  owner. A file that exists but does not parse is an error, not a silent
  default.

## Deploy

    go build -o /tmp/jarvis-users ./cmd/jarvis-users && sudo install -m 755 /tmp/jarvis-users /usr/local/bin/jarvis-users

No service restart: a CLI. Other components pick the store up by reading
the file (mu-4+); `Save` is atomic, so readers never see a half write.

## Verify live

    jarvis-users list          # the store (or the default nathan when the file is absent)
    jarvis-users show nathan
    JARVIS_USERS_FILE=/tmp/u.json jarvis-users add -id test-u -name "Test" -kind human -role member
    JARVIS_USERS_FILE=/tmp/u.json jarvis-users show test-u && rm /tmp/u.json

## Failure modes

- Hand-edited file with zero or two owners: `Load` still reads it, but
  `Save` refuses until exactly one owner remains; `Owner` falls back to
  the default nathan so a read never crashes.
- Duplicate id or discord id on `add`: refused with the id that owns it.
- Two writers at once: each `Save` is atomic (tmp + rename) so the file
  is never corrupt, but there is no lock — last writer wins. The store
  is written by the operator CLI and the mu-6 onboarding flow, not
  concurrently in practice.
- `role=owner` on a second person is refused by the CLI; demoting the
  only owner to member leaves zero owners and `Save` refuses the write.