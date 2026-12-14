# ideas-landing-audit — 90+ notes, ~7 landed, 0 voted, and no lifecycle to tell the difference

Think job 2026-11-27. Question: of the ~94 accumulated idea notes (11-04 → 11-28,
including the 11-25 IDEAS.md batch whose Vote column is still empty), which
recommendations actually landed (code, automation, queued jobs, config), which
died unvoted, the top three worth queuing next, and what happens to a note once
its recommendation ships.

## What I found

**The corpus.** 94 files in `notes/ideas/`: ~85 idea notes (one per think job,
85 of 89 think jobs have a `done` line in `notes/agent/done.md`), 8 `refill-*`
backlog notes, and `IDEAS.md` — the 11-25 "vote board" with 16 ideas in a table
whose **Vote column is 100% empty**. So the one place a lifecycle was actually
designed (do / later / drop) was never used, and the other 79 notes were never
on a board at all.

**What actually landed (verified against git + PR state, not the notes):**

| Idea note | Recommendation | What shipped |
|---|---|---|
| queue-sequencing | unblock the deadlocked heads | dep-block sweep + named blocker (PR #280, merged) |
| round-context-budget / context | per-turn context guard | PR #282, merged |
| lan-security-audit | fix the broken walls | Grafana anonymous read-only Viewer (PR #284, merged) — partial; dashboard/metrics still open |
| reel-gap · reel-v1-scope | requeue -4, then -7→-8→-5 | Reel -4 scanner (PR #287) + -5 TMDB (PR #289), both merged |
| voice-latency-map | streaming + sentence TTS | PR #303 (open, in progress) |
| moe-scout | bench 35B-A3B, resume 128K suite | 12 point jobs + harness (PR #281, merged) — but `moe-128k-readout` says **0/12 ladder points actually landed** |
| power-economics | set JARVIS_POWER_RATE | env set, but to **0** → every `power_cost` is $0 (half-landed) |

That is **~7 of ~89** think notes whose recommendation turned into real work.
Everything else produced a note and then stopped.

**What died unvoted.** Effectively all ~82 that didn't land. The mechanism is
the quiet one: `scripts/think_digest.py` re-surfaces a note **only while its
mtime is newer than the last digest marker** (24 h). A note is not dropped
because Nathan rejected it — it stops being shown because it aged out of the
mtime window, and the Vote column that was meant to record a decision was never
filled. "Died unvoted" is really "stopped being surfaced."

**No lifecycle exists.** A note is append-only in `notes/ideas/` forever. There
is no `Status:`, no `Landed: PR #n`, no archive, no cross-reference from a note
to the work that closed it. The visible cost: the **photo/window-controller
brick was re-derived four times** — `photo-pipeline-readout`,
`restart-history-audit`, `capability-worker-audit`, and
`capability-usage-readout` each independently re-diagnosed the same 11-22
rabbitmq-wipe fault (window controller blind since 11-13, 5/6 cap queues
undeclared, 11,695 ticks 404'ing). None linked the others; all are still "open."

## Top three worth queuing next

Ranked by leverage (load-bearing + small + unblocking, one with a deadline):

1. **Re-animate the photo / window-controller + cap-queue layer.** The 11-22
   rabbitmq wipe left the resourced window controller bricked and 5 of 6 cap
   queues undeclared; photo work, GPU capabilities, and the bench have all been
   gated/dead since. **Time-boxed by the ~11-30 Kafka cutover** — the 11-27
   notes say the cutover will break the photo layer *on purpose* unless the
   queues are durable first. This is the single biggest unblocker and it has a
   clock on it. (Fix = re-declare queues + SDK re-declare so the next
   wipe/cutover can't repeat it.)
2. **Backup: rsync + timer + restore test, and skip the dead j1 chain.** The
   agent's entire memory (jobs, notes, transcripts) is a single copy on the
   system disk with **no** backup mechanism — no script, no timer, no
   `/mnt/ssd1t/jarvis-backup` (verified absent). The dead `j1-7` nightly
   `pg_dump` chain is still parked. This is the only true data-loss SPOF and
   the fix is cheap and local (rsync to `/mnt/ssd1t`, a timer, one restore
   test). Sources: `backup-audit`, `backup-plan-status`, `nightly-schedule-review`.
3. **One consolidated watchdog PR: coverage options 1–4 + logwatch noise fix +
   alerting rules.** The "net" that gates a full unattended night. Single
   script, fits the existing shape (one check fn + one escalate key each). The
   queue path is clogged (`r1-3` is parked dep-blocked), so it needs a fresh
   consolidated job, not the stalled chain. Sources: `watchdog-in-production`,
   `watchdog-coverage-audit`, `alerting-design`, `nobrakes-night-prep`.

## Options / next steps (the lifecycle question)

What should happen to a note once its recommendation ships — options, cheapest
first:

1. **One header line per note** — `Status: idea|queued|landed|dropped` and, on
   landing, `Landed: PR #n`. Zero new machinery; the digest and any future
   audit can grep it. (My pick.)
2. **Digest cross-check** — extend `think_digest.py` to diff each note's title
   against `notes/agent/done.md` and auto-append `Landed:` where a match exists,
   so the record stays true without anyone remembering.
3. **Move-on-land** — on ship, `mv` the note to `notes/ideas/landed/` (keeps
   `notes/ideas/` = "still open" and makes the directory self-describing).
   Higher friction; conflicts with the append-only notes rule, so only if the
   header line is not enough.
4. **Fold the 79 pre-board notes into IDEAS.md** as the 11-25 batch was, so the
   Vote column finally has something to vote on — otherwise the board stays a
   16-row artifact and the rest stay invisible.

## Recommendation

Queue **#1 (photo/window + cap queues) now** — it is load-bearing, it unblocks
three dead surfaces, and the 11-30 Kafka cutover is a hard deadline. Queue **#2
(backup)** as the second small job — it is the only "disk dies = everything
gone" risk and it is cheap. Hold **#3 (watchdog)** until #1/#2 clear, since the
night-gate is the thing it protects.

On the lifecycle: adopt **option 1** (a one-line `Status:`/`Landed:` header) and
back it with **option 2** (the digest auto-fills `Landed:` from `done.md`). It
is the difference between "90+ notes, nobody knows which shipped" and a
directory that answers its own status question — and it stops the next think
job from re-deriving a fault that four notes already found.
