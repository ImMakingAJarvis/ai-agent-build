# think-loop-readout — the loop is healthy and self-sustaining; the unmeasured link is the digest

Think job 2026-12-02. Question: the thought loop has run since 11-18 — 94+
backlog entries consumed, ~10 refills, a daily digest — what is the
consumption rate, which notes did Nathan actually react to, why did
think-refill-20261129 and think-refill-20261202 pile up, and do
THINK_FLOOR / the 15-min cadence / the digest need tuning?

## What I found

**Scale and reliability (11-18 → 12-02).** The store holds 109 think jobs:
107 done (98 think + 11 refill), 1 running, 1 ready, **0 failed** — the
pause-on-failure guardrail never fired on a think job. `config/think-backlog.md`
holds 112 entries (append-only, working tree). Consumption is bursty, driven
entirely by whether the real queue drained:

| day | 11-20 | 11-23 | 11-24 | 11-25 | 11-26 | 11-27 | 11-28 | 11-29 | 12-02 |
|---|---|---|---|---|---|---|---|---|---|
| think done | 20 | 28 | 2 | 15 | 2 | 17 | 7 | 0 | 4+ |

Idle nights burn 15–28 entries; work days 0–2. The 12-02 evening burst ran 6
jobs in ~50 min (19:06–19:57 UTC). Steady state: **the backlog dries roughly
every 2–3 idle nights**, because each refill produces ~9 entries while an idle
night consumes up to ~28. Refills are the norm, not an exception — 11 in 13
days, all successful, ~9 entries each.

**The "refill pile-up" was the floor working correctly.** `think_topup.py`
queues a refill only when `added < want and not entries` — the backlog file is
*completely* empty. Timeline (top-up journal, job-store `created_at`):
11-28 00:23Z refill-1128 appends 9 → by 01:59Z all 9 are enqueued (the last
two: handoff, listener) → backlog empty. The real queue (ELR work) stayed
busy ~4 days, so those two ready jobs never ran. Floor=2, want=1, no entries →
**refill-1129 queued 11-29 00:01Z**. Floor now 3 → pinned: every tick
11-29→12-02 logged "3 think job(s) active (floor 3); nothing to do", which is
*why there is no refill-20261130/1201* (no duplicate, as designed). 12-02
evening: queue drains → loop eats handoff (19:06), listener (19:15) → tick
19:09 tops up with **refill-1202** (backlog still empty) → loop eats
refill-1129 (19:24), refill-1202 (19:32), then fresh backlog. So the "pile-up"
= one stale pending refill + one fresh one, both ready at once. The floor was
never low — it counted *presence* (ready counts as active), not *progress*.
Cost of the whole dry-up: two brainstorm rounds (~16 min local inference) per
dry cycle. **Not a bug; nothing to fix in the floor or cadence.** Top-up
reacts within one 15-min tick of every completion observed (19:06 done → 19:09
topup).

**Reactions are the weak link — and the unmeasured one.**
- `IDEAS.md` (the 11-25 vote board, the one place a decision lifecycle was
  designed): **0 of 16 votes cast**.
- `notes/agent/asked.md`: zero references to any idea note.
- Digest DMs do not appear in the recorded Discord logs
  (`notes/conversations/discord-*.md` — 0 hits for think/digest on send days),
  so **we cannot verify from this machine that the digests were even read**.
- `ideas-landing-audit` (11-27, verified against git): **~7 of ~89 notes
  landed** (queue-sequencing→#280, context guard→#282, lan-security→#284,
  reel -4/-5→#287/#289, voice-latency-map→#303, moe-scout→#281 with 0/12
  ladder points, power-economics half-landed). Several look like
  corroboration of work he'd already asked for, not digest→queue reactions.
- Digest mechanics (8 sent, 4 "nothing new", 1 miss on 11-19 before the script
  existed): `MAX_NOTES = 8` truncates a heavy night — 11-25 had 17 notes, the
  DM showed 8 + "…and 9 more". The closing "which of these should become
  real work?" has no recorded answer anywhere.

**Side finding:** `JARVIS_POWER_RATE=0` (from power-economics) means every
think job's `power_cost` is $0, so the loop's "it costs only electricity"
claim is currently unmeasurable. One env line fixes it.

## Options

1. **Make the digest verifiable and untruncated.** Verify one digest DM lands
   (raw DM API), raise/remove `MAX_NOTES=8` (17 one-line titles is a fine DM),
   and log the sent message into the discord conversation log or a state file
   so "did he see it" is answerable.
2. **Give notes a lifecycle** (carried over from ideas-landing-audit, still
   open): a `Status: open|landed|dropped` header; the digest prints
   "still open: N" so closed ideas stop re-surfacing and the corpus stops
   pretending everything is pending.
3. **Stop the re-derivation tax.** The photo/window brick was independently
   re-diagnosed in 4 separate notes (11-27 audit). Add one line to the
   refill prompt: check the vector graph / recent `notes/ideas/` titles first;
   pick non-duplicating themes.
4. **Tune the refill trigger, not the floor.** Move the refill condition from
   "backlog empty" to "backlog < ~10 entries" (keep the once-per-UTC-day
   dedupe). A dry cycle then never leaves the floor unable to top up, and a
   pending refill is always fresh. Leave `THINK_FLOOR=3` and the 15-min
   cadence exactly as they are — every observed state was handled correctly.
5. **(Optional) measure it.** One-line loop stats (jobs/day, backlog depth,
   digests sent/answered) in the weekly `sched-audit` — otherwise "is the
   loop earning its keep" is answerable only by one-off readouts like this.

## Recommendation

Do **1** and **3** now (small script/prompt edits, no behavior change), adopt
**4** (one-line trigger change), and fix the `JARVIS_POWER_RATE=0` env line so
the cost column is real. Hold **2** and **5** until Nathan says the idea
stream is worth lifecycle machinery — his standing preference (11-21) is to
read everything and decide himself, with no auto-queued follow-ups, and the
digest is the surface that honors that.
