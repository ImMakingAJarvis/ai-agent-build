# driver-routing-audit — misrouting is rare and cheap at dispatch, structural and terminal at the engine wall

Data: job store (`~/.local/share/jarvis/jobs/*/job.json` + `state.json`, 952 jobs) and the
`jobs.jsonl` round log (2,217 job-round terminal events, 2026-10-21 → 2026-12-02, 6 weeks).
1,287 rounds completed; 930 failed events, of which 780 are "restarted by owner" (human
re-runs, incl. one 11.4 h × 633-attempt human loop on `chat-1795079297-e149`). Excluding
owner restarts, the organic failure rate is ~10 % of rounds; total failed-round time ~40.9 h.

## What actually happens

- **Spec vs actual driver:** 42 jobs have `driver` ≠ `ran_with`. ~20 are by design (photo
  jobs run as code in the `jarvis-photo` executor; chat jobs where the owner picked sonnet at
  the checkpoint; no-cloud swaps to local). ~5 were deliberate mid-flight swaps. Only
  `moe-bench-200` (spec sonnet, ran igpu, dead in 4 s) looks like a genuine mistake.
  57 jobs carry **no** spec driver and fell back to "driver of the last round" — implicit
  routing by accident.
- **Requeue cycles:** 64 jobs failed and later completed — 60 on the *same* driver, only 4
  cross-driver (igpu→sonnet ×2, sonnet→local, local→sonnet). Failed attempts inside those
  recovered cycles cost 21.8 h. 66 jobs are stuck in `failed`, never re-run. **No automatic
  driver re-routing exists anywhere**: `jarvis-jobs requeue -driver` is manual (model, owner
  or a later round reading notes); the window controller only requeues its cut round and flips
  photo jobs to the executor.
- **The engine wall (the real misrouting class).** ~13.5 h (⅓ of all failed-round time):
  - **vision-500**: 5 jobs, ~2.4 h, all local — the brain has no mmproj, so a round that
    Reads a png dies 5–60 min in with `500 image input is not supported`. **None recovered;
    all still dead in the store.** This class is invisible at dispatch time: `/health` is
    green, the engine is up, the job just dies mid-round.
  - **connection-refused**: 58 events / 4.9 h / 86 jobs, in incident bursts (Oct 22–24: 32,
    Nov 4: 10 = the documented MOE incident, Nov 7–8: 16). Mostly fixed since by the
    dispatch-time gate in `nextRunnable` (skip, leave ready, when the driver's engine is down).
  - **unrecognized_model**: 33 events / 3.81 h — stale driver→model name mapping (phase-3b
    batch), each round dies in ~3 min.

So: the loop's *skip* gate already catches "engine down" at dispatch; what it does **not**
catch is "engine up but incapable" — capability misrouting — and those jobs waste a full
round and then sit in `failed` forever because nothing re-routes or re-runs them.

## Options

1. **Capability gate at enqueue** (recommended). `jarvis-jobs add`/`enqueue` and the
   jarvis-chat enqueue path check the job against a per-driver capability vector (local:
   no vision, no free-VRAM work; igpu: no vision, 32 K ctx; sonnet/opus: vision, cloud
   cost). Trigger: instructions mentioning image/screenshot/look-at, or a chat source with
   an image attachment, and driver local/igpu → refuse at enqueue or auto-remap to sonnet
   with a note. Catches the only class that is invisible at dispatch time.
2. **Dispatch-time model probe** (cheap, same shape as the existing skip). Before running,
   verify `ModelFor(driver)` actually exists on the engine's `/api/tags` (local/igpu only);
   otherwise skip the job like a down engine. Kills the unrecognized_model class (33 events,
   3.81 h) for the price of one HTTP call per dispatch.
3. **Fail→re-route policy for engine walls** (policy call). An engine-wall failure
   (vision-500 / refused) currently parks the job forever. Rule: auto-requeue *once* on a
   capable driver (vision → sonnet) with a note; same-driver retries already happen 60:4
   and recover — but the 4 cross-driver recoveries in 6 weeks were all manual.
4. **Require an explicit spec driver.** 57 jobs ran on the implicit last-round fallback.
   `jarvis-jobs add` defaults to local but warns; chat/plan enqueues stamp their driver.
   Misrouting becomes a decision instead of an accident.
5. **Give the brain a mmproj** (Qwen3-VL-class) so the vision-500 class disappears entirely.
   Model project, not a routing fix — much bigger, but removes the need for 1–3 on vision.

## Recommendation

Do **1 + 2** as one small PR: a capability check at enqueue (refuse/remap with a reason) and
a model-existence probe at dispatch (skip like engine-down). Both sit in code that already
exists (`cmd/jarvis-jobs` add/next, `cmd/jarvis-chat` enqueue) and the skip mechanism is the
proven pattern. Bring **3** to Nathan as the policy question it is; queue **4** with them
(one line of validation). Revisit **5** separately — it's the only option that removes the
problem rather than routing around it.
