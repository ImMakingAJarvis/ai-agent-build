# github-org-hygiene — one-repo org, one fresh PR, 153 merged branches to prune, and an unmonitored token chain

Inventory of the ImMakingAJarvis org + the ghapp-token/app lifecycle, measured live 2026-11-26.
The local side (worktrees, local branches, cleanup policy) is covered by `worktree-hygiene.md`
(think job, same day) — this note is the remote/org view and the token chain, which that note
doesn't touch.

## What I found

**Repos.** The org holds exactly **one repo**: `ai-agent-build` (31.5 MB, default `main`, pushed
2026-11-26). Confirmed three ways: the app installation sees 1/1 repos, and the org's public
repo list (unauthenticated) returns the same single repo. So "the org holds every component
repo" is actually a single-repo monorepo (docker-compose services, `reel/` module and all).
Nothing is 30+ days stale — there is nothing to archive. No new component repos have ever been
carved out, despite the CLAUDE.md expectation.

**Open PRs.** Exactly **one**: #303 `phase-voice-stream` (opened 2026-11-26 20:05 UTC, hours
old, healthy). **Zero open PRs older than a week.** In the last 100 PRs (all merged 11-12→11-26)
exactly one was closed *unmerged*: #272 `cursor/plane-assignee-planning-7e4a` (11-20). Merges
land as merge commits (not squash), which matters below.

**Remote branches (164 total, 163 besides main):**
- **153 are fully merged into main → pure delete candidates.** Growth ≈ 150 branches in the
  ~5 weeks since the app install (10-21): every job branch is pushed and never deleted after
  merge, and the notes-only-branch flow (`notes-2026-11-*`) adds a second branch per job.
- **10 are not merged**, and only 2 of those are alive:
  - `phase-voice-stream` — PR #303 open (keep).
  - `epics/ELR-1` — 45 ahead / 0 behind: the live ELR epic integration branch (keep).
  - **8 stale branches with no PR ever opened for their head** (search API, closed+open):
    `docs-elr-task-cards` (PR #302 *was* merged 11-25, but 3 commits landed on the branch
    **after** the merge — the branch outlived its PR, likely post-merge note pushes),
    `epics/CTX-1` +3 (11-23), `epics/TST-4` +3 (11-08),
    `feat-dashboard-machine-panel-11-07` +1, `fix-brain-systemd-leftovers-11-07` +1,
    `notes-2026-11-12-prmerge` +1, `phase-pwa-mic-autostop` +2 (10-27),
    `phase-token-ledger` +1 (11-08) — the last one needs a 2-min check that the token-ledger
    work landed via another branch before deleting (the `jarvis-token-ledger` container is
    running, so it probably did).

**App + token lifecycle** (app `ThisAppIsMakingAJarvis`, id 5313087, created 10-14; org
installation 173893356, installed 10-21, last updated 11-06 = the workflows-permission grant):
- Grants: `contents:write, pull_requests:write, actions:write, workflows:write,
  agent_secrets:write, metadata:read`. Fine for everything the agent does.
- Chain: `~/.config/ghapp/key.pem` (app private key, 0600, **single copy, no backup**) +
  `env` (GHAPP_ID/GHAPP_ORG) → `ghapp-token` mints a JWT with **exp = now+540s** →
  installation token cached in `token.cache`, re-minted at T-5 min → effective rotation
  every ~4 min. CLAUDE.md's "the token expires hourly" is stale: nothing here lives an hour.
- Consumers: every `gh` call via `GH_TOKEN=$(ghapp-token)`, and **git push** via
  `credential.helper` (username=x-access-token, password=$(ghapp-token)).

**The 401 gotcha — all four flavors verified live this round:**
1. Bare `gh` (no GH_TOKEN) → `401 Bad credentials`: the bot-user token in
   `~/.config/gh/hosts.yml` is invalid; `gh auth status` fails. Every `gh` must carry
   `GH_TOKEN=$(ghapp-token)` — the usual "why is gh broken" answer.
2. `gh pr edit` → GraphQL Projects-classic error **even with a valid token**; the edit doesn't
   land. Workaround: REST `PATCH /repos/.../pulls/<n>`.
3. `/app` endpoints with an *installation* token → `401 A JSON web token could not be decoded`;
   app-level routes need a freshly minted app JWT (minted inline with the same key to inspect
   grants — the trick worth keeping in a doc).
4. The real blast radius: **key.pem / installation death is an unmonitored single point of
   failure**. `ghapp-token` fails loudly (set -e) but only *at use time* — a round dies
   mid-push or mid-PR-op with 401s, and nothing in `jarvis-stack-status` probes this chain.
   Loss of the one `key.pem` = loss of all org access (push, PR, CI secrets).

## Options

1. **One-shot remote sweep (small job):** delete the 153 merged remote branches + the 8 stale
   no-PR branches (after the token-ledger check); keep `main`, `phase-voice-stream`,
   `epics/ELR-1`. Best paired with the local sweep from `worktree-hygiene.md` as one job.
2. **Stop the growth at the source:** add "after merge (`gh-pr-wait` exit 2), delete the
   remote branch" to the round done-gate — a one-line CLAUDE.md convention, no code; the
   notes-only flow gets the same step. Kills ~2 branches/job of future growth.
3. **Token-chain hardening (the real risk):** (a) one probe line in `jarvis-stack-status`
   (`ghapp-token >/dev/null` + a cheap `rate_limit` call) so a dead key.pem surfaces at round
   start, not mid-round; (b) back up `key.pem` + `env` into the `jarvis-secrets` store
   (single file, 0600); (c) doc fix — correct the "hourly" claim and record the four 401
   flavors (a `specs/github-app.md` or an addendum to `docs/local-brain.md`).
4. *(cosmetic)* Remove or re-auth the dead bot-user entry in `~/.config/gh/hosts.yml` so bare
   `gh` stops 401-ing with a confusing error instead of failing fast.

## Recommendation

The org itself is healthy — one active repo, one fresh open PR, nothing stale. Do **1 + 2** as
one small job (sweep + the done-gate line; cheap, and the branch count is the only thing
actively growing), and **3** as a second small job: the key.pem SPOF is the only finding here
with a real blast radius (total loss of org access, currently detected only when it's already
breaking a round), and the probe + backup together cost an afternoon. Skip 4 unless someone
gets confused by it again.
