# agent-env-inventory — 12 vars, none broken in the file; the drift is in the pointers at it

Complements `secrets-inventory.md` (11-25, which inventoried the secrets store).
Subject: `~/.config/jarvis/agent.env` (0600, 806 B, 12 vars, rewritten
2026-11-30 15:06 when the no-cloud flag was removed and `ANTHROPIC_API_KEY`
was re-added). Names and status only — no values. There is **no engine-URL
var**: the only URL var is `PLANE_URL`; the llama.cpp endpoints (11434/11435)
live in scripts and docs, not in this file.

## The 12 vars and who reads them (probed 2026-12-02)

| Var | Live consumer | Status |
|---|---|---|
| `PATH` | `agent-run` unit + all units below (bootstrap template value) | live |
| `BASH_MAX_TIMEOUT_MS` | Claude Code's own Bash-tool cap (bootstrap sets it so `jarvis-discord ask` can block hours); no in-repo reader | live, invisible to repo greps |
| `AGENT_STAGE1_MODEL` | `scripts/agent-run` bootstrap stage-1 GPU-escalation path only (default haiku) | **dead in steady state** — bootstrap ran 11-09, never re-entered |
| `AGENT_STAGE2_MODEL` | `scripts/agent-run` driver dispatch + `agentjob/run.go ModelFor("sonnet")` — names the sonnet-driver model | live |
| `PLANE_URL` | `plane-bridge`, `task-runner`, `internal/plane`, migrate tools | live |
| `PLANE_API_KEY` | `internal/plane` v1-API path; `plane-bridge` refuses to start if empty | **valid today (200)** — 11-25's 401/429 was a storm, not a dead token |
| `PLANE_BOT_EMAIL` / `PLANE_BOT_PASSWORD` | session sign-in: `plane-bridge`, `task-runner`, `internal/plane` | live (sign-in 200 today) |
| `PLANE_ADMIN_API_KEY` / `PLANE_ADMIN_EMAIL` | only `internal/bridge` live tests + `plane-setup.sh` (creates them) | dormant — 200, no production consumer |
| `PLANE_PROJECTS` | `plane-bridge` watch list; `plane-epic create` appends | live — 19/19 identifiers resolve (bridge log matches exactly) |
| `ANTHROPIC_API_KEY` | `agent-run` (sonnet/opus drivers), `agentjob/run.go`, `jarvis-chat` + `switchboard` (`internal/config`), `worker` (planworker cloud), `review-*` containers; `agent-local:58` unsets it for local rounds | live — **hash-synced with secret `Claude-API-Key-9152027`** |

Distribution: systemd `EnvironmentFile` — live units: `agent-run`, `plane-bridge`,
`task-runner`; stale units: `jarvis-chat`, `jarvis-dashboard`, `jarvis-ha`,
`wake-queue` (those workloads run as compose containers now). Compose `env_file`
— 11 services (chat, dashboard, ha, worker, switchboard, voice, wake-queue,
review-sonnet/opus/fable/sweep); only worker, switchboard, chat and review-*
actually read a var (the Anthropic key); the rest share the file for PATH.

## What the 11-30 no-cloud removal left stale

Nothing in the file itself — the key is present and matches the secret, the
watch list matches Plane (19 watched of 91 bot-visible projects; the other 72
are AAB-legacy/JARVI/~66 random-id test projects — board hygiene, not env
drift). What went stale is the **pointers at the file**:

1. **`specs/agent-run.md:58-59,114`** — the key-rotation runbook says
   `jarvis-secrets get claude-api-key`. That name no longer exists: the secret
   was renamed `Claude-API-Key-9152027` (store now holds 7 entries: that key,
   `loopd-token`, five `plane-*-bot` keys). A rotation round following the spec
   would `get` a ghost name and stall.
2. **`notes/ideas/secrets-inventory.md` (11-25)** — lists `claude-api-key`
   (106 B) and 6 secrets; both the name and the count are now stale.
3. **`bootstrap.sh:276`** writes `AGENT_OPUS_MODEL` into a fresh agent.env; the
   live hand-rewritten file lacks it. `agentjob/run.go:154` reads it with an
   "opus" fallback, so behaviour is identical — template drift only.
4. **`AGENT_STAGE1_MODEL`** — consumer is the one-shot bootstrap escalation
   path; never re-entered since 11-09.

## Options

1. **One-line spec fix** (next time agent-run is touched): rename
   `claude-api-key` → `Claude-API-Key-9152027` in `specs/agent-run.md`;
   refresh the secrets-inventory note (7 entries, renamed key, `loopd-token`).
2. **Codify the drift check.** Every check above was a one-liner; make it
   `scripts/agent-env-drift` (names + status codes + hash-match only, never
   values): list vars → grep repo consumers → hash-compare ANTHROPIC_API_KEY
   vs the secret → probe the two Plane keys' status codes → diff
   PLANE_PROJECTS against the session project list. Run it from the 08:00
   think digest; a failing check becomes a note, not a mystery 401.
3. **Prune or document the dormant vars.** Recommend document-don't-prune:
   removing vars from a file sourced by 7 units + 11 containers costs restarts
   for zero gain; the consumer map (option 2) is what keeps them honest.
4. **Board hygiene (separate from env):** 72 of 91 bot-visible Plane projects
   unwatched. Not env drift, but it is why a project created outside
   `plane-epic` (raw API) would silently never be bridged.

## Recommendation

Option 2 is the durable answer to "keep env drift visible": a names-only drift
probe in the daily digest, with option 1 as the immediate one-line repair. No
var in the file needs changing today.

Observed in passing: `plane-bridge` threw repeated `watchConn` crash dumps
(`plane.go:1067`) and restarted several times 12-01 00:29–02:09; systemd
recovered each time. Not env-related, but worth a look if it continues.
