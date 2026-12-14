# swap-window-review — the photo bracket is cheap; the game watchdog is the real cost center

Source data: `~/.local/state/jarvis/swap.log` (11-05 → 11-19),
`resourced.log` (11-11 → 11-23), job store. Think job 2026-11-23.

## What the logs actually show

**Photo windows (11-05 → 11-13, the photo era).** 46 real photo/capability
windows in 8 days (5-11/day, zero since 11-14 — no photo demand). 55 photo
jobs across 53 brain-stops: **1.04 jobs per window** — batching almost never
happened. Under the old queue-watcher bracket (pre-11-11) each photo got its
own window; a measured single-photo window costs **~42-50 s brain down**, of
which only ~23 s is actual generation (stop 1-2 s, art/bench up ~15 s,
art/bench down 3 s, brain up ~5 s, API check). The 11-10 burst (9 photos in
48 min) was 9 windows ≈ 7 min of downtime + 18 DMs; the 11-07 cluster (17
photos in 75 min) needed 6 open/close cycles because the window closed the
moment the batch drained and the next photo arrived between windows.
Capability windows (image.generate, 11-12) are the opposite shape: three
back-to-back 2 h MAX_WINDOW caps = 6 h of brain down in one day, plus closes
via the 20 m MaxBrainWait rule.

**Bracket verdict: worth it, and cheaper than the ~2 min model says.**
17.6 GB brain + 12 GB art > 24.5 GB, so the exclusivity is physical, not a
policy choice. Measured cost at single-photo volume is ~1 min of downtime +
2 DMs. At today's volume (often 0 photos/day) the mechanism costs nothing.
The resourced controller's MinWindow 2 m hold (drained windows younger than
2 m stay open) already fixes the "next photo arrives 30 s later" case — the
one-photo-per-window flapping predates it.

**The real cost center is the game side (EVB-29), not photos:**

- 661 "game stream" sessions in 12 days; **639 (97 %) lasted <10 s**. The
  /proc-cmdline Steam detection sees phantom client processes (the
  "black stream"): 2-10 flaps/day even on days nobody played.
- 11-19: 645 sessions in one day. The game window flapped open/closed every
  ~65 s for ~11 h (03:31 → 14:47): **65 brain stops, 127 Discord DMs** that
  day, and the actual game never got the 4090 it was supposed to have.
- Root cause chain: a hung round left job `chat-1795079297-e149` "running"
  in the store for ~11 h (re-claimed only at 14:48 by a fresh round). The
  round guard in `jarvis-swap` (`jarvis-jobs list running`) aborted every
  `out --game --force` (635 aborts); the cut mechanism fired each cycle but
  never visibly killed the round, so the guard stayed stuck. No component
  reconciles a stale "running" job, and stream detection has no debounce —
  a 2 s phantom process legally flaps the brain, cuts rounds, and DMs
  twice per flap.

## Options

1. **Debounce stream detection** (resourced/streamwatcher): require N
   consecutive scans / ≥30 s of presence to open a game window, and a few
   minutes of absence to close it. Kills 97 % of the sessions at the source.
2. **Stale-running sweeper**: a "running" job whose round has no heartbeat
   for X (rounds are minutes, not hours) goes back to ready. Unsticks the
   swap guard; also protects any future consumer of `list running`.
3. **Batch photo work at the source**: image-queue ingestion makes one job
   per image; make a multi-image request one job (or a batch id) so the
   controller flips the whole batch. Cheapest real photo-side improvement if
   photo volume returns.
4. **Hold on upstream depth**: a drained window stays open while the image
   queue still has pending images (bounded, e.g. +5 m). Supersedes a bigger
   MinWindow without a flat longer brain-down.
5. **Kill the swap for photos outright**: a quantized/smaller art model in
   the ~6 GB the brain leaves free (Z-Image-Turbo ~6 B; 17.6 + 6 < 24.5 GB).
   The only option that removes the mechanism instead of amortizing it —
   needs a quality bench before believing it.

## Recommendation

Leave the photo bracket as-is (resourced MinWindow already batches the
common case; current volume makes it a non-issue), and spend the effort on
the game side: **options 1 + 2 are a small, high-leverage fix** — the
measured damage (40+ brain restarts, 127 DMs, 11 h of "game gets the GPU"
violated) came from one hung round plus undebounced detection, not from the
window design. Revisit options 3-5 only if photo volume comes back or a
bench shows a small art model is good enough.
