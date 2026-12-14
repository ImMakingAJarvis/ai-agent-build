# dep-blocked-triage — 85 jobs = 5 frozen chains; 0 unblock misses, but 4 of 5 roots are bogus failures and 1 is a phantom

Think job 2026-11-23. Companion to `parked-triage.md` (same day, triaged the
same pile by work): this note verifies the 85 from the **dep-block mechanism**
(named blockers, auto-unlock) and judges which blockers are stale. All counts
re-derived independently from `state.json` `dep_block` edges (walk to root).

## Grouping

The 85 form exactly **5 chains** (the other 2 parked jobs are non-dep chat jobs):

| Chain | Jobs | Named root blocker | Root status now | Why the root is stuck |
|---|---|---|---|---|
| Postgres store + events + Discord-bot + Q-swap plan (`j1* d0* e1* d1*…q1*`, one 55-deep chain) | 59 | `j0-2` | **missing** | J0.2 ("agent job message fields", 10-21 migration) ticked done in TASKS.md but no job record was ever created (store was empty until J0.12–13) |
| Original Reel v1 `-7..-16` | 10 | `plan-jarvis-build-plan-open-s-…-6` (direct play + resume) | failed 11-21 | brain 500 "image input is not supported" (no mmproj) — infra accident, not work |
| MoE 128K glm points + summary | 6 | `moe128k-glm-400` | failed 11-22 | autocompact thrash in igpu 32K window — infra accident |
| Planner epic C/D `-19..-23` | 5 | `…-18` (C2 escalation + Blocked state) | failed 11-03 | "Prompt is too long" after 5.5 h — infra accident |
| t2i bench `-4..-8` | 5 | `…-2` | failed 10-30 | same image-input 500 (twice: -2 and -3 both died on it) |

80 of the 85 name a dep-blocked job as their direct blocker (chain members);
only 5 name a failed/missing root. **No chain is rooted in a skipped dep.**

## Stale-blocker verdict

- **0 of 85 have a direct blocker that is currently done/skipped.** The
  dep-block states are consistent with the store — the auto-unblock sweep
  (runs on every idle tick, `SweepDeps` in `internal/agentjob/store.go`)
  has not missed a single done blocker. Where a blocker became done/ready,
  the chain moved.
- The real staleness is at the **roots**: 4 of 5 roots are **bogus failures**
  (infra accidents — the jobs never got to the work), and 1 root is a
  **phantom** (`j0-2`: done in the plan doc, no record in the store). The
  phantom is the one true "blocker done but the sweep missed it" case — missed
  **at the source**: a missing dep is unresolvable by design, because there
  is no record that can ever flip to done/ready. Likewise a failed root can
  only be fixed by a human requeue; the sweep never retries failures.
- Consequence: the mechanism is working as designed; what is stale is the
  roots' statuses, and only a requeue/skip decision can move them.

## Per-group recommendation (note only — no jobs moved)

1. **59-chain (j0-2 phantom) — SKIP/ARCHIVE.** Agrees with parked-triage:
   superseded (jarvis-chat, EVB messaging, Qwen3.8-27B brain all exist; the
   file-backed store is by design). Do **not** mechanically recreate j0-2 as
   done to "fix" the blocker: a done dep unblocks through the normal DepsMet
   gate on the next tick, so a stub would release J1.1 (Install PostgreSQL)
   and the rest of a 59-job chain that is dead work. If J1/E work is ever
   wanted, re-plan it fresh against the switchboard-era stack.
2. **Reel 10 — SKIP/ARCHIVE.** Superseded by the new 16-job Reel series
   (phase-reel; store shows -1..-5 done, -6..-16 of the *new* series in
   flight; PR #287 merged 11-21). -6's failure was the brain image bug, not a
   work failure — moot now, but that bug is still live for any job that Reads
   an image (recurring, see memory).
3. **Planner 5 — SKIP C2/C3/C4 and D1** (superseded by the EVB execution
   loop/Blocked states, and the MoE bench by the CTX moe-128k ladder);
   **salvage D2** `docs/adding-a-model.md` as a small standalone doc job
   (doc confirmed absent from the repo).
4. **t2i bench 5 — SKIP.** One-off eval; the `image.generate` capability
   covers the need. If Nathan still wants the art-model bench, requeue -2/-3
   with the image-Read hazard noted in the brief.
5. **MoE 6 — REQUEUE (the only requeue group).** Reissue `moe128k-glm-400`
   per parked-triage's fixed brief (one blocking Bash call, no log polling —
   the thrash came from re-reading output in 32K). **But first apply
   moe-128k-readout.md's fixes**: give the preflight a retry (all 3 executed
   runs died on one failed `curl :11434`), and correct the 6 falsely-done qwen
   points — otherwise the chain will "complete" again with 0 of 12 points on
   disk. Read the two think notes together before acting.

## Systemic gaps (candidates for the digest; nothing queued)

- **Missing deps park forever.** Suggested rule: a dep with no record should
  fail the chain with a visible reason immediately (or auto-resolve done when
  the plan doc ticks it) — not park 59 jobs for 32 days. `j0-2` is the only
  instance, but the rule is general.
- **Infra-accident roots never self-heal.** A 500/thrash/prompt-too-long
  failure at a chain head parks every dependent until a human requeues. A
  weekly dep-block audit (one line per root: root, status, age, chain size,
  "failure looks retryable?") would make this mechanical; today it took a
  15-line script over `state.json`.
- **Queue summary is opaque.** "85 dep-blocked" as a single count is what let
  this pile sit for a month; the summary line should group by root cause.

**Bottom line:** no auto-unblock bug to chase — sweep the 5 roots: skip/archive
four (59+10+5+5 = 79), requeue one (MoE, 6, after the readout's fixes).
