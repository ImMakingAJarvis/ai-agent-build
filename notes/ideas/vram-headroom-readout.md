# vram-headroom-readout — measured 4090 headroom: 4.5 GB idle, ~1.7 GB at conversation peak; the upgrade gate's "64–96K ctx" math does not survive contact with the measured overhead

Think job, 2026-11-23. Data: `nvidia_gpu_mem_used_mb` from the custom
nvidia-exporter (jarvis-nvidia-exporter:3001, 15 s scrape) in Prometheus,
cross-referenced against `~/.local/state/jarvis/swap.log` (3,949 lines),
`resourced.log`, and the two policy notes (`game-gpu-coexistence.md`,
`brain-upgrade-gate.md`).

## How much history is actually queryable

**~27 days, not 180.** The 180 d retention setting is real, but the
queryable series start **2026-10-28 02:23 UTC** (old container name
`nvidia-exporter:3001`) and **2026-10-29 22:23 UTC** (current name
`jarvis-nvidia-exporter:3001`), with a 1 h gap between the names. The
Prometheus *container* restart 36 h ago did not lose data (volume
persisted); the exporter series themselves predate it. Everything below
is from 2026-10-29 → 2026-11-23 (36,081 points at 60 s, verified at 15 s
for the event windows).

## Measured idle margin (the "~6 GB" claim is stale)

Current config (since 11-20): floor **20,088 MB** (19.6 GiB) → **4,476 MB
(4.4 GB) free** — exactly what `jarvis-swap status` reports live. The
CLAUDE.md stable fact ("~18.5 GB at idle → ~6 GB free") is **1.6 GB too
optimistic**. The floor has drifted, not been stable:

| period | brain-up floor | notes |
|---|---|---|
| 10-30 → 11-05 | ~21.4–21.6 GB | old config |
| 11-06 → 11-12 | ~20.2–20.3 GB | |
| 11-13 (one day) | ~17.6 GB | transient config day |
| 11-14 → 11-18 | ~19.5 GB | |
| 11-20 → now | ~20.1 GB | current |

Conversation percentiles (brain-up samples): p90 21.6 GB → 2.9 GB free;
p99 22.8 GB → 1.7 GB free. Absolute max **24,061 MB (0.5 GB free)** on
10-31 under the old config; recent (11-19) max 22.3 GB → 2.2 GB free.
The "1.5–2.7 GB free in conversation" claim holds for the tail; the
**worst measured conversation leaves 0.5 GB**.

## Observed peaks by class (measured, with log corroboration)

- **Conversation:** 2.2–5.2 GB of KV growth above the floor in real
  rounds (11-13: +5.2 GB; 11-19: +2.8 GB) ≈ 25–50 KB/token at 60–130K
  token sessions — the gate note's ~48 KB/token q4_0 KV estimate is in
  the right range.
- **Photo/art:** the only measured generation window (11-13 23:44 UTC,
  `for=image.generate`) shows the art service loading **z-image-turbo at
  5.1–6.4 GB** — not the ~12 GB the swap policy assumes (it waits for
  12,500 MB free, 2× the actual need). There is a **30–45 s transient to
  23.5 GB** while the brain's VRAM is still draining and art is loading
  simultaneously.
- **Game:** two measured *successful* yields (11-19 00:34 and 16:01
  PST): brain out within 28–60 s of game start, down 13.7 / 24.4 min,
  game VRAM **1.5–3.4 GB total**, brain back 5–7 s after game end, API
  check PASSED. Three *failed* (pre-fix) sessions (11-13, 11-18,
  11-19 14:39–14:48) show the brain flat at 17.6–20.7 GB the whole game
  with **no game VRAM appearing at all** — the games never allocated
  (the documented "black stream" incidents), i.e. they could not fit
  into the ~4.5 GB the brain left.

## Policy math vs the measurements

**Game-gpu-coexistence yield policy — holds, and is now the only thing
that works.** Brain 20.1 GB + any real game > 24.5 GB, so coexistence is
impossible and yielding is correct. Post-round-cut-fix, every game
session in the data yielded within a minute; pre-fix, none did. The
games actually played are light (<3.4 GB), so "the game wants all the
VRAM" is untested — but the failure mode observed (game gets nothing →
black stream) is exactly what the policy prevents. The 4 h maintenance
window is a long leash for 14-minute games; harmless, but worth knowing.

**Brain-upgrade-gate — the VRAM row does not hold.** The gate's math:
24.5 − 20.5 GB (35B-A3B Q4_K_M weights) ≈ 4 GB for "KV + overhead" →
80–90K max, "64–96K realistic". But the measured current brain carries
**3.7 GB of non-weight overhead at idle** (floor 20.09 GB − 15.3 GiB
weights) *before any conversation KV*, plus 2.2–5.2 GB of conversation
KV. For the candidate: 20.5 + 3.7 = 24.2 GB **idle** — leaving 0.3 GB
for conversation (~6K tokens). 64–96K ctx needs another 3–4.6 GB →
27–29 GB total: **infeasible on this card**. Even 32K ctx (~1.5 GB)
exceeds 24.5 GB. The swap is only feasible at ~16K ctx or with the
overhead cut (single slot, smaller ctx reservation) — which defeats the
point of keeping 128K rounds. Consequences:
- Option 3 (swap to 35B-A3B @64–96K) of the gate note should be struck;
  the gate's quality battery would be testing a model that cannot run
  the brain's workload shape.
- Option 5 (**LFM2.5-24B-A2B @128K, ~14 GB weights**) now looks like the
  only upgrade path that fits the measured pattern: 14 + 3.7 + 5 ≈ 22.7
  GB → ~1.8 GB free at conversation peak.
- The gate's own "≤ 22.5 GB (≥ 2 GB free for alongside-GPU users)"
  criterion is **already violated by the current brain** at peaks
  (measured 22.8 GB p99 / 24.06 GB max). No alongside-GPU worker was
  observed on the 4090 in the 27-day window (only brain/art/game), so
  the "2 GB for llm.small/image.describe in free VRAM" capability
  placement is currently unexercised — and would fail in a long round.

**Photo-window math — the 12 GB premise is stale.** z-image-turbo
measured 5.1–6.4 GB. The window is still mandatory (20.1 + 6.4 > 24.5),
but the 12,500 MB free threshold is 2× the need, and the bigger cost is
elsewhere: the 11-07/11-09 photo windows sat **4 hours at the 2 GB
baseline with zero generation** (brain down, GPU idle; one window had to
be force-closed as "stuck"). Measured waste: hours of brain downtime per
window that produced nothing.

## Options

1. **Correct the stale numbers in the docs that make decisions off
   them**: CLAUDE.md stable facts (18.5 GB/6 GB → 20.1 GB/4.4 GB),
   `brain-upgrade-gate.md` VRAM row + strike option 3 / re-rank option
   5, and the swap policy's 12 GB premise (measured 5–6.4 GB for
   z-image-turbo). Cheap, and it changes which upgrade is worth
   benchmarking.
2. **Shrink the photo-window idle cost**: close (or shorten) the window
   when art/bench are idle N minutes instead of holding 4 h; the
   bracket itself is ~2 min, so re-opening is cheap. Cuts the measured
   4-hour brain-dead stretches.
3. **Tighten the art/brain overlap transient** (23.5 GB spike at
   window open): load the art model only after VRAM-drained is
   confirmed, or accept it — it never OOM'd in the data.
4. **Keep a Prometheus alert at 23.5 GB** (0.5 GB headroom) so the next
   config change that pushes the floor up is caught, not discovered in a
   readout. The floor moved 5× in 27 days without notice.
5. **Bench LFM2.5-24B-A2B @128K** (gate option 5) — the only upgrade
   candidate that fits the measured headroom; the 35B-A3B is ruled out
   by the card, not by quality.

## Recommendation

Do #1 (doc corrections) — it is the load-bearing change, because the
upgrade-gate note is actively steering toward a model the measured data
says cannot run here. Then #2 (idle-close for photo windows), which
removes the largest measured waste (4 h of dead brain with an idle
GPU). #5 becomes the real upgrade decision for Nathan once the gate
note is corrected: bench LFM2.5-24B-A2B, not 35B-A3B.
