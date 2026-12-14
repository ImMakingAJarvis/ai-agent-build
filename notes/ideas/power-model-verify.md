# power-model-verify — the power-economics headlines survive, but its composition is wrong: the GPU is overcounted 53 W, an AMD card is missing entirely, and the errors cancel

Re-measured 2026-11-26/27. Method: 15 s `nvidia-smi` burst during a tool
call (genuinely idle — the brain does not generate while a tool runs),
Prometheus `nvidia_gpu_power_w` 7d/30d percentiles + a night range joined
with VRAM, `node_hwmon_power_watt` (CPU socket), sysfs
`hwmon9/amdgpu power1_input` (AMD card), and a CPU model check.

## What I measured

| State | Watts | Evidence |
|---|---|---|
| GPU, no model (brain down) | ~10–12 | 30d min 10.1 W at 2026-11-04 22:25 UTC (MOE incident window), VRAM 2.7 GB |
| GPU, resident, deep idle (between rounds) | 16–18 | 7d min 13.4, p05 16.1, avg of sub-30 W samples 17.7; VRAM stays 18–20 GB while <30 W (30d avg 18.1 GB); night floor 14.8 W at 20089 MiB |
| GPU, in-round pause (between tool calls) | ~59, stable 10+ s at 3–4% util | live 15 s burst: 345 W tail → 58.7–59.0 W |
| GPU, generating | avg 352 (7d, >150 W samples), p95 368, max 446–450 (hits the 450 W cap) | Prometheus 7d/30d |
| CPU socket (Ryzen 7 7800X3D) | avg 30 (7d 29.7, max 65.4, night 32.2) | node_hwmon power1 |
| AMD "iGPU" card (3B Vulkan helper) | 26.6 (live) | sysfs hwmon9/amdgpu — **not in Prometheus** (chip absent from `node_hwmon_chip_names`) |
| Rest (128 GB DDR5, 3×NVMe, mobo, PSU) | ~45–60 est. | no wall sensor |

## What the model gets wrong

1. **GPU idle 71 W (inherited from `docs/gpu-power-measurements.md`) is
   ~53 W high.** The doc measured Ollama + qwen3.6 (23.4 GB) on 2026-10-21;
   the stack is now llama.cpp + Qwen3.8-27B (20.1 GB). The doc's own
   "loaded idle" 71.4 W was a warm-up transient — it records the model
   unloading within seconds, so its "idle" window sat right after a load.
   The true resident floor is 16–18 W; the 59 W state is the in-round
   ramp-down, not the 24/7 state.
2. **"+14 W warm cost" (doc: $14.30/yr @ $0.12) is really +5–6 W**
   (resident floor ~17 W vs no-model floor ~11 W) ≈ $5/yr. The doc's
   keep-resident conclusion stands, but on latency grounds (8.6 s cold
   load), not the power grounds it cites.
3. **The doc's 57.8 W "no model" baseline is stale** — the no-model floor
   is 10–12 W now. October's baseline was taken while other workloads
   (render era) shared the 4090.
4. **The model misses ~27 W of 24/7 draw.** The CPU is a 7800X3D — it has
   no iGPU — so the amdgpu sensor (26.6 W, the card running the 3B helper)
   is a separate rail, not inside the CPU socket reading. It is invisible
   in Prometheus and was never in the power-economics table.
5. **CPU idle 20 W → measured 30 W** (~10 W under).

## Why the headlines survive anyway

| Model claim | Recomputed | Verdict |
|---|---|---|
| Whole-box idle 130 W | 18+30+27+~50 ≈ **125 W** (band 105–145) | ✓ in band — but every component is wrong; the errors cancel (GPU −53, CPU +10, AMD +27, rest +10). Its "independent convergence" with the render note's 0.13 kW was coincidence. |
| Idle 24/7: 94.9 kWh, $12.3/mo | 91 kWh → **$11.9 @ $0.13** | ✓ |
| Idle night: 1.2 kWh (~$0.15) | ~1.1 kWh ≈ **$0.15** | ✓ |
| Think night: ~4.0 kWh, marginal 2.8 kWh/$0.36 | ~4.2 kWh/$0.55; marginal ~3.2 kWh ≈ **$0.41** | ~10–15% low |
| Month as it actually runs: $22–25 | 7d pace: 278 W avg box → ~**$26/mo** (busy week: GPU >150 W 50% of the time) | ✓ for a mixed month; slightly low for a busy one |
| Heat claim (all draw → heat; think night ≈ 9,500 BTU ≈ 1.9 h of a 1500 W heater) | marginal ≈ 3.2 kWh ≈ 11,000 BTU ≈ 2.1 h | ✓ physics and magnitude |
| Load side (doc 411.9 W / 348 W one-sample) | 7d generation avg 352 W, max at the 450 W cap | ✓ |

## Options / next steps

1. **Doc addendum (no code).** Correct
   `docs/gpu-power-measurements.md` with the llama.cpp-era table above and
   the +5–6 W warm overhead; mark the Ollama-era numbers as from a dead
   stack. Its recommendation (keep resident) stays, for latency reasons.
2. **Set the rate envs (5 min, no code — power-economics option 1, still
   unaddressed; `agent.env` has no POWER vars, verified).** Add
   `JARVIS_POWER_RATE=0.13` (real bill rate still unconfirmed) and
   `JARVIS_POWER_SYSTEM_W≈105` (CPU 30 + AMD 27 + rest ~50 — the old note's
   60 predates the AMD card finding), restart agent-run. Every job's
   `power_cost` is $0 today.
3. **Export the AMD card to Prometheus (small job).** node-exporter does
   not pick up hwmon9/amdgpu (check driver hwmon export vs collector
   config) — until then ~27 W of 24/7 draw is invisible to the bill model
   and to per-job cost alike.
4. **One night of wall-metering ($20)** to replace the 45–60 W "rest"
   estimate and confirm the AMD card's rail. Optional — only matters at
   ±$3/mo.
5. **Don't change the think schedule on cost grounds.** Every number moved
   ≤15%, all in the trivial bucket; the winter heat offset still holds
   (thinking is free in winter, ~$0.41 of pure waste heat per summer night).

## Recommendation

Do **1 and 2 now** (~15 min: doc addendum + two env vars), queue **3** as
a small job when convenient, skip **4** unless a bill question resurfaces.
No prior decision changes: idle box ≈ $12/mo, think night ≈ $0.40
marginal, render 24/7 ≈ $47/mo — the power-economics note's conclusions
all survive their own re-measurement; only its component table does not.
