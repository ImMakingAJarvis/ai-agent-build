# driver-matrix — measured class × driver table, and the routing rule enqueue should encode

Think job 2026-12-05. Consolidates `driver-routing-audit`, `igpu-offload-ideas`,
`modal-brain-policy` and `brain-upgrade-gate` into one table. Sources: `jobs.jsonl`
round log (257K events, 2026-10-21→12-05), job store (952 jobs),
`context-window.log` (5,739 per-tool-call checks, ~2 days), token-ledger
`state.json` (all-time), `docs/benchmarks/qwen38-27b-q4-128k-256k.md`,
`docs/modal-smarter-ai.md` (PR #286), review-flow history. Organic = excluding
"restarted by owner" events (the dominant "failure" class: 654 of 779 brain ones).

## Driver baseline (measured)

| Driver | Ctx (effective) | Speed | Cost / round | Organic success (n) | Round size, peak med | Capability walls |
|---|---|---|---|---|---|---|
| **local** Qwen3.8-27B Q4, :11434 | 128K, but **peaks at 97K (76 %)** — effective headroom ~30–60K | 47.8 tok/s decode, 2,284 prefill | 0.105 kWh med ≈ **1¢** (0.27 kWh avg ≈ 3.5¢) | **91.2 %** (1,966; med 17 m, p90 60 m, max 24 h) | 97K/128K | no vision (no mmproj → 500 mid-round), no free-VRAM work, no cloud; 2 slots |
| **igpu** Qwen2.5-3B Q4, :11435 | 32K, **pegged at 32K/32K (100 %)** in the 2 measured rounds | 13.2 tok/s decode, ~115 prefill | 0.006 kWh med ≈ free | **29.7 %** (39) — 7 in 10 agent rounds fail | 32K/32K | no vision, no tool-heavy agent work; always-on (survives swap) |
| **sonnet** claude-sonnet-5-5 | 200K | 3.4× brain on finished rounds (med 5 m vs 17 m) | ~**$2–10** (est. from round-size log × $3/$15 per MTok, cache reads 10 %; not metered) | **87.8 %** (309; p90 22 m) | 44K = 22 % of window | cloud; key live (200, tested 12-05) |
| **planner** claude-opus-5-5 | 200K | ≈ sonnet class | premium per-token, not metered here | unmeasured — 0 job rounds; REV queue build never ran | — | cloud; docs/planning reviews only |
| **fable** claude-fable-5-1 | 200K | — | premium | only after `!review-release` | — | cloud; release-gate reviews only |
| **modal** A100-80GB, $2.50/h | 64–128K for 70B Q4 / 80B-A3B | ~40 tok/s (bandwidth estimate) | $30 ≈ **12 h/mo** (verified 11-21) | never run | — | only where local can't fit (size/ctx) |
| **photo** executor (code, no model) | — | med 0.4 m | 1 mWh | **100 %** (20) | — | runs as code in the swap window |

Ledger scale (all-time): brain 73.8M prefill / 31.4M generated / 1.82B cache
reads (96 % of prompt side = cache); iGPU 1.2M prefill / 108K generated —
the helper is ~1.6 % of brain prefill. **Per-job token attribution does not
exist** (ledger is engine-global; job-store token columns dead), so cloud
$/round is round-size × pricing, not a metered number.

## Class × driver verdicts

| Class (spec counts) | local | igpu | sonnet | planner/fable | modal | Rule |
|---|---|---|---|---|---|---|
| **build** (351 / 49) | **default** | ✗ 30 % organic | ○ when window-bound | — | ○ epic > 96K ctx | local unless a wall says otherwise |
| **fix** (138 / 20 / 2) | **default** | ○ read-only triage | ○ | — | — | local |
| **think / triage** (251) | **default** | **offload target** (reads → short verdicts, via `llm.small` on :11435 — placement missing) | ○ | — | — | brain reads a ≤200-line table |
| **chat** (309 sonnet rounds) | ○ owner-pick at checkpoints | ✗ | **default (cloud path)** | — | — | checkpoint choice |
| **vision jobs** | **✗ dies 500, 5 jobs unrecovered** | ✗ | **only capable default** | ○ | — | **gate at enqueue** |
| **photo** (20) | — | — | — | — | — | code executor in swap window, no model |
| **review** | ○ fallback (15 m / 83 lines / 0.035 kWh — the only review ever measured) | ✗ | **code PRs (default)** | docs/plan PRs; fable release-only | cross-model fallback if key dies | sonnet first |
| **voice** (69K log events) | ✗ too slow for interactive | ✗ | **in production** (claude-sonnet-5-5; moshi down 12-05) | — | — | sonnet |
| **stuck epics / long plans** | ○ works, 24 h max round | ✗ | **worth it ($2–10/round)** | ○ | **when 128K insufficient** | sonnet first, modal for size |
| **bench / caps** | — | ○ `bench.run`, `llm.small` | — | — | — | per capability catalog |

## The routing rule (what the four sibling notes should all encode)

Route by **capability wall**, not by class default:

1. **Default local.** Enqueue checks the job against each driver's walls:
   vision/free-VRAM → not local (brain has no mmproj; photo work is code in
   the swap window); expected ctx > ~90K → not local (peaks already at 76 %
   of the window — the binding constraint on local rounds is the window, not
   the ~1¢ power bill).
2. **iGPU is a reader, not a worker.** Offload reads → short structured
   output (triage fan-out, `llm.small` igpu placement). Never tool-heavy
   agent rounds: 70 % organic failure makes it the most expensive lane per
   *successful* round in the fleet, despite ~0 power.
3. **Engine wall → requeue once on a capable driver**, never same-driver
   retry: 60 of 64 recovered failures stayed on-driver; all 4 cross-driver
   recoveries in 6 weeks were manual, and 66 jobs sit stuck in `failed`.
4. **Premium is opt-in.** sonnet is the default "bigger brain" ($2–10/round,
   3.4× faster, ~equal reliability); planner for docs/plans; fable
   release-gated; modal only where the job doesn't fit local (12 h/mo,
   $30 — never beats local at the same job).

## Options / next steps

1. **Capability gate at enqueue** (audit option 1): refuse or auto-remap
   vision/VRAM-bound jobs with a note. Kills the only wall invisible at
   dispatch (5 dead jobs, ~2.4 h) and the unrecognized_model class.
2. **`llm.small` igpu placement** on :11435 (offload gap): makes triage/
   think offload a one-line submit; measure the 3B's verdict quality on the
   87-job parked set before trusting it.
3. **Per-round token attribution**: write input/output tokens to
   `state.json` at finish (ledger lever 2) — turns cloud $/round from an
   estimate into a metered column of this matrix.
4. **5–10 real sonnet reviews** (key is live now) to produce the first
   cross-model review quality numbers; the whole cloud-review row is unmeasured.
5. **Re-measure after the upgrade gate runs** — a MoE swap rewrites the
   local row (~2× decode, 64–96K ctx), which changes the sonnet crossover.

**Recommendation:** make options 1 + 3 real jobs (they fix the two failure
classes that currently park jobs forever), keep the rule as the enqueue
policy, and treat option 2 as the first iGPU offload experiment.
