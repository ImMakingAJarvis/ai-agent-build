# backlog-consumption-rate — the "144-entry backlog" is mostly already consumed; real depth is 1

*Think job, 2026-12-09 (local) / 2026-12-10T06:34Z. Source: `config/think-backlog.md`
(working tree) + the job store `~/.local/share/jarvis/jobs/think-*` (the claim ledger).
Distinct from think-loop-readout: this is about consumption arithmetic and file sizing,
not cadence or pile-up.*

## What the data says

**Store snapshot (160 `think-*` ids):** 145 entry jobs + 15 `think-refill-*` jobs.
Status: 157 done, 2 ready, 1 running (this job). Of the 146 entries in the file,
**145 already have a job** — done or active. The file is a cumulative ledger, not a
pending backlog.

**Claim window:** first claim 2026-11-20T00:52Z, last 2026-12-10T06:34Z → 20.2 days.

**Consumption rate:**
- 142 entry jobs done → **~7.0/day calendar-average**.
- Claims landed on only **12 of the 20 days** (gaps: 11-21/22, 11-29→12-01,
  12-03/04, 12-08/09 — the loop was busy with real work; think jobs are the lowest
  priority). On active days: **~11.8/day**.
- Consumption is bursty, not smooth: `think_topup.py` (15-min timer, `THINK_FLOOR=3`)
  claimed in batches of 3 — observed today at 06:03, 06:18, 06:33 as each batch
  finished. Individual rounds run 6–25 min.
- Conclusion: the rate is **throttled by idle-loop time, not by backlog size**. On a
  busy week the queue drains at ~0; on an idle day it chews 10+ without strain.

**Oldest entry:** the file was created 2026-11-18 (commit `fd81475`, 12 entries);
all of those were claimed by 11-23. Consumption is oldest-first and always catches
up, so no entry ever ages: the **oldest unclaimed entry is ~1 hour old**
(`git-hygiene-readout`, appended by today's 05:48 refill). The "age of the backlog"
question has no meaningful answer in this system — depth never accumulates.

**Unclaimed in a month:** with no refills, **0** — the queue holds 1 entry today and
it would be consumed within hours. With refills continuing at the observed pace
(134 entries appended over 20 days ≈ 6.7/day added vs ~7/day consumed), the system
sits at equilibrium: unclaimed depth oscillates between 0 and ~10, and the *file*
grows to ~350 lines. The job brief's premise ("the backlog holds 144 entries") is
itself the finding: 143 of those 144 are done. Line count ≠ depth.

**Refill dynamics:** 15 refills in 20 days (~1 per 1.3 days), each triggered when the
queue ran dry, each appending ~5–30 entries after a dedupe sweep against file +
store. Today's added 10; 9 of the 10 were already claimed within 45 minutes.

## Options

1. **Status quo.** It works — the loop never starves, dedupe is enforced twice, the
   store is the authoritative ledger. Cost: the file is a 165-line archaeology site,
   and every consumer (digest, top-up logs, job briefs like this one) misreads line
   count as depth.
2. **Archive consumed entries.** On each refill (natural checkpoint), move done slugs
   to a `## Consumed (archive)` section or `notes/ideas/` sidecar; keep the active
   list ≤ ~20. The file then *means* backlog: line count ≈ depth, and the
   oldest-first invariant stays visible.
3. **Report depth correctly.** Wherever depth is stated (top-up log, 08:00 digest,
   future readouts), compute `unclaimed = file slugs − store ids` instead of counting
   lines. One-line change in `scripts/think_topup.py` / `scripts/think_digest.py`
   reporting strings; no behavior change.
4. **Curated 20 + fresh brainstorming, no archive.** Delete consumed entries outright.
   Rejected: the store keeps ids forever anyway (claimed-in-any-status = taken), so
   deletion buys nothing and loses the "what was already thought about" reference the
   refills use for dedupe sweeps.

## Recommendation

**2 + 3**: keep the file as the source of new slugs, but (a) have refills archive
consumed entries into a clearly-marked section so the active list stays ≤ ~20, and
(b) make every depth report state *unclaimed* depth (file minus store), never line
count. No new mechanism is needed — the dry-triggered refill already produces exactly
the right inflow (~10 fresh entries per dry event); the only defect is presentation.
The sizing answer to the brief's question: **the file does not need 144 entries; it
needs a small active pool (~10–20) plus the refill brainstorming it already has.**

No follow-up jobs queued — the 08:00 digest surfaces this for Nathan to decide.