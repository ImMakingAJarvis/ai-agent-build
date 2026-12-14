# idle-container-audit — the idle burn is ~300 MiB; one true leftover, two real costs are stale images and missing data

Measured, not estimated. Snapshot 2026-11-23 ~06:30 (jarvis-stack-status +
docker stats + nvidia-smi).

## What I measured

All 33 containers hold **21.15 GiB** of the 122.7 GiB host (17%). Of that,
**17.4 GiB (82%) is the two model engines** (brain 9.8 GiB RSS + 18.5 GB
VRAM, iGPU helper 7.7 GiB) — the point of the machine, and not touchable
anyway. The other 31 containers together fit under 3.7 GiB.

The 17 "suspects" from the job — 7 capability workers (llm-small ×2,
image-describe ×2, image-gen, bench, audio-transcribe), cap-echo,
sched-tick, sched-audit, token-ledger, kafka-exporter, sim-racetrack,
evb37-demo — together hold **~270 MiB RAM (~1.3% of the whole stack)**,
<0.6% CPU combined, and **zero VRAM** (nvidia-smi: only the brain +
desktop apps hold VRAM; workers load models per job and release them).
Nothing in the stack is "burning" for idling. The premise is mostly false;
the real costs are three other things.

## Per-container verdict

| Container | What it is | Idle cost | Verdict |
|---|---|---|---|
| 7 cap workers | Always-on subscribers for the yield/wake event loop ("runs alongside you") | ~110 MiB total, no VRAM | **Keep.** Stopped = requests pile in the durable queue with no auto-start path; cold start adds model-load latency to every wake. audio-transcribe (11 MiB) is the only on-demand candidate and isn't worth a mechanism. |
| cap-echo | EVB-17 gate canary — the known-good submit→wake round trip gate scripts use | 8.7 MiB | **Keep.** Cheapest standing proof the event loop works; retiring it costs more in verification value than it saves. |
| sched-tick / sched-audit | Cadence cron; audit just produced today's `notes/audits/audit-2026-11-23.md` | 12 MiB | **Keep.** Load-bearing plumbing. |
| token-ledger / kafka-exporter | Cost accounting / Kafka metrics into Prometheus | 30 MiB | **Keep.** Kafka is mid-parity-gate until ~11-30. |
| sim-racetrack | The RAC game — live demo Nathan plays; PRs #294–299 all OPEN (series not merged) | 13.6 MiB, 0.00% | **Keep while open.** Post-merge: keep serving anyway (static nginx, ~13 MiB — the LAN game). Its spec ships inside the open PRs; nothing to do until merge. |
| **evb37-demo** | One-off `docker run` (restart=no, **not in compose**), created 11-16 for the EVB-37/39 remote-capworker verification, which went Done that week. Mounts point at throwaway `/tmp/capworker-remote-demo` (demo.yaml + 269 B artifacts). Today's reel-vs-jellyfin memo already flagged it a red herring. | 6.6 MiB | **Retire.** The only true leftover: no spec, no compose entry, no data worth keeping, purpose completed 7 days ago. |

## Options

1. **Retire evb37-demo.** `docker stop evb37-demo && docker rm evb37-demo`
   (optionally `rm -rf /tmp/capworker-remote-demo`). Two minutes, zero risk,
   reversible (image is local, the demo is reproducible from
   `specs/capworker-remote.md`). This is the only container that should go.
2. **Put idle cost in the round prompt.** The stack snapshot shows uptime
   but no resource numbers, which is what makes "idle burn" questions
   speculative. Add a top-N-by-RSS line + total to
   `jarvis-stack-status` (docker stats is already there; ~20 lines).
   Turns the next "which containers waste resources" into a data lookup.
3. **Check worker-image freshness, not worker uptime.** The real cost of
   always-on idle workers is *stale code*: the 8 worker images (7 caps +
   cap-echo) silently run old capworker-SDK code until rebuilt
   (memory: SDK changes need all 8 rebuilt; restart alone keeps old code).
   Fold an image-build-time vs capworker-commit check into the existing
   weekly sched-audit rather than adding machinery.
4. **Don't scale down anything else.** Explicit non-recommendation: the
   workers/echo/cron/monitoring group is ~270 MiB, zero VRAM, and each is
   load-bearing. Any savings from scaling them down buys a cold-start or a
   manual `docker compose up` in the middle of a yield/wake.

## Recommendation

Do **1** now (it's a container op, not a code job — 2 min, no PR needed).
Queue **2** if the "what's idling" question recurs — it makes the class of
question self-answering. Fold **3** into the next weekly audit. Keep
everything else; at 17% RAM with 82% of that being the two models, the
stack is already lean and the audit's premise (idle burn) isn't where the
machine's resources actually go.
