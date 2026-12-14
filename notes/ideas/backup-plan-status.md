# backup-plan-status — the only backup ever planned was for a database that was never built

Think job 2026-11-25. Builds on `backup-audit.md` (11-20), `nightly-schedule-review.md`
(11-23) and `dep-blocked-triage.md` (11-23). All sizes/mounts re-verified live today.

## What is actually covered today

| Data | Size | Backed up? |
|---|---|---|
| Repo (code, scripts, docs, systemd units) | 0.4G | ✅ GitHub — except uncommitted worktree changes |
| Agent state `~/.local/share/jarvis`: jobs/ (8G — 485 done job dirs, full transcripts), jobs.jsonl (48M), kanban (612K), plans, memory.db (254M), secrets (28K), inbox/listeners | **8.4G**, growing ~0.4G/day | ❌ single copy, **no mechanism of any kind** (verified today: no script in `scripts/`, no timer in `systemd/`, nothing in cron) |
| `notes/` | ~1M | ⚠️ `notes/agent/*` tracked in git; daily `notes/conversations/` live only in the worktree until a notes-only PR lands — a worktree wipe before that commit loses the day's notes |
| `~/.config/jarvis` (agent.env, tokens, plane-webhook-secret) | 104K | ❌ single copy (re-provisionable, but HA/Discord/Plane tokens) |
| memory.db | 254M | ❌ — but the **only large item that is derived**: rebuildable from jobs/ + repo docs via `--reindex`, so it is not unique data |
| Models (brain Q4 + two local .bak, iGPU, dory) | ~55G | ❌ on disk, re-downloadable — but the HF source URLs are not written down anywhere |
| Bench history `/var/lib/jarvis/bench` | 46G | ❌ single copy — unique accumulated, not cheaply rerunnable |
| Art `/var/lib/jarvis/art` | 53G | ❌ (reproducible, expensive) |
| Plane Postgres volume (111.1.2.222) | — | other machine, docker volume, almost certainly unbacked up — its own SPOF, out of scope here |
| HA config (111.1.2.200) | — | other machine; HA's built-in backup feature exists and is likely pointed nowhere — its own SPOF, out of scope here |

Targets: `/mnt/ssd1t` (local NVMe, different physical disk, **700G free**, mounted — usable now).
NAS: `/mnt/jarvis` mount point exists but is **empty** — the `Jarviss` share still does not
exist (asked on Discord 11-04, again in the 11-20 audit; same blocker as Reel). GitHub holds
the repo only.

## What is blocking the J1 series

The chain is parked 32 days, 59 jobs deep, and the root blocker is not a job that is slow —
it is a job that **does not exist**:

`j1-7 (pg_dump)` ← `j1-6` ← … ← `j1 (install PostgreSQL)` ← **`j0-2: missing`**

J0.2 ("agent job message fields") was ticked done in TASKS.md during the 10-21 migration,
but no job record was ever created (the store was empty until J0.12–13). A missing dep can
never auto-unblock — there is no record that can flip to done — so the chain parks forever
by design. `dep-blocked-triage` (11-23) already ruled the J1 Postgres chain **dead,
superseded work** (the file-backed store is by design; EVB/switchboard messaging replaced the
rest) and explicitly warns: do **not** stub `j0-2` as done, because that would release the
whole 59-job dead chain.

Consequence: `j1-7`'s nightly `pg_dump` — "the only backup ever planned for agent data"
(nightly-schedule-review) — is a backup of a **PostgreSQL that was never installed**.
Unblocking J1 is not a backup fix; the right moves are skip/archive the chain and build a
backup for the store that actually exists (files, not a database).

## Options (interim)

1. **Nightly rsync to `/mnt/ssd1t`** — ~30–60 min, zero human action. One script + systemd
   timer: rsync `~/.local/share/jarvis/` (8.4G — include memory.db, it is cheap and spares a
   reindex after restore), `~/.config/jarvis/`, repo `notes/`, and `/var/lib/jarvis/bench`
   (46G, unique) into `/mnt/ssd1t/jarvis-backup/`, keep 7 daily + 4 weekly (~15–60G steady
   state vs 700G free). One-shot first run covers today's exposure immediately. Protects
   against the system-disk SPOF; not against machine-level disaster. (The `sched.daily`
   subscriber pattern from nightly-schedule-review is an alternative vehicle — more moving
   parts, same effect.)
2. **NAS as the second destination** the moment `Jarviss` exists — same script, one extra
   rsync target. The only true off-box copy; blocked on the same single human action Reel is
   already waiting on. One ask unblocks both.
3. **Skip/archive the 59-job J1 chain** (`jarvis-jobs skip` per id, or one small
   queue-hygiene job) — removes the phantom "nightly pg_dump" from the inventory and the
   parked pile. Do not stub `j0-2`.
4. **Free complements**: (a) record the model sources (HF URLs + quant) in
   `notes/agent/system.md` so models are re-fetchable without a backup; (b) if NAS access
   keeps slipping, a private GitHub vault repo for the small *text* state (jobs.jsonl 48M,
   kanban, plans, config templates — secrets excluded or age-encrypted) is the cheapest
   off-box copy of the small stuff; it cannot carry the 8G transcripts.
5. **One-line audits of the other two boxes** (Plane Postgres volume on 111.222, HA backup
   target on 111.200) as separate follow-ups — each is its own machine with its own SPOF.

## Recommendation

Do **1 + 3 as one small job now**: rsync script + timer + a restore test, and the skip of the
dead chain — that eliminates the system-disk SPOF for the agent's entire memory with no human
action and removes the phantom pg_dump from the plan. Do **4a** for free. Keep **2** pending
on the existing NAS ask (re-ask once, bundled with the Reel request). Do **not** unblock J1 —
its deliverable is a backup of a database that will never exist.
