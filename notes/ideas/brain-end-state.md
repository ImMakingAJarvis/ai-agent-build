# brain-end-state — the brain is now a MoE on Strata; write down where it stops moving

Think job, 2026-12-09/10. Three swaps in five days (dense Qwen3.8-27B on
llama.cpp → the Strata evaluation → Qwen4-35B-A3B on Strata+MTP, PR
#330/#331/#332) and no document says what the brain is *for*. This is the
destination note; it is deliberately **not** `brain-upgrade-gate.md` (the
one-time swap procedure), not `model-lineage-readout.md` (what shipped) and
not `moe-128k-readout.md` (the bench ladder).

## Where it actually is (checked this round, not from memory)

| Fact | Value | Source |
|---|---|---|
| Engine | `ghcr.io/niko1221/strata:0.2.29-cuda13`, container `jarvis-engine`, `127.0.0.1:11434` → internal 8080 | snapshot, `specs/engine.md` |
| Model | `qwen4-35b-a3b-ud-iq4_xs` (35B MoE, ~3B active), MTP drafting, **no vision** | snapshot, `specs/engine.md` |
| VRAM | 22.6 / 24.0 GB resident | snapshot |
| Context | 128K served; GGUF native is **1M** (`context_length=1048576`); KV q4_0, 32K resident, rest streamed to pinned host RAM | system.md 2026-12-10T00:34 |
| Ownership | **standalone container from `scripts/engine_cutover`, not compose-managed**; `docker-compose.yml`'s `engine:` still builds the old llama.cpp image | audit 2026-12-07 item 2 |
| Sustained benchmark | **none exists.** No `docs/benchmarks/*strata*`, no qwen4 ladder point | `ls docs/benchmarks` |
| Speed signal | `strata:last_decode_tok_s` = **346** right now — a last-sample gauge, not a measured sustained rate | prometheus query, this round |

So: the machine is running a brain that has never been bench-marked on the
ladder the previous three decisions were built on. That is the single most
important line in this note.

## The ladder — decided vs open

**Decided (do not reopen):**

1. *Non-MoE models stay off Strata.* Strata is a closed arch set
   (`KNOWN_ARCHS`: qwen4exp, qwen35moe, qwen3vl_moe, …); the dense `qwen35`
   GGUF is in neither set. The iGPU helper (:11435) and the call engine
   (:11436) stay llama.cpp. (PR #330, system.md 12-08T19:09.)
2. *MTP is on for MoE models.* Owner, 12-08: Strata+MTP for every MoE; the
   `--spec-type draft-mtp` route on llama.cpp was the near-term plan only
   while the brain was dense. That plan is now moot — the brain *is* MoE.
3. *128K context, not 1M.* Owner, 12-09: keep the tuned 128K default even
   after learning native support is 1M. Reason stands: 1M KV does not fit a
   24 GB card next to a 20 GB trunk.
4. *Cloud is opt-in; local is the default driver.* Unchanged by the swap.
5. *The engine is never stopped from inside a round.* Invariant 1, unchanged.

**Open (these are what "end state" has to answer):**

- **A. What capability bar must the brain clear, and who measures it?** The
  11-20 gate named three axes (coding battery ≥ brain, decode ≥ ~40 tok/s at
  300 MB free, clean 128K needle). All three were measured against the *dense
  27B*. There is no post-cutover baseline on any axis, so "is the new brain
  better?" is currently unanswerable — and `moe-128k-readout` already showed
  zero of twelve ladder points ever landed.
- **B. Vision.** The old brain's gap was "mmproj not loaded" (a one-flag fix,
  `brain-vision-gap.md`). The new one is `VISION=off` **in the Strata
  launcher** and the arch set has `qwen3vl_moe` — i.e. vision on the brain is
  now an engine-capability question, not a flag. Until it is answered, every
  image round still routes to the `image.describe` capability.
- **C. Who owns the container.** Compose vs `engine_cutover` is an unresolved
  fork with a live footgun: `docker compose up -d engine` silently replaces
  the Strata brain with the dense llama.cpp build. This also breaks the
  documented deploy rule ("for a compose service, `docker compose build &&
  up -d`") which every future engine change will read first.
- **D. Docs and briefs still describe the old brain.** Audit items 1, 3, 4, 6:
  `~/.claude/CLAUDE.md` (Machine state, Brain swap), `docs/local-brain.md`
  ("the only brain deployment"), `docs/brain-swap.md` (17.6 GB / 24.5 GB
  math), `scripts/jarvis-helper-context.md`. Every round prompt is generated
  from these, so the *stack's own model of itself* is wrong.
- **E. Lost differentiators.** Strata has no `/slots`, so slot save/restore
  (the S5.3 work) and the dashboard's active-slots panel are dead for the
  brain. Whether slot persistence comes back via Strata or is dropped is
  unrecorded.
- **F. Long-context behaviour at 128K on a MoE.** The 3B-active model has a
  different failure profile from the dense one (faster prefill, different
  needle-at-depth behaviour). `brain-toolcall-reliability` measured 0
  protocol failures / 2.9% execution failures rising ~3× as context fills —
  that curve was measured on the dense brain and has not been re-run.

## Conditions that would justify *another* swap

Write them down now so the next candidate is argued against a standard instead
of against the current model:

1. **A measured regression**, not a vibe: coding battery below the 12-10
   baseline, or sustained decode below the 12-10 baseline at the same free
   VRAM, on the same harness.
2. **A capability the brain must have and cannot get** by flag, config or
   capability-worker routing (vision is the live candidate — and it is
   cheaper to route it to `image.describe` than to swap).
3. **A hardware change** (a second GPU, more VRAM) that moves the
   dense-vs-MoE and 128K-vs-1M answers.
4. **A model class the arch set does not cover** and that beats qwen4exp on
   the battery.

Anything else is a *tuning* change (context, KV quant, drafting on/off,
parallel slots) and does not get a swap.

## Stop re-litigating

- "Should the brain be dense or MoE?" — MoE, decided 12-08/09, twice.
- "llama.cpp or Strata?" — Strata for the brain, llama.cpp for everything
  non-MoE. Both answers are in `docs/engine-choice.md`.
- "Can Strata run the dense GGUF?" — No. Closed arch set. Do not re-test.
- "Should we go to 1M context?" — No (12-09). Reopen only with a hardware
  change.
- "Is MTP worth it?" — It is on. The question is now *measured*, not debated:
  see option 1 below.

## Options / next steps (concrete)

1. **Baseline the live brain on the existing harness** (highest value, no new
   design). Run the `moe-128k-suite` standard + exercises + needle against
   `:11434` as it runs today, and write `docs/benchmarks/qwen4-35b-a3b-strata-128k.md`
   with sustained decode (not the last-sample gauge), prefill at depth, and
   the needle. Cost: one igpu/cpu-side run plus a brain-side bench; it also
   fixes the ladder that produced zero points.
2. **Re-run the tool-call reliability sweep on the new brain.** The same
   Python pass over brain transcripts, now against Strata rounds, gives the
   context-fill failure curve for the MoE. Cheap, read-only, and it is the
   axis the whole agent loop depends on.
3. **Resolve container ownership (C).** Either bring the Strata engine into
   compose (replace the `engine:` service, keep `engine_cutover` as the
   VRAM-aware swap tool) or delete/neutralise the compose block so nobody can
   clobber the live brain with `docker compose up -d engine`. One of the two
   must happen before the next engine change.
4. **Refresh the stack's self-model (D)** in one docs pass: `CLAUDE.md`
   machine state, `docs/local-brain.md`, `docs/brain-swap.md`, helper brief.
   The audit already lists the exact lines.
5. **Decide vision routing explicitly (B)** — keep `image.describe` as the
   permanent path (recommended; it costs no swap window and the worker is
   built), or evaluate `qwen3vl_moe` as a second brain-class model. Write the
   answer into `specs/engine.md` either way so the next round does not
   rediscover it.

## Recommendation

Do **1 → 2 → 3** in that order, and treat 4 as part of 3's PR.

Reasoning: every future brain decision (and every argument about whether to
swap again) is currently made without a measurement of the brain that is
actually running. The ladder exists, the harness exists, the gate criteria
exist — only the data point is missing, and `moe-128k-readout` showed the
ladder failing for operational reasons, not design reasons. Baseline first,
reliability curve second (it is the axis that decides whether the agent loop
can trust the brain at depth), container ownership third because it is the
one item that can *break the machine* rather than merely mislead it.

Leave vision (5) as a documented non-goal until 1-3 land: routing images to
`image.describe` already works and costs no window.