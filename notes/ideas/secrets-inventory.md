# secrets-inventory — 6 secrets, none stale in the store; the broken key is in agent.env

Inventory of `~/.local/share/jarvis/secrets` (0700 dir, 0600 files, one per
secret; write-only via the dashboard `/secrets` — add/remove/list-by-name,
no endpoint returns a value; the only read path is the local
`jarvis-secrets get`). Names and consumers only; no values.

## What the store holds (6 secrets)

| Name | Size | Updated | Live consumer? |
|---|---|---|---|
| `claude-api-key` | 106 B | 2026-11-22 17:49 | **Yes** — Anthropic key for the paid drivers |
| `plane-sonnet-bot` | 42 B | 2026-11-19 17:21 | No (dormant, valid) |
| `plane-opus-bot` | 42 B | 2026-11-19 17:21 | No (dormant, valid) |
| `plane-fable-bot` | 42 B | 2026-11-19 17:21 | No (dormant, valid) |
| `plane-haiku-bot` | 42 B | 2026-11-19 17:21 | No (dormant, valid; most orphaned) |
| `plane-jarvis-big-brain` | 42 B | 2026-11-19 17:21 | No (dormant, valid) |

**`claude-api-key`** feeds `ANTHROPIC_API_KEY` in `~/.config/jarvis/agent.env`
(updated 11-24, in sync with the 11-22 rotation). Consumers of that env var:
- `agent-run` systemd unit — sonnet/opus paid drivers run the `claude` binary
  (`specs/agent-run.md` Configuration).
- compose services with `env_file: agent.env` that actually use it:
  `review-sonnet`, `review-opus`, `review-fable` (claude CLI, CPU-only by
  design) and `worker` (planworker cloud engine, `internal/planworker/cloud.go`).
  The other ~10 env_file consumers share the file but don't read the var.

**The five `plane-*-bot` keys** have exactly one code consumer:
`internal/reviewplane` (`keyNames` map in `keys.go`, `PostComment`). That
package is built and tested (plan Job 11a, `docs/pr-review-build-plan.md`)
but has **no production caller** — every live Plane-comment path
(`jarvis-board`, `internal/boardnote`, `plane-bridge`, `jarvis-mq --board`
mirroring) authenticates with the shared `PLANE_API_KEY`, and `--model` only
sets the comment *text prefix*. So all five are dormant. `plane-haiku-bot`
is the most orphaned: the plan explicitly says Haiku "has a key and no
review queue in this plan".

**Liveness (probed 2026-11-25, `GET /api/v1/users/me/` per key, status only):**
all five store keys → **200, valid**. None are stale or dead. Contrast: the
shared `PLANE_API_KEY` in `agent.env` → 429/401 (memory: broken since the
11-25 board-hygiene readout; `PLANE_ADMIN_API_KEY` → 200; session API with
bot email/pw works). The five dormant keys are, as of today, the *only
working* v1 Plane identities on the box.

## Rotation order

Nothing in the store is stale, so there is no urgent rotation. If a rotation
round is ever run, order by blast radius:

1. **`claude-api-key`** — the only real-world credential (paid API, billing
   exposure). Procedure (documented in `specs/agent-run.md`, Failure modes):
   re-add under the same name → **sync `ANTHROPIC_API_KEY` in `agent.env`**
   → `agent-run-restart` + restart the compose services that `env_file` it.
   Skipping the env sync is the documented 2026-11-14 incident (paid-driver
   401s; fixed 11-24). Least urgent right now: rotated 11-22, verified 11-24.
2. **The five `plane-*-bot` keys** — self-hosted Plane bot users,
   comment-scoped, low blast radius. Re-add under the same names (names are
   fixed by the `keyNames` map — do not rename), then re-verify each with the
   `users/me` probe. Natural moment to do this: when `reviewplane` gets wired
   in (below), so the keys are verified live the first time they are used.

**The actually-stale credential is outside the store:** `PLANE_API_KEY` in
`agent.env` (401/429 since 11-25). Its "rotation" is a repair: `scripts/plane-setup.sh`
re-rotates the labeled `jarvis-bot` token on `jarvis-bot2`, or standardize
the live path on the session API (bot email/pw, which works).

## Options / next steps

1. **Wire `reviewplane.PostComment` into the reviewer flow** (plan §3.8 /
   Job 12+). This is what turns the five dormant keys into live consumers and
   gives each model its Plane identity (`created_by` = the bot, per the plan).
   Verify all five keys at wiring time.
2. **Fix the shared `PLANE_API_KEY`** — re-run `plane-setup.sh` (it rotates
   the labeled token) or move the shared path onto the session API. This is
   the one genuinely broken credential, and it is in `agent.env`, not the
   store.
3. **Note the exposure boundary:** 15+ compose services mount
   `~/.local/share/jarvis` read-write — including the three review containers
   that run the `claude` CLI with `--dangerously-skip-permissions`, which can
   therefore read every stored value. The write-only guarantee is at the
   dashboard-API level, not the mount level. Wiring `reviewplane` (option 1)
   *requires* the store mount in review containers, so this is accepted risk
   for now — but it is the reason the store must stay value-free of anything
   broader than what the agent itself may read.
4. **Add a one-paragraph rotation runbook** (names, env-var, restart steps)
   to the secrets docs — today it lives only as a failure-mode entry in
   `specs/agent-run.md`; the 11-14 incident shows the env-sync step is the
   one people skip.

## Recommendation

No rotation is due: the store is fresh (claude key synced 11-24) and the five
Plane keys probe valid. Do #2 (repair the shared key in `agent.env`) as the
one real fix; let #1 ride the normal plan sequencing since it is the only
thing that makes the dormant keys live; treat #3/#4 as hygiene for a future
small job.
