# nightly-schedule-review — the "nightly" schedule is mostly phantom: 2 dead plans, 3 live timers, and no backup actually runs

Inventory of everything scheduled (or planned) on a nightly cycle, checked live 2026-11-23
(job store `~/.local/share/jarvis/`, redis, systemd timers, RabbitMQ queues, 133 kanban tasks).

## What exists

| # | Item | Mechanism | Purpose | Last produced value | Verdict |
|---|------|-----------|---------|---------------------|---------|
| 1 | **NoBrakes nightly gate** | `nobrakes.AutoEnqueue` in the agent-run loop; master switch `nobrakes:auto_mode` in redis | Auto-enqueue parked nightly-tagged jobs when the owner flips auto mode on | **Never.** Audit log `~/.local/share/jarvis/nobrakes/audit.jsonl` is empty; `auto_mode` = `off` since the build (nobrakes-1..5, PR #145, done 11-04) | **Keep (dormant).** Zero cost while off. It is the safety layer for autonomous running, not stale work |
| 2 | **j1-7 nightly `pg_dump`** (+ the 59-job j1/d0/e1/e2/d*/r1/q1 chain) | Parked agent jobs | Nightly dump of the jobs PostgreSQL DB | **Never** — PostgreSQL was never installed. The chain died at `j1 → j0-2:missing` (job never created) and nothing superseded the store: it is still JSONL/file-backed by design | **Cut.** Skip the whole chain (parked-triage 2026-11-23 already recommends it). No DB ⇒ no pg_dump. The *intent* — backing up job data — is a real gap, see #6 |
| 3 | **Kanban nightly-tagged jobs** | NoBrakes 4/6: a kanban task's `nightly` tag makes linked parked jobs auto-eligible | Owner opt-in per board task | **Never** — 0 of 133 kanban tasks carry the tag, including the NoBrakes epic's own tasks; 0 agent jobs have the `nightly` tag either | **Phantom category.** Nothing to re-time; the opt-in was built but never exercised. The parked pile contains no nightly jobs at all |
| 4 | **Reel v1 −16 "SQLite backup (nightly dump or litestream)"** | Parked, dep-blocked behind the in-flight `phase-reel` series (−4 = PR #287) | Nightly backup of Reel's SQLite | Not built | **Watch.** A genuine nightly item will appear when −16 ships. Make sure it lands as a real timer/subscriber, not a doc sentence |
| 5 | **audit-weekly** | `sched-tick` fires `sched.weekly` at Monday 00:00 → `sched-audit` enqueues a brain round (idempotent per week) | Audit every note/file the brain relies on | **2026-11-23 08:00, done today** (reports in `notes/audits/`; last week's caught real artifacts) | **Keep.** Fresh, working, the only cadence queue with a consumer |
| 6 | **jarvis-think-digest / -topup** | Host systemd timers: daily 08:00 / every 15 min | Surface think notes to Nathan / top up the think queue when idle | Today 08:00 / continuously (this job runs because of them) | **Keep** |
| 7 | **OS timers** (dpkg-db-backup 00:00, apt-daily, logrotate, fstrim, sysstat, e2scrub) | systemd | Stock Ubuntu hygiene | Daily | **Keep** (stock) |

Not nightly but in scope of "recurring": `sched.hourly` has **0 consumers** and no TTL on the
queue — ticks buffer (17 today, ~24/day, ~2 KB/day; already flagged in kafka-gate-readout).
`sched.daily`/`sched.monthly` also fire with no subscribers (1 msg buffered). Bounded in cost,
unbounded in principle — a janitor or a consumer will fix it.

## The real finding

**The machine has no backup.** The only backup ever planned for agent data was j1-7's pg_dump —
dead chain, never ran. `~/.local/share/jarvis/` (job store: 693 job dirs, kanban board, memory
vector DB, secrets dir, plane-bridge state) is single-copy; there is no backup script, no
`~/backups`, and `/mnt/jarvis` is empty. A disk failure loses all job history, the kanban board
and the memory graph. "Stale nightly work" was actually the *only* nightly work that was supposed
to exist — it just never shipped.

## Options / next steps

1. **Skip the j1 chain (59 parked jobs)** — one `jarvis-jobs skip` per id (or a small queue-hygiene
   job). Frees the parked pile and removes the phantom "nightly pg_dump" from the inventory.
2. **Add a real nightly backup as a `sched.daily` subscriber** — the pattern already exists
   (`cmd/sched-audit` is ~150 lines: consume `sched.daily`, enqueue one idempotent agent job per
   day). Job: `tar` of `~/.local/share/jarvis/` (or at least jobs/ + kanban/ + memory/ + secrets/)
   to `/mnt/jarvis/backups/` keeping 14, with a restore check. ~1 h of work, replaces j1-7's intent
   at 1/50th the scope (no PostgreSQL).
3. **Leave NoBrakes off and untagged** — turning `auto_mode` on today would do nothing (no eligible
   jobs) and the safety layer only makes sense once there *are* nightly-tagged jobs (option 2's
   backup job is a natural first tag… or leave it manual — backup does not need autonomy).
4. **Add a TTL (or a daily janitor) on `sched.hourly/daily/monthly`** so orphan ticks don't buffer
   forever; ~10-line definitions.json change.
5. **RENDER "rent the GPU at night"** (parked chat job, 17 d) is the only *planned* nightly income
   item; still Nathan's call per parked-triage — no schedule exists yet, nothing to re-time.

## Recommendation

Cut #2 (skip the dead j1 chain), build #1's backup as option 2 (the one nightly job with a real
reason to run), keep #5/#6/#7 as-is, and keep NoBrakes dormant — it is a switch, not a schedule,
and it has zero eligible jobs. If Nathan wants autonomous nightly work later, tag real jobs then;
do not enable the gate for an empty queue.
