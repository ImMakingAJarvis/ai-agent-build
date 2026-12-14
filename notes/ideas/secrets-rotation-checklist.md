# secrets-rotation-checklist — what to rotate, when, and what breaks

Think job `think-secrets-rotation-checklist`, 2026-12-12. Sources: the
dashboard Secrets page (`/secrets`, write-only by design), `jarvis-secrets
list` + file mtimes (names and sizes only, no values read), the consumer
grep across repo/compose/specs, `specs/agent-run.md` (rotation incident),
`notes/ideas/lan-security-audit.md` (static-credential gaps).

## What is in the store today (`~/.local/share/jarvis/secrets/`)

The Secrets page shows name/bytes/updated-time and nothing else — by design.
That "updated" column is the only rotation clock the store has, so the
checklist is really: know what each name feeds, and keep the clock honest.

| Secret | Last updated | Who consumes it | Rotation impact if you miss a step |
|---|---|---|---|
| `Claude-API-Key-9152027` | 2026-11-30 | `ANTHROPIC_API_KEY` in `agent.env` → paid drivers (review sonnet/opus, worker) | **The known incident**: 2026-11-14 the store got a new key but `agent.env` kept the old one; every paid-driver round died 401 on its first API call. Rotate = store + `agent.env` + `agent-run-restart` + worker recreate, then verify old=401 / new=200 (specs/agent-run.md:190-199). |
| `Brave-API-key` | 2026-12-09 | hermes (`internal/hermes/brave.go`), worker container (`BRAVE_API_KEY`, picked up on next container recreate — specs/worker.md:69) | Worker keeps old key until recreated. |
| `ha-token` | 2026-12-12 | HA MCP/REST via `jarvis-ha`; **duplicated** at `/home/nathan/HAtoken.txt` (sudo) | Two copies → rotating one leaves the other stale. Pick one source of truth (recommend the store; update the doc that says `sudo cat HAtoken.txt`). |
| `influx-rw`, `odo-influx-token` | 2026-12-12 | **No consumer found in the repo** (grep across go/py/sh/yaml/md: zero hits) | Unknown — likely an external box (Ondo?). Either document who reads them or remove them; an undocumented token is a liability, not a credential. |
| `loopd-token` | 2026-11-28 | Bearer for loopd runtime API; bind-mounted ro into loopd/chat/voice/task-runner/resourced (`/run/secrets/...`) | **Bind-mount gotcha**: the store writes atomically (tmp + rename, store.go:139-146), so a bind-mounted file keeps the *old inode*. After rotating, every container holding that mount must be recreated (`docker compose up -d --force-recreate`), not just restarted. |
| `plane-sonnet-bot`, `plane-opus-bot`, `plane-fable-bot`, `plane-haiku-bot`, `plane-jarvis-big-brain` | 2026-11-19 | Per-model Plane identities for review comments (`internal/reviewplane/keys.go`) | Rotate on the Plane side first (admin generates new key), then `jarvis-secrets rm` + `add` under the same name. A missing key degrades gracefully (`HasKey` → false), a stale one posts comments as the wrong/dead identity. |

## Credentials that live OUTSIDE the store (the Secrets page can't remind you about these)

From the LAN audit and `~/.config/jarvis/` (names only):

- `agent.env` (600): `PLANE_API_KEY`, `PLANE_BOT_EMAIL/PASSWORD`,
  `PLANE_ADMIN_API_KEY`, `ANTHROPIC_API_KEY`, `BRAVE_API_KEY` — the shared
  Plane credentials, distinct from the five per-model bot keys.
- `discord.env` (600): `DISCORD_BOT_TOKEN` — rotate in the Discord dev
  portal, then restart the chat container.
- `jellyfin.env` (600): admin user/pass + token.
- `ha.env`: `HA_MQTT_USER/PASS` (RabbitMQ MQTT creds for HA).
- `local.env` — **mode 644** (audit finding): `DASHBOARD_USER/PASS`,
  `VOICE_USER/PASS`. chmod 600 now.
- `/var/lib/jarvis/engine/strata-api-key` (nathan-owned, 600): Strata
  brain bearer key.
- Never-rotated defaults (audit): Grafana `admin/admin`, RabbitMQ
  `jarvis/jarvis-local` hardcoded in a **public** repo's compose. These
  aren't "rotation" candidates, they're set-a-real-password candidates.

## Recommended cadence

- **Cloud API keys** (Anthropic, Brave): every ~90 days or immediately on
  any suspicion of leak. Anthropic keys support a rollover window — use it.
- **Plane bot keys + shared Plane creds**: every ~6 months, or whenever a
  model/driver lineup changes. No expiry on Plane's side, so the calendar
  is the only clock.
- **HA token**: check whether the HA long-lived token has an expiry set;
  if not, set one (~180 days) so it self-enforces, and keep the single
  copy in the store.
- **loopd-token**: every ~6 months or on any container-recreation batch
  (compose edits are frequent enough that it drifts anyway).
- **Discord / Jellyfin / strata-api-key**: on leak or service change only.
- **Review the Secrets page monthly**: the "updated" column is the whole
  audit. Anything > 180 days old gets a rotate-or-explain decision.

## Options / next steps

1. **Adopt this checklist** and do the monthly Secrets-page sweep from it
   (zero build work — the page already shows what's stale).
2. **Fix the static gaps first** (from the LAN audit, still open):
   `chmod 600 local.env`, real Grafana password, real RabbitMQ password,
   dashboard basicAuth on. Rotating well-managed secrets is pointless
   while defaults sit open.
3. **Resolve the two influx secrets**: find their consumer (ask Nathan /
   check the Ondo box) or remove them from the store.
4. **De-duplicate the HA token** (`HAtoken.txt` vs store) and update the
   CLAUDE.md pointer so the agent stops reading the sudo copy.
5. *(Only if rotations become routine)* a `jarvis-secrets rotate <name>`
   helper that prints the consumer map above and runs the propagation
   steps (env update, container recreate, live 401/200 check). Not worth
   building until there's a rotation habit to automate.

## Recommendation

Do 1 + 2 now (a habit plus the open audit fixes), 3 + 4 as small cleanups
in the next idle round, and skip 5 until Nathan actually rotates something
more often than twice a year. The single most valuable artifact is the
consumer map table above — the 2026-11-14 401 incident happened precisely
because rotating one copy of a secret without its consumers was invisible.