# Improvement proposal pile — triage, 2026-12-14

The improve loop's proposal pile (`~/.local/share/jarvis/improve/proposals`)
held **60 `proposed` + 1 `rejected`** files when this triage ran: the oldest
from 2026-12-12, none approved, and nothing in the system nudges anyone
about them (the top-up timer only keeps improve *jobs* ready; the
`/improvements` page is the only surface). This document classifies every
proposed file so the pile can be cleared in one pass.

**Method.** Each proposal's title/area was matched against (a) what is on
`origin/main` at `2cd2b7f`, (b) the open PR list (improve branches are named
`jarvis/improve-<slug>`, which maps to the job that posted the proposal),
and (c) live checks where the claim was cheap to verify (container env,
script code, `go test ./specs/`). Evidence is inline. Items marked
*verify* were not re-checked this round — the report is fresh but the
underlying state may have moved.

## 1. Already shipped — reject (or leave; they will never be re-built)

| Proposal | Claim | Evidence it is done |
|---|---|---|
| `imp-20261212-04d34e` | improve_topup.py never reads the live backlog | `scripts/improve_topup.py` `backlog_entries()` iterates repo backlog **and** `LIVE_BACKLOG` |
| `imp-20261212-297e7f` | docs/improve-loop.md says the approval page is "scheduled, not yet built" | `specs/improve-loop.md` now says "Dashboard (phase 2, live)" |
| `imp-20261212-50f30f` | loopd exited; voice on a stale brain URL | loopd Up 17 h, voice Up 16 h (2026-12-14 snapshot). The leftover env cleanup is tracked separately as `imp-20261214-5d7cab` |

## 2. Duplicates inside the pile — keep one, reject the rest

- **specs-red quartet**: `imp-20261214-187d3c`, `-2ee48c`, `-57e8d5`,
  `-848208` all describe `TestFactsDriftLiterals` red on main. It is still
  red as of this triage (60 failure lines at `2cd2b7f`), and **open PR #484**
  ("facts-drift allowlist complete") covers the fix. Keep `-57e8d5` (the one
  with the exact count) as the tracking proposal until #484 merges; reject
  the other three as duplicates.
- **github-bridge pair**: `imp-20261214-62b510` and `-fe29e2` are the same
  fix (register the webhook on GitHub). Keep one. Not verifiable with the
  app token (`gh api .../hooks` → 403), so treat the report as live.
- **failed-jobs pair**: `imp-20261214-015cd5` and `-5b5a0f` are the same
  root problem (failed jobs record only `exit status 1`; the failing
  command's tail is not stored). Keep `-5b5a0f` (it has the 61/103 count);
  open PR #486 builds the *page* but not the root fix.

## 3. Superseded by an open PR — wait for the PR, then reject

| Proposal | Covered by |
|---|---|
| `imp-20261212-cf0541` (bench :8121 has no UI) | #480 — `/benchmarks` lists real bench-worker runs |
| `imp-20261214-3253a8` (OSS redaction checklist) | #483 — the OSS plan |

## 4. Partially in flight — a PR exists, the remainder is still live

| Proposal | In flight | Remainder after it merges |
|---|---|---|
| `imp-20261214-fc6cdd`, `-a5b46e` (cloud drivers out of quota) | #489 (name quota failures on /errors), #467 (spend safeguards) | the dispatch routing/fallback itself |
| `imp-20261214-11d423` (dep-blocked cascades) | #470 (queue plan names blocked cascades) | the requeue/replan procedure for the parked roots |
| `imp-20261214-30e8dd` (waiting-job nudge + expiry) | #473 (age marker + stale flag) | the nudge/expiry behaviour itself |
| `imp-20261214-a4c6e7` (spawn_task children get no title) | #477 (show the id when title is blank) | the root fix in spawn_task |
| `imp-20261214-68d4ca` (compose image freshness) | #490 (read-only audit) | the alert on stale images |
| `imp-20261214-079b9f`, `-b99bed` (dashboard auth) | #446 (mu-9) **merged** — login exists | gating the member mutations, kanban ownership, the enablement runbook |
| `imp-20261214-744218` (swap-state honesty) | #485 (voice-call engines shown honestly) | the art-load error check + probe grace |
| `imp-20261214-ce7bde` (Prometheus alerts + Grafana) | #478 (Grafana nav link only) | the alert rules and the dashboard itself |

## 5. Still live — no PR found; grouped for a one-pass decision

**Queue & dispatch health** (the biggest cluster; several were reported with
counts that match the 2026-12-14 snapshot: 103 failed, 109 parked):

- `imp-20261214-5b5a0f` — failed jobs undiagnosable: store the failing
  command's tail in `state.json` (see §2 for the pair).
- `imp-20261214-ca16d0` — `jarvis-jobs skip` records no reason and wipes
  job state (107 of 129 skipped).
- `imp-20261214-4f86c5` — empty review requests get enqueued; validate
  subject/branch at spawn.
- `imp-20261214-dd893b` — planworker `deliver` drops task tags.
- `imp-20261214-fcd1db` — job-store writes need unique tmp names + an
  inter-process lock rule.
- `imp-20261214-183d51` — sched-tick cadence ticks pile up unconsumed
  (ticks still fire hourly — verified in container logs; the pile itself
  not re-counted).
- `imp-20261214-51275b` — sched-audit weekly reports lost in per-job
  worktrees.
- `imp-20261214-d93a9d` — verify-job lifecycle: lane-wide stop-signal kills
  unrelated jobs; no merged→verify handoff.
- `imp-20261214-ece36c` — unusable-replies guard misattributes infra
  failures to the model.
- `imp-20261214-eb7cc3` — bound loopd's plane-run re-dispatch loop.
- `imp-20261214-adb1d2` — cloud-driver routing: spec driver and the driver
  a round ran on disagree in 80 of 1382 jobs.
- `imp-20261214-2da65d` — parallel lanes verified live but not enabled: no
  lanes env in the agent-run unit or `agent.env` (verified); the code and
  `docs/agent-lanes.md` exist. A config flip + restart, not new code.
- `imp-20261214-36b94d` — task-runner should settle the Plane card when a
  run fails mid-way.
- `imp-20261214-8dbd8f` — plane-bridge Ready sub-items use the cloud
  default without a VRAM check.
- `imp-20261214-0bce41` — deploy-apply: a spec-schema change bricks every
  unattended deploy and fails silently. (#429 merged fixed a *different*
  deploy-apply break — verify this one's mode still stands.)

**Security / engine keys:**

- `imp-20261214-a0bf0b` — engine-lan (:11440) has no client auth by design
  and no host firewall.
- `imp-20261214-d1df6a` — the brain key is baked at start in 7 services;
  rotation needs 7 restarts.

**Voice:**

- `imp-20261214-5d7cab` — voice container still carries a dead
  `ENGINE_URL=localhost:11434` (verified in the live container env; unused,
  but it misleads every reader).
- `imp-20261212-bca0e7` — per-turn stage-timing logs still missing (no
  hits in the voice code this round).
- `imp-20261214-49f7f6` — livekit-agent registers with an empty
  `agent_name` (no hits in `scripts/livekit_agent.py`).
- `imp-20261214-78b1e8` — the LiveKit LLM route bypasses loopd: a call
  neither preempts a running job nor waits for one.
- `imp-20261214-a385ba` — live-verify the moshi voice engine in a real
  voice window (needs a window, not code).

**Docs / specs gate:**

- `imp-20261212-151cdf` — `docs/dashboard.md` still describes the dashboard
  as a systemd unit; it is a compose container now (verified: the doc's
  first lines still say systemd).
- `imp-20261214-9e19b3` — specs `restart_on:` sweep + a compose-mount drift
  gate.
- `imp-20261213-7a132e` — engine-lan hardcodes the vision 400
  (`cmd/engine-lan/main.go:385,415`, verified) while the engine reportedly
  serves images. *Verify* what the brain reports now — PR #457 documented a
  live vision check, but the standing facts still say vision off.

**Storage / ops:**

- `imp-20261214-1ec121` — **no backup of `~/.local/share/jarvis`** (19 GB
  of job state, the vector graph, kanban). The single biggest ops gap in
  the pile.
- `imp-20261214-73ee71` — RabbitMQ broker queue leak: 642 queues, no TTL.
- `imp-20261214-57d7e8` — the memory service cannot see the repo's
  conversation logs.
- `imp-20261214-71d0c8` — notes/ideas artifacts trap 12 worktrees from
  pruning.
- `imp-20261214-d947fa` — watchdog ENOSPC guard + a notify path that
  survives a full disk.
- `imp-20261214-5aea05` — Discord delivery log: a failed DM is invisible.
- `imp-20261214-5e0f10` — memory-db retention (reported as not urgent).

**UI (beyond the in-flight PRs):**

- `imp-20261214-e60e0a` — stale-PR nudge + automatic review request for
  the open PR pile (the pile is ~30 PRs deep as of this triage).

## 6. Needs an owner decision, not code

- `imp-20261214-b0b6c5` — Kafka shadow footprint: freeze or decommission
  (halted migration, nothing reads it).
- `imp-20261214-c2ead7` — brain-ctx audit: engine live at 256K while every
  round still runs guarded at 128K.
- `imp-20261214-bd67ff` — jarvis-ha: the HA side was never set up. *Likely
  resolved*: open PR #491 documents the headline sensors as verified live —
  confirm, then reject.
- `imp-20261212-e702a8` — art + bench deploy points stale, gallery raw UTC
  (not re-verified this round).
- `imp-20261212-b01b98` — think-digest re-sends stale note lists (the mtime
  pattern is still in `scripts/think_digest.py:57,86`) — but think is
  paused; revisit when it resumes.
- `imp-20261212-7aa5cb` — swap/bench timestamps carry UTC `Z` with no
  offset (`scripts/benchmark_swap.sh:22`, verified); the machine panel
  should localise them.

## What this round changed

The pile being unreadable is half a system problem (nothing nudges) and
half a page problem (proposals all looked the same age). This PR fixes the
page half: `/improvements` now carries a pile banner (pending count, oldest
wait, last decision — or "nothing decided yet"), a per-card age, and a
stale flag past 48 h. The system half — a nudge when the pile ages — is
posted as a proposal for approval (the designed path, not built here).