# capability-usage-readout — in two weeks the toolbox was used almost entirely by test harnesses; real usage is one sporadic photo pipeline, and since the 11-22 broker wipe the layer is half-dead while the catalog still advertises it as healthy

Think job 2026-11-26. Sources: all 8 cap-worker container logs (surviving
lifetimes), every job transcript in `~/.local/share/jarvis/jobs/` (823 jobs —
executed `jarvis-mq submit` commands extracted from tool-use entries, not
prose), the photo store + gallery, `resourced.log`, `swap.log`, the Kafka
exporter's topic list, and the 11-25 `capability-worker-audit` /
`photo-pipeline-readout` notes (this note builds on both, does not repeat them).

## What actually ran

| window | who | traffic |
|---|---|---|
| 11-09 → 11-11 | brain (EVB-15/20-24 plan jobs) | the build week: 28 executed brain submits total, all in this stretch + 11-16 (below) |
| 11-07 → 11-12 | photo pipeline (`jarvis-photo` → cap.image.generate) | **the only real production usage**: 23 delivered photos (`.sent` markers), 31 photo jobs (20 done / 11 failed, all the failures in the 11-06→09 pre-window era) |
| 11-12 → 11-14 | gate + EVB-34 harness | image.generate 11, audio.transcribe 4, image.describe 3, llm.small 3 (1 failed 3/3) — all `gate-*`/`evb34-*` corr ids |
| 11-16 → 11-23 | EVB-32 superagent harness (`.wt-elr-31` worktree) | echo ×33, ~every 13 h — **54% of all surviving deliveries**; stopped 11-23 02:32 when the series ended |
| 11-16, 11-19 | EVB-37/38 + one Discord round | echo/echo.demo ×6; `chat-1795080145-c3e9` submitted echo ×3 (the only non-harness, non-photo submit ever) |
| 11-23 → now | — | **zero capability traffic of any kind** |

61 ok deliveries + 1 failed in all surviving logs. The brain's own submits:
28, last one 11-16 07:46 (`echo.demo`) — **ten days without a single brain
submit**, and of the build-week submits, none of the corr ids (`t1`,
`evb21-e2e`, `evb23-acceptance-1`, `camgate-$TS`, `bench-gate-$TS`,
`avatar-desc-1`) appears in any surviving worker log. Whether they were
delivered by instances whose logs died in the 11-12 container recreations or
sat in queues until the 11-22 wipe is unresolvable — either way no submit is
tied to a delivery. `bench.run` has zero recorded runs in its entire
surviving lifetime; one of its two submits carried an unexpanded shell
variable as a literal corr (`bench-gate-$TS`).

## Wall time vs the catalog's typicals

| cap | catalog | measured (n) |
|---|---|---|
| echo | ~30s | 30.00s (39) — a sleep, exact |
| image.generate | ~45s | 19.7–26.5s, one 73.6s; typical ~24s (11) — beats the catalog |
| audio.transcribe | ~30s | 4.4–29.7s (4) — within it, clip-length bound |
| image.describe | ~30s | 2.7–22.6s (3) — under it |
| llm.small | ~30s | 146–220ms (2) — gate payloads were trivial; ~30s unverified for real work |
| bench.run | ~2m | — (0) — unverified, as it is now |

The typicals are fine; they just were never measured on real workloads.

## Failure and retry patterns

1. **The 11-22 broker wipe is still the live incident.** Five of six cap
   queues are still undeclared; `resourced.log` has **11,695** "window: queue
   depth failed — holding the tick" 404 lines (was 7,300 on 11-25; last one
   this round, 17:07) and **no photo/GPU window can open**. Workers have spun
   40–86k exception lines/day since (audit Finding A); neither proposed fix
   (worker restart / re-declare-on-reconnect) was picked up. The Kafka
   cutover window ends ~11-30 and will churn queues by design — this breaks
   again on purpose if it isn't fixed first.
2. **llm.small: 1 failure, retried correctly.** 11-12 21:46, `failed 3/3`
   ("unable to allocate CUDA0 buffer" — VRAM lease race), dead-lettered,
   same gate green 8 h later. MaxAttempts=3 behaved as designed.
3. **cpu placements never leasable** (audit Finding B): 34,142 lease
   denials each over 13 days, 0 deliveries — the catalog's "cpu fallback"
   line is a promise that has never held.
4. **Zero production dead letters** (2 test ones, switchboard audit).
5. **Test garbage is accumulating on both brokers**: every `go test` run
   adds ~17 cap/flow topics; Kafka now holds ~90 test topics (`cap.capw-*`,
   `flow.dlx-*`, …) from 11-23, and RabbitMQ's `dead` grows one per run.

## Caps nobody has used (cost vs value)

RAM cost is trivial (the 8-worker fleet is ~128 MiB total). The real costs
are: the catalog block in **every round prompt** steering the brain toward
capabilities that can't run; the false placements (bench `igpu`, both `cpu`
fallbacks); and the maintenance surface (5 queues × broker state × cutover).

- `bench.run` — 0 runs / 2 submits / 14 days. The only value is picking
  z-image vs flux2-klein-4b for art. A direct script did benchmarks before
  the toolbox existed (`benchmarks.csv`, 10-21).
- `llm.small@cpu`, `image.describe@cpu` — 0 deliveries since day one;
  unfixable until the multi-device lease model exists.
- `audio.transcribe` — **no production consumer at all**: the voice service
  doesn't use the cap (checked the code); its 4 deliveries are all EVB-34.
- `echo` — test-only, but it is the gate canary the event-flow gate and the
  EVB-32 harness rode on; keep it.
- `image.describe` / `llm.small` (gpu) — real but one-shot: 3 and 2 gate
  deliveries, and the brain's own submits for them never demonstrably came
  back. The toolbox's headline promise — "batch the sub-tasks, yield, get
  woken" — has been exercised only by harnesses.

## Options

1. **Fix the queue durability before the cutover** (carried from 11-25,
   still the blocker): `tick()` treats a 404 queue as depth 0, workers
   re-declare on reconnect (and/or `definitions.json` import on broker
   start). Nothing else on this list matters while photo/GPU windows can't
   open.
2. **Make the catalog tell the truth**: derive the round-preamble cap lines
   from live state — a missing queue prints `MISSING (undeclared)`, not
   `depth=0` (a lie in all six lines right now); drop the two `cpu`
   fallback lines and bench's `igpu` line until the fixes exist. Small,
   one place, immediately stops the brain planning around dead caps.
3. **Retire the two cpu duplicate workers** (compose entries + containers,
   ~12 MiB, zero deliveries ever) until the lease fix lands; also kills the
   `where=gpu,cpu` ambiguity at the source.
4. **Let the data decide bench.run**: keep it for now, but if a trailing-30d
   count (option 5) shows zero runs at the next monthly review, retire the
   cap and keep benching as a script.
5. **Recurring usage line**: the 08:00 digest (or a monthly think) prints
   per-cap deliveries over the last 30 d parsed from worker logs — makes
   "nobody uses this" and "catalog is stale" visible without a dedicated
   audit round.

## Recommendation

Do 2 now (it is an hours-scale edit and it removes the active mis-steering),
then 1 before ~11-30 or the cutover re-breaks the photo layer on purpose.
3 is cheap cleanup bundled with 1's worker restart. 5 makes this readout
self-renewing; 4 waits for its first data point.
