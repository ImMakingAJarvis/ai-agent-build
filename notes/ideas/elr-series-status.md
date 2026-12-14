# elr-series-status — the series is one-third built, the queue head is deadlocked, and the cheap merge window is open now

Read back 2026-12-06 as a think job. Evidence: branch history + tree of
`origin/epics/ELR-1`, the 143 `elr-*` job states, `docs/runtime/tasks.json`
on the branch, bench logs. Distinct from `loop-control-surface` (loopd only)
and `moshi-readiness` (the Moshi cards); this is the series as a whole.

## What actually landed (code on epics/ELR-1, 132 commits since 11-30)

- **M0–M4 are real and built**: the loopd runtime (job-store fields,
  checkpoint, loop.events, engine interface, llama.cpp client, slot manager,
  ops runner, permissions, tools, the loop itself, metrics, loopctl), then
  M4's API server, drain, async approvals + Discord approver, claim loop,
  caller pinning, the /ui/ overview+waiting pages, hooks, memory_search.
  **Gate A passed on the real brain 11-26** (docs/runtime/gate-a.md).
  loopd is deployed (compose, 127.0.0.1:9110, up since 11-30) but has
  **claimed zero jobs in six days** — one log line total.
- **Moshi chain ELR-138..141 landed 12-03/04** (server container, GPU lease,
  MoshiBridge, session test, eager mode). Not in production today: the
  `jarvis-moshi` container is exited and `elr-140-e2e` failed. (Readiness
  itself is the `moshi-readiness` note's job.)
- **The 12-02/03 "docs: split" work is docs only**: every M5–M9 and L1–L3
  card was split into sub-cards in tasks.json. The queue's 30 "done"
  `elr-m5-1..m9-7/l1-l3` jobs are those split rounds, not builds.

## What is stuck, and where the board lies

- **Gate B (ELR-137 / m4-7b) never passed.** The round finished 12-02 with
  "NOT VERIFIED LIVE": loopd's `engine.url` defaults to 127.0.0.1 inside the
  container, so the runtime cannot reach the brain. The fix touches
  compose/config outside the card's file list, so it was left. **No
  `docs/runtime/gate-b.md` exists. M5 cannot start — m5-1 depends on it.**
- **270 sub-cards (M5: 57, M6: 47, M7: 30, M8: 42, M9: 67, L1–L3: 27)
  exist only in tasks.json. None are queued.** The split jobs' "cards
  queued for executors" claim did not hold (Plane was in a 429 storm that
  round; the queue has zero sub-card jobs).
- **The queue head is a three-way deadlock on B2.** `elr-bm-2b-crush-baseline`
  depends on `elr-bm-2-baseline`; `elr-p-1-pilot` on B2b;
  `elr-bm-3-after-gate-a-v2` on both. B2 has sat `waiting` since its 12-05
  park 5/8 — but its S2-2 bench **did complete** (log: 6/6 passed,
  `local-S2-2.json` written 12-04 19:26, uncommitted). S3-1/S3-2 never ran.
  The wake was lost — the same "yielded with no wake" class as gate-b.
- **The B-chain "done"s are blocked-and-verified closures**, not results:
  B4-v2 closed exit-1 (Blocked on Gate B); B5/B6/B7-v2 are done with their
  milestone prerequisites (M5/M6/M7) not existing.
- **Plane shows M5–M9 and L1–L3 as Done** (parents moved at split time);
  the 270 child items were never created. The board reads "series complete"
  while the code is ~one-third there.

## What the sequential chain costs (measured, not estimated)

133 finished ELR rounds: **median 34 min, p90 56 min, 77.6 h total** for
M0–M4 + Moshi + baselines. The remaining 270 sub-cards are all on the single
epic branch through the serial task-runner, with ~20 live-gate cards needing
the real brain/swap windows. At the measured median that is **~153 h of
loop occupation ≈ 6.5 days of pure serial time** — realistically 2–4 weeks
of wall clock while the one shared loop also carries photos, user asks and
reviews. M5 alone (57 cards) is ~32 h, and its m5-5 sub-chain reroutes live
chat and voice through the new runtime — the riskiest stretch of the series.

## Options

1. **Park (do nothing).** Costs nothing today — nothing is running, and the
   ready jobs are dependency-blocked. But the B2 zombie stays, the board
   keeps lying, the idle loopd keeps running, and the merge window (below)
   gets worse with every main commit.
2. **Continue at the head: unstick, then M5.** One small round fixes Gate B
   (engine.url + compose network + rebuild) and finishes B2 (S2-2 result
   already exists; run S3-1/S3-2, write `baseline-local.md`). Then queue M5
   (57 cards). This is the "finish the biggest build" path, and Gate A
   passing means the foundation is sound — but it commits 2+ weeks of serial
   loop time before the series delivers anything new.
3. **Land what is done: merge epics/ELR-1 → main.** Verified today: **zero
   files touched by both sides since the merge base** (main is only 6
   commits past it; reel is its own module) — a clean merge. M1–M4 + Moshi
   are built, Gate A is green, and loopd is already *deployed from the
   branch*; main currently has neither `cmd/loopd` nor `docker/moshi`.
   Merging makes the runtime official, ships Moshi somewhere, and resets the
   branch for whatever happens to M5–M9. Cost: 1–2 rounds of merge + live
   verification of the new compose services from main's code.
4. **Re-scope the 270.** They were auto-split, and some overlap standing
   surfaces (M9.6's 16-card web UI vs the existing dashboard; M9.2 Plane
   sync vs plane-bridge; L3 vLLM/MoE vs the current 27B setup). Queue only
   named slices — e.g. M6.2 brain suspension (real value for the swap
   window) or the M5.5 chat/voice endgame — and archive the rest in
   tasks.json.

## Recommendation

**3 + a small unstick, then park the rest (targeted 4).** In order:
1. One round: finish B2 with the bench data that already exists (run
   S3-1/S3-2 or close it partial and say so), fix Gate B's engine.url,
   commit both to the epic branch, and correct the B-chain board states.
2. One round: open the merge PR for epics/ELR-1 → main (M1–M4 + Moshi),
   verify loopd/moshi live from main's code after merge, and fix the Plane
   parents (M5–M9/L back to a "split, not built" state, or label them).
3. Leave the 270 sub-cards in tasks.json, unqueued, and let the 08:00
   digest decide which slices (if any) become real work. The merge window
   is the time-sensitive part — everything else can wait a week without
   burning anything.
