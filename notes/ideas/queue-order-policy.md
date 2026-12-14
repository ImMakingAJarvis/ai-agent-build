# queue-order-policy — the sort is sound; the real starvation is in the window close rule and in dep health

## What `jarvis-jobs next` actually does

One sort, shared by `List`, `Next`, `PhotoReady` and the dashboard
(internal/agentjob/store.go:355):

1. **Band (class) rank** — runtime-mutable: `band_order.json` in the store
   dir, `jarvis-jobs order`, dashboard drag. Default fix → build → background
   (live store has no file → default; verified `jarvis-jobs order`).
2. **Priority desc** within the band.
3. **CreatedAt asc** (FIFO within equal priority).
4. ID asc.

`NextExcluding` then skips excluded ids (driver's engine down — during a
photo window local jobs stay ready and wait) and only returns jobs whose
`depends_on` are all done; `SweepDeps` parks the rest first.

Verified live 2026-11-25: ready = kafka-mqtt (build, p4) →
elr-bm-2b-crush-baseline (build, p0) → elr-p-1-pilot (build, p0, ID
tie-break, same created_at) → think-capability-worker-audit (background,
p-100). The rule and the live queue agree exactly.

## Where the ordering has worked

- **Think floor**: background band, priority -100 (scripts/think_topup.py,
  floor 3) → strictly last. Real work always preempts thinking; nights burn
  think jobs only when nothing runnable exists. Exactly Nathan's priority.
- **Fix band first**: urgent fixes cut in front of all builds/background.
- **FIFO within equal priority**: no within-band starvation; no aging has
  ever been needed because priorities are set once per batch.
- **Runtime-mutable band order + drag reorder**: the owner can re-prioritize
  the whole queue without code (`ApplyOrder` rewrites priorities len−i).
- **Review jump — already removed.** `jarvis-review` now publishes to the
  `review.<model>` MQ queue consumed by a dedicated review worker
  (scripts/jarvis-review.sh:127), not an agent job at class fix/priority 100.
  Reviews no longer distort this queue at all; the repo CLAUDE.md records
  the rule ("They do not use class `fix` or priority 100").

## Where it has starved (or looked like it)

1. **Ready-but-dep-blocked → the think floor burns.** The queue-sequencing
   analysis found 81 "ready" jobs were four deadlocked chains (phantom
   `j0-2` dep, failed heads); `Next()` correctly returned think jobs while
   real work sat unrunnable. The ordering did its job; the store's health
   did not. That belongs to queue-hygiene-rules (prune) + dep tooling — not
   an ordering change.
2. **Photo window vs local jobs — the one real policy gap.**
   - Brain mid-round → rule 3 (no window while a local round runs) holds the
     window; photo work waits for the round. Serial-loop property, no
     ordering lever.
   - Window open → close on a brain job that has waited
     `MAX_BRAIN_WAIT` = 20 min (internal/resources/window.go, `DecideWindow`
     rule 4) — but **flat, and only for jobs ready after the window
     opened**. A fix-band job and a think job get the same 20 min, and a
     fix-band job that was *already ready* when the photo batch arrived
     counts for nothing at all — it can wait the full drain (up to
     `MAX_WINDOW` 2 h) behind the batch. The EVB-30 gate (comment at
     window.go:137) is why the pre-window exclusion exists: a 21-day-old
     ready job once fired this rule with "waited 522h" and aborted the flow.
     The lesson is that *build*-band backlog age must not close windows —
     it says nothing about the rare, urgent fix band.
3. **Priority is both the manual order and the jump channel.** Drag rewrites
   priority; one-shots use 1000 (`!igpu` jobs, the photo flip) and plan
   uploads default to 10. No reserved system range. Edge: a priority-1000
   igpu-direct job whose engine is down sits at the head of the fix band
   (excluded from `Next`) while every newer fix job lines up behind it.
   Probably right (owner's explicit assignment) but a latent pin.

## Options

- **A. Change nothing in the sort.** It matches Nathan's priorities (fix
  first, real over think, FIFO within equal priority). Every observed
  starvation is dep health or window policy, not the comparator.
- **B. Band-weighted brain-wait in `DecideWindow`.** Add `Class` to
  `resources.ReadyJob` (cmd/resourced/window.go:328 already has the spec),
  then: fix-band local jobs count even when ready before the window, with a
  short cap (e.g. 10–15 min); build keeps 20 min for mid-window-ready only;
  background/think never close a window. A few lines in a pure, already
  tested function (`window_test.go`). Cost of an early close: one extra
  ~2-min swap bracket, and only when a fix job is genuinely waiting —
  rare by construction (fix is the small band, so the EVB-30 regression is
  unlikely).
- **C. First-class "system" jump slot** (tag-based, with expiry) instead of
  priority 1000, for igpu-direct and the photo flip; auto-demote after
  N hours. Only worth it if the pin in (3) actually bites.
- **D. Fix the doc drift.** docs/event-driven.md:217-221 (and the agent's
  global CLAUDE.md) still describe the reviewer job as "class `fix`,
  priority 100" in the agent-job store; the live mechanism is the
  `review.<model>` MQ queue + review worker. One-line fix; stops the next
  think job re-analyzing a jump that no longer exists.
- **E. Aging** (bump a ready build job's priority after 24 h) — no observed
  starvation; skip.

## Recommendation

**B + D, leave the sort alone (A).** B is the only starvation an
ordering-adjacent rule actually causes, and it is a few lines inside a pure
policy function with an existing test harness — the minimum change that
matches "fixes cut in front of photo batches". D is free and prevents a
whole future think job. C only on evidence of the priority-1000 pin; E
unobserved. Keep both deliberately separate from the queue-sequencing
unblocking and the queue-hygiene-rules prune: those fix dep health, this
fixes the one policy number that ignores urgency.
