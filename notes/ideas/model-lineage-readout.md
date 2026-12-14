# model-lineage-readout — five model lines, one table, and the stale guaranteed channel

Written 2026-12-09 (think job). Distinct from `model-swap-knowledge-gap.md`
(what a swap would lose): this is the **shipped lineage** — what each of the
five lines that moved in the last two weeks actually is, where it lives, and
where the knowledge still hides.

## The lineage table

| Line | What it is | Weights | Binary / runtime | Decision that put it there |
|---|---|---|---|---|
| **Qwen3.8-27B** (retired brain) | dense 27B Q4_K_M, 128K ctx | `/opt/jarvis-engine/models/jarvis-brain.gguf` (+ `.bak.q6`, `.bak.q4`) | `/opt/jarvis-engine/bin/llama-server` (pinned b11815) | engine-choice 2026-10-22 (llama.cpp over vLLM: GGUF reuse, slot save/restore); retired 2026-12-08 by the Strata cutover — now the **rollback asset** |
| **qwen4-35b-a3b** (current brain model) | 35B MoE ~3B active, UD-IQ4_XS, native ctx 1M, no vision | bench copies `/home/agent/models/qwen4-35b-a3b/{UD-IQ4_XS,UD-Q4_K_M,Q8_0}`; **served pack `/mnt/ssd1t/strata-brain`** (~50 GB prepared) | via Strata (below) | QW4 bench chain 12-05→12-08 (pull→bench q4km→q8→summary→switch, sonnet driver, QW4 Plane project); plan doc `docs/benchmarks/qwen4-35b-a3b-plan.md` (PR #329 resolved its risk #1) |
| **Strata 0.2.29** (current engine) | `ghcr.io/niko1221/strata:0.2.29-cuda13`, MoE-only arch set, MTP drafter, Anthropic+OpenAI API, Bearer-key `/metrics` | (serves the pack above) | container `jarvis-engine` on :11434, launched by `scripts/engine_cutover` (gated, verified, auto-rollback) | PR #331 merged 12-09 after PR #330 evaluated Strata for the *dense* brain and rejected it (`KNOWN_ARCHS` has no `qwen35`) — Strata adopted **only** for the MoE. Settling: PR #335 open (DNS alias across the cutover) |
| **Qwen2.5-3B helper** | 3.4B Q4_K_M, 32K ctx, Vulkan iGPU, port :11435 | `/opt/jarvis-igpu/models/jarvis-igpu.gguf` | container `jarvis-engine-igpu` (compose `engine-igpu`) | stays the helper (docs/helper-model-options.md); its whole world is `scripts/jarvis-helper-context.md` + live snapshot |
| **Dory 4B** | Nemotron 4B, 4-loop recurrent; 3.56 t/s decode on iGPU → **not shipped** | `/opt/jarvis-igpu/models/dory-4b-q5_k_m.gguf` | **only** runs on the draft-PR llama.cpp build `/opt/jarvis-igpu/build-dory` (branch `dory-support`, head `1c3cdd2`; upstream PR #30306) | evaluated 2026-11-09 (docs/igpu-model-handler.md); dormant — gated entirely on that bespoke build surviving |

## Which jobs are gated on which line

- **Every `local` (brain) round, chat and voice replies** → Strata/qwen4 line.
  The cutover's `LOCAL_MODEL` rewrite (`~/.config/jarvis/local.env`) is a
  hard dependency: an engine swap that skips it breaks every round.
- **`review.local` driver** → same brain.
- **Photo swap window** → Strata must vacate the 4090 (photo needs ~12 GB
  free); `docs/brain-swap.md` and `jarvis-swap` were fixed for Strata
  (Bearer key in api_check, PR lineage #332).
- **`igpu` driver jobs** → Qwen2.5-3B helper only; context-guard thresholds
  (65/75/85% of 32K) are tuned to that window.
- **Dory** → nothing runs it; any future helper swap is gated on
  `build-dory` + PR #30306 landing upstream or the build being preserved.
- **27B line** → gates the *rollback path*: `engine_cutover` failure
  restores llama.cpp from `/opt/jarvis-engine`. Strata can never load the
  dense GGUF, so the two lines are strictly either/or on the 4090.

## Gotchas still living outside the spec

1. **Native ctx 1M vs served 128K** (GGUF `qwen4exp.context_length=1048576`;
   Strata serves `--max-context 131072`, kv-resident 32768 with KV streamed
   to pinned host RAM) — only in system.md (12-10 00:34). Matters because
   "just raise the context" is not a flag flip: the container is standalone
   (cutover-managed, not compose), so it needs recreation.
2. **Host-RAM budget**: engine loads ~39.5 GiB (16.25 GiB cudaHostRegister-
   pinned expert arena, 10.7 GiB PLE table, per-slot pinned K/V); GPU is
   flat-committed 23.0/24.0 GiB (~1 GiB free) — system.md 12-10 06:07 and
   the round-prompt "stable facts" disagree with `specs/engine.md`'s
   "~17–20 GB idle". One of the two is stale; nobody has reconciled them.
3. **Conversation spill ~1.2–1.3 GB/session on `/mnt/ssd1t`, no retention**
   — system.md only. A disk-growth failure mode with no spec entry.
4. **Dory's build provenance** (draft-PR build, `1c3cdd2`) is in memory +
   igpu-model-handler.md but the *fragility* (build dir is not reproducible,
   upstream PR unmerged) is nowhere in a spec.
5. **`/metrics` Bearer key needs uid 1001 to read the 0600 mount** — in
   system.md (12-10 00:19); spec covers the key but not the uid constraint.

## The real find: the guaranteed channel is stale

`docs/agent-claude.md` — installed to `~/.claude/CLAUDE.md`, i.e. **in every
round prompt of every model** — still says (line 118): "Brain: Qwen3.8-27B
Q4_K_M … llama.cpp in the `jarvis-engine` container … 128K ctx". Same for
`docs/local-brain.md` (whole doc describes the llama.cpp era). PR #331
updated `specs/engine.md`, monitoring and brain-swap, but not these two.
Result: this very round's prompt told me the brain is the 27B dense model
while the snapshot showed Strata/qwen4. Any round that trusts the prose over
the snapshot gets the wrong engine, wrong VRAM budget, wrong context
mechanics.

## Options / next steps

1. **Refresh the two stale docs in one small PR** (recommended): rewrite
   `docs/agent-claude.md` "Machine state" stable facts + `docs/local-brain.md`
   for Strata/qwen4, keeping the 27B paragraph as the rollback note. Cheap,
   removes the worst contradiction, no code risk. (Check first whether PR
   #335 or an open branch already touches them.)
2. **Promote gotchas 1–3, 5 into `specs/engine.md`** in the same PR (one
   paragraph each; the spec is the System-map source and already 90% current).
3. **Reconcile the VRAM number** (17–20 vs 23.0 flat-committed) with one
   `jarvis-stack-status --json` reading, and write the winner into both
   spec and agent-claude.md.
4. **Dory preservation decision for Nathan**: keep `/opt/jarvis-igpu/build-dory`
   as-is (fragile), or drop the line until PR #30306 merges. Not urgent —
   nothing is gated on Dory today.

## Recommendation

Do option 1+2+3 as a single docs PR (call it "model-lineage refresh"):
it is the only item where stale knowledge is actively misleading every
round, and the fix is text-only. Option 4 is a question for the 08:00
digest, not work.

## Related notes (same-day think jobs — read together, do not duplicate)

- `brain-end-state.md` — same staleness found from the design side (its
  item D: "four docs + the helper brief still describe the old brain");
  it also flags that the compose `engine` block still builds the old
  dense image, so `docker compose up -d engine` would clobber the live
  Strata brain. Its recommendation folds the docs refresh into the
  container-ownership PR — prefer that over a standalone refresh PR.
- `engine-behavior-budget.md` — has the measured numbers behind gotcha 2
  (23.03 GiB flat-committed, 39.5 GiB host loads, spill growth) and
  recommends the same spec/CLAUDE drift pass.