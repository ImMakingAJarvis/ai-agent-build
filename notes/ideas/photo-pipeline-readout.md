# photo-pipeline-readout — the window controller has been blind since Nov 13, and photo work is currently dead

Think job 2026-11-25. Scope: what the photo path has actually produced, how the
swap-window bracket behaved in practice, failure modes from the logs, and what
would make photo work more useful.

## What was actually generated

- **47 gallery images** in `/var/lib/jarvis/art/out/` (Oct 28 → Nov 13), each with
  a JSON sidecar (prompt, seed, size, steps, seconds). Z-Image-Turbo, ~20–26 s
  per image, steps=9.
- **31 photo-tagged jobs**: 20 done, 11 failed (all Nov 6–9, the pre-EVB-27
  period). Usage pattern: test squares, a 10-image safety-poster series
  (Nov 10), reference-image work (TV logo, poster refs), 2 avatars (Nov 12),
  gate-test images. Nothing has been generated since **Nov 13 15:47**.
- **Bench (:8121) has never run**: bench.db has 0 runs / 0 generations / 0 votes,
  despite flux2-klein-4b (23 G) already sitting on disk next to z-image-turbo.
  The model-selection tooling is built and unused.

## How the swap bracket behaved in practice

- **Old queue-watcher (Nov 6–12):** one window per job. Nov 10's 10-image series
  cost ~10 windows × 30–40 s each. Model reload after each reopen was only
  6–13 s (page cache), so the per-job tax was mostly the window machinery, not
  VRAM. The first real window (Nov 6) stranded the brain until a manual
  recovery — the failure that EVB-27 was meant to kill.
- **Resourced controller (EVB-27, Nov 11+):** batching works. Nov 13's 4-image
  batch: one window, depth 4, **3 min total**, open latency 28 s. This is the
  shape photo work should have.
- **Recurring wart:** the first API check after a brain reload fails
  (health 200, but an 8-token completion fails) and recovers on the next 30 s
  tick. Seen Nov 12 22:02 and Nov 13 15:47. Costs one tick, not fatal.
- **MAX_BRAIN_WAIT (20 m) can preempt a photo window** for a waiting brain job
  (Nov 12 13:47 close) — by design, but worth knowing when a photo "takes a
  while".
- **Nov 12 gate-test flap:** the capability event-flow gate flapped the window;
  3 consecutive 2 h MAX_WINDOW windows (14:29–21:43 PST) with the brain down
  and zero images; the worker sat on "waiting for a grant" while a
  drain-vs-in-flight race (queue reads empty while a generation is in flight →
  lease lost → "art service down") ate the in-flight work.

## The live bug (headline)

**The photo pipeline is broken end-to-end right now.**

- `resourced.log` has **7,300× "window: queue depth failed — holding the tick"**
  on `cap.audio.transcribe`: 504s from 2026-11-13 19:12, continuous 404s since
  2026-11-22 15:41, still firing this round (2026-11-25).
- Mechanism: the RabbitMQ container recreation (~Nov 23, Kafka-migration work)
  destroyed the capability queues. `rabbitmqctl list_queues` now shows only
  `cap.echo` (+ test queues) — `cap.image.generate`, `cap.audio.transcribe`,
  `cap.llm.small`, `cap.image.describe`, `cap.bench.run` are all gone. The
  queues are declared durable (`internal/queue/consumer.go:52`), so they
  vanished with the broker data; the workers (Up since Nov 12) declare only at
  startup and never re-declare, so nothing re-created them.
- `cmd/resourced/window.go` `tick()` (line ~480) aborts the **entire tick on the
  first** depth-snapshot error. One missing queue has therefore prevented every
  photo/GPU window from opening for over a week. Game windows were unaffected
  (the game/voice branch returns before the depth snapshot — 756 game windows
  ran Nov 19–24 while photos were dead).

## Options

1. **Fix the live bug first (recommended).** Two small changes, either alone is
   enough to restore service, both together make it robust:
   - `tick()` treats a 404 / missing queue as depth 0 instead of aborting — a
     queue that doesn't exist is empty by definition, and one dead queue
     shouldn't kill the whole window policy.
   - Workers re-declare their queues on reconnect (and/or a broker-side
     `definitions.json` import on container start), so a broker recreation can't
     silently eat the capability layer again.
   Immediate unblock without code: restart the worker containers (re-declares at
   startup) — but the next recreation breaks it again.
   Re-run the event-flow gate after the fix (run 4 failed S1/S3 while flapping).
2. **Fix the drain-vs-in-flight race** so a generation in flight is counted as
   "not drained" (unacked counts help; the Nov 12 lease-lost pattern suggests
   the in-flight state isn't fully covered). Re-validate gate S1 (llm.small
   co-scheduled with image.generate) and S3 (game stream mid-window).
3. **Run the bench.** Zero marginal cost once windows work again: it decides
   z-image-turbo vs flux2-klein-4b for the art service instead of the model
   choice staying an accident of whatever was downloaded first.
4. **Surface the gallery.** 47 images + JSON sidecars already live at
   `http://111.1.2.27:8120` (LAN). A dashboard section or at least a link from
   the job-log captions would make the output visible to Nathan without the
   Discord DM being the only record.
5. **Warm the brain before the IN-time API check** (one observed tick wasted per
   window on first-try completion failure) — a trivial prompt right after reload
   would make the first tick pass.

## Recommendation

Prioritize option 1 — nothing else matters while the window controller can't
open a window: photo jobs, GPU capabilities, and the bench are all gated on it.
Then 2 (it cost a whole evening once), then 3 (the bench answers "which model"
with data). 4 and 5 are polish, fine for a later idle round.
