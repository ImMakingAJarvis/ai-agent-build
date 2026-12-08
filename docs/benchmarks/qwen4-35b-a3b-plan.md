# Qwen4 35B-A3B — quant bench + brain decision, plan

Job `chat-1796445578-80df` (2026-12-04, Nathan via Discord): *Qwen 4 35B
just dropped — benchmark some quantizations (MoE, so maybe full scale?),
pick the best, maybe switch. Make all the tasks, schedule the work.*

Plane project: [QW4](http://111.1.2.222:8088/jarvis/browse/QW4-1) — one
item per task below (QW4-2 … QW4-6 — QW4-1 is the project epic item), chained the same order.

## Model facts (verified 2026-12-04)

- `Qwen/Qwen4-35B-A3B` on HF: MoE, 35B total / 3B active — the successor
  shape to Qwen3-30B-A3B (docs/moe-benchmark.md reference: that model did
  ~212 tok/s gen fully on the 4090).
- GGUFs: `unsloth/Qwen4-35B-A3B-GGUF` (same source as the current brain's
  Qwen3.8-27B-UD-Q4_K_M). **GGUF arch is `qwen4exp`** (verified from the
  shard header): the same family as Qwen3.8-Flash-Next, which FreeToken
  0.2.1 already registers (`Qwen4ExpGGUFForCausalLM` in
  `python/freetoken/models/register.py`). AOT kernel miss would fall back
  to JIT (nvcc is present) — the first point is the real smoke test.
- Quant sizes (HF, two shards each unless noted):

  | Quant | Size |
  |---|---|
  | UD-Q4_K_M | 35.2 GB |
  | Q8_0 | 60.0 GB |
  | BF16 | 112.8 GB (3 shards) |

## Why this quant set (and not "full scale")

The 4090 has 24.5 GB VRAM; the box has 122.7 GB RAM and ~175 GB free disk
(with the two old MoE pulls, 188 GB, already on it). MoE decode is
bandwidth-bound on the *active* weights, so the lever is how much of the
model sits in VRAM vs RAM, and the quant decides bytes per token:

- **BF16 does not fit.** 112.8 GB of weights > 122.7 GB RAM once the KV
  cache and the OS are in, and 35.2 + 60.0 + 112.8 = 208 GB > 175 GB free
  disk. Full scale is off the table on this machine.
- **Q8_0 is the practical "full" point**: 60 GB RAM-resident experts
  leave ~60 GB headroom, and Q8_0 is near-lossless, so the BF16 delta is
  small for ~2x the memory traffic.
- **UD-Q4_K_M** is the brain-class quant (same family as today's
  brain's) — the speed/VRAM-headroom end of the Pareto line.
- If the summary wants a middle point (Q5_K_M / Q6_K, ~40–45 GB), disk
  has ~80 GB free after this set: queue a third point then, don't pull it
  up front.

## The bench

Same suite as the MoE 128K context suite
(`docs/benchmarks/moe-128k-suite-plan.md`): `ft serve` on :11436,
128K context, **300 MB free-VRAM target** (the practical floor learned
from the GLM sweep), three components — standard 3-run sweep, coding
battery (86 checks), 128K needle. One self-contained point per quant:

Serve strategy: the QW4 slugs run the offload strategy
(`--moe-strategy offload --moe-cache-auto --ple-backend pinned
--embed-weights host`, per the Opus analysis 2026-12-06, mail corr
q4-vram-4386); the point script applies it to the `qwen4-35b-*` slugs
only — all other slugs keep `--moe-strategy hybrid --moe-cache-auto`.

```
scripts/moe-128k-point.sh qwen4-35b-q4km 300   # UD-Q4_K_M
scripts/moe-128k-point.sh qwen4-35b-q8  300   # Q8_0
```

The script stops the brain (compose `engine`), runs the suite, writes
`docs/benchmarks/moe-128k-<slug>-300mb.md`, restores + verifies the brain
and iGPU helper, prints a `SUMMARY` line. Installed copy:
`/usr/local/lib/jarvis/moe-128k-point.sh` (the repo copy is synced in
this PR; the points run the installed one, so they don't depend on this
PR merging).

## Tasks (chained; stop-on-failure)

| Job | Plane | Driver | Work |
|---|---|---|---|
| `qwen4-pull` | QW4-2 | igpu (effort off) | `huggingface_hub.snapshot_download` UD-Q4_K_M + Q8_0 → `/home/agent/models/qwen4-35b-a3b/`, verify shard sizes (35.2 / 60.0 GB). No model load — that needs the brain stopped. |
| `qwen4-bench-q4km` | QW4-3 | igpu (effort off) | point script, slug `qwen4-35b-q4km`, 300 MB |
| `qwen4-bench-q8` | QW4-4 | igpu (effort off) | point script, slug `qwen4-35b-q8`, 300 MB |
| `qwen4-summary` | QW4-5 | local | summary doc + dashboard section + the decision (below) |
| `qwen4-switch` | QW4-6 | sonnet (effort medium) | the brain switch — **only if the decision says switch** (reads the summary doc first; otherwise comments and finishes). Sonnet, not igpu: it is a judgment task (llama.cpp rebuild or the ft :11436 path), beyond the slim 3B round |

GPU points run as igpu rounds on purpose (driver correction #2 of the
128K suite): the 3B runs a handful of tool calls around one script, and
an igpu round may stop the brain (watchdog re-arms it). The pull job
needs no GPU.

## The decision (summary job)

Evidence: the two point docs + the JSONs in
`~/.local/share/jarvis/bench/moe-128k/`, against the current brain
(Qwen3.8-27B dense Q4_K_M, ~48 tok/s decode, docs/local-brain.md) and the
Ollama MoE reference (212 tok/s).

Gate for "switch the brain": coding battery at or above the brain's
level, decode ≥ ~40 tok/s at 300 MB free, 128K needle clean. Secondary
option: keep the brain and register Qwen4 as the MoE **planner** on
:11436 (the `qwen3.8-flash-next` pattern). Neither: record why.

## The switch (only if the decision says so)

Risks found up front (2026-12-04):

1. **The brain's pinned llama.cpp (b11815) does not know `qwen4exp`**
   (`strings` on `/opt/jarvis-engine/bin/llama-server` has no such arch).
   Path A: rebuild the pinned binary (scripts/install_engine.sh flow)
   from a llama.cpp that registers qwen4exp, swap in, re-test. Path B:
   serve the winner via `ft serve` (the proven QW4 path) and point the
   agent config at :11436, leaving the llama.cpp brain for rollback.
   The switch round picks after a throwaway-container load test with the
   current engine image — never straight into the real brain.
2. Multi-shard GGUF: the engine mounts `/opt/jarvis-engine` read-only, so
   the winner quant directory is copied under
   `/opt/jarvis-engine/models/qwen4-35b-a3b/` and `-m` points at shard 1
   (llama.cpp auto-loads sibling shards by name).
3. Rollback: today's brain kept as
   `/opt/jarvis-engine/models/jarvis-brain.gguf.bak-qwen38-27b`, compose
   command change reverted by git, `docker compose up -d engine`, verify
   `:11434` answers + a short chat round-trip.

After a successful switch: delete the non-winning quant dirs (frees
~35–60 GB), flip the registry entry `enabled: true`, update
docs/local-brain.md "Models and why", spec `specs/engine.md` if the
command line changes.

## Safety (from the suite, repeated because it was learned hard)

- Brain stopped **only inside** a point/switch round (igpu driver);
  restored + verified before the round ends; the watchdog maintenance
  window (4 h in the point script) is the backstop.
- `ft serve` killed by PID only; check `nvidia-smi` for orphan workers.
- :11435 (iGPU helper) is never touched. One point at a time.
- No two points at once; the script refuses if :11436 already answers.
