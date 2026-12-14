# moe-128k-readout — zero of 12 ladder points landed; six qwen points are falsely marked done

Think job 2026-11-23. The round prompt said the 12-point iGPU ladder (PR #281)
"has landed results on disk". It has not. Everything below is verified against
the store, the disk and the round transcripts.

## What is actually on disk

`~/.local/share/jarvis/bench/moe-128k/` holds:

- `_smoke-igpu/` (11-21 01:04) — the harness smoke test against the 3B iGPU
  endpoint: standard 3/3 runs (~13 gen tok/s), exercises 5/5 executed and
  graded (**2/5 passed** — expected of a 3B), needle 5/5 positions. Harness
  check only, not a ladder point.
- `qwen3.8-flash-next-100/`, `qwen3.8-flash-next-250/`, `glm5.3-flash-400/` —
  each contains **only a 3-line point.log** (EXIT-trap output): "POINT FAILED
  (exit 2)", "ENGINE RESTORE FAILED", "SUMMARY … FAILED point script exited 2".
  No `standard.json`/`exercises.json`/`needle.json`, no ft-serve.log, no point
  doc. The glm-400 transcript carries the preflight stderr verbatim:
  **"brain (:11434) is not up — unexpected state, refusing to start"**.
- The other nine points (qwen 400/200/150/300, glm 100/150/200/250/300) left
  **no directory at all** — the script never ran (it `mkdir -p`s before any
  preflight, so a run would leave a log).
- No `docs/benchmarks/moe-128k-*.md` point docs, no `moe-128k-suite-results.md`.
- `bench.db` in the parent dir is the **image-generation** store (Z-Image/FLUX),
  unrelated to the MoE ladder.

Job store (11-23 08:50): six qwen points `done` (11-22 02:40–04:26), glm-400
`failed` (11-22 04:47), glm-100…300 + `moe128k-summary` parked dep-blocked.
Plane items are **CTX-5…16**, not CTX-2…13 as the plan says (4 CTX items
pre-existed; true mapping in `ctx-refs.txt`), all in Backlog.

**0 of 12 points have data. Six job records are false.**

## How the false "done"s happened (two distinct failures)

1. **The 3B iGPU rounds never executed the script.** Four qwen transcripts
   (400/150/200/300) contain *no Bash tool_use at all* — the model narrates
   "I will execute the following command… please wait for the script to
   finish", the round ends `end_turn`, and the loop records exit 0 → `done`.
   The decomposition design ("the 3B makes a handful of tool calls") did not
   survive contact with a 30–90 min blocking job. The two that *did* run
   (100/250) hit the preflight exit 2 and were still closed `done` despite
   the brief's "finish 1 on FAILED". The glm-400 round autocompact-thrashed
   in the 32K window while babysitting (today's `parked-triage.md` caught this
   chain; it did not see the qwen side).
2. **The script's preflight has no retry.** All three executed runs died on
   one failed `curl :11434/api/tags` → exit 2 before stopping the brain (the
   engine container has been up continuously since 11-20, so the endpoint was
   transiently unreachable at preflight time; the exact cause is not
   recoverable from disk — the stderr never made it into point.log).

## What the ladder has actually proven for the gate

The brain-upgrade-gate table (`notes/ideas/brain-upgrade-gate.md`) has two
sides. **Brain side, half done:** speed (47.8 tok/s decode), needle PASS
@128K and VRAM (20.4 GB) are measured — but the **step-0 brain baseline
(86-check coding battery against :11434) has still never run**; the gate's
"≥ brain" coding row has no brain number. **Candidate side: zero.** The
ladder's per-point coding-battery pass rates, 128K needle retention and
tok/s-vs-cache tables are the candidate evidence, and none of it exists —
so the gate cannot be evaluated for any model, and the original CTX-1 ask
("install if it's a good coder") is blocked.

- **Surviving model/quant points: none.** The "done" statuses are false
  bookkeeping, not evidence.
- **Missing before the 27B swap decision: all 12 points plus the summary
  job.** The **400 MB point is the decisive one per model** — the plan stops
  there if 400 MB can't serve 128K (smaller points then can't work either).
  Context: Qwen3.8-Flash-Next is a ~128B MoE (UD-IQ4_XS, experts on NVMe)
  that already OOMed at 100/150 MB free even at *default* context and served
  only ~3–4.5K tokens at 250 MB (warmed, `qwen38-flash-next-vram-sweep-
  summary.md`); its 400 MB 128K point is the likeliest failure case. GLM-5.3
  flash (UD-IQ2_XXS, ~300 MB practical floor) may be the more promising
  gate candidate. Both models are fully on disk (3 + 4 shards verified).

## Options / next steps

1. **Run the step-0 brain baseline now** — local job, zero swap window:
   point the existing `bench/coding/` runners at :11434. Cheap, free, and
   completes the gate's brain side no matter what the ladder does.
2. **Fix the executor, then re-run.** Options, best first: (a) re-issue the
   point jobs with a brief that is *one blocking Bash call, full timeout,
   no log polling* (parked-triage's fix) — still fragile; (b) re-run the 12
   points as **sonnet** rounds (small jobs, the 11-20 correction's driver,
   superseded only by the decomposition); (c) detach: script under a
   oneshot/nohup, job only polls point.log for the SUMMARY line.
3. **Script hardening (small PR):** retry the preflight brain check ~3×/30 s;
   tee preflight stderr into point.log (today the only copy lived in a dead
   round's terminal); log `docker ps` container state at start.
4. **Job-store hygiene:** the six false `done` qwen jobs must be re-issued
   (or the chain re-created) before `moe128k-summary` can mean anything;
   correct the plan doc's CTX-2…13 → CTX-5…16 mapping in the same pass.
5. **Decision scope:** the 27B swap needs, at minimum, brain baseline + one
   model's 400 MB point (whichever serves 128K) + the summary's good-coder
   call. The full 12 points are for the optimal-cache-size question, not a
   prerequisite of the swap gate itself.

## Recommendation

Report the ladder as **0/12, not landed** — do not let the six `done` records
read as progress. Do #1 immediately (it is free and unblocks the gate's
brain side), then #2(b)+#3 and re-issue the chain with the false dones
corrected. The 27B swap decision stays open: today it has candidate evidence
for *no* model, and the brain's own coding-battery number — the thing every
"≥ brain" gate row compares against — is still unknown.
