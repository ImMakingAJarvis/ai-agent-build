# ram-budget — swap is 8/8G full and the unaccounted ~30G is the desktop (firefox 22G + buggy resources app 7G), not the stack

Think job `think-ram-budget`, 2026-12-05. Measured with `free`/`ps`/
`docker stats`/`/proc/meminfo`, not estimated. 122.7 GiB host, ~60 GiB
non-available. The job's premise (docker workers / Plane / HA / bench own
the rest) is off — those are tiny. The unaccounted ~30 GiB is the GNOME
**desktop**: firefox (22 GiB, 30 days up) and the `net.nokyan.Resources`
flatpak (7 GiB, the busy-poll bug the cpu-load-audit flagged 2026-11-21,
still alive). Swap is exhausted (8/8 GiB), so the 62 GiB "available" is
almost all reclaimable page cache, not a headroom margin.

## What owns the ~60G (measured, host ps RSS + /proc/meminfo)

| Class | PID | RSS | What it is |
|---|---|---|---|
| firefox | 33511 | 21.6G | single **30-day** process; `oom_score_adj=+100` (deliberate OOM sacrifice); leak candidate |
| llama-server (brain) | 1321583 | 7.8G | `jarvis-engine`; model in VRAM, this is KV cache + buffers; **`oom_adj=0` UNPROTECTED**; serving this conversation |
| llama-server (iGPU helper) | 1756184 | 7.2G | `jarvis-engine-igpu`, the fallback brain; **`oom_adj=0` UNPROTECTED** |
| resources + resources-proce | 24051+24080 | 7.3G | `net.nokyan.Resources` flatpak busy-poll bug; 14 days up; grew 2.1→7.3G since the cpu audit; `oom_adj=+100` |
| plane-bridge | 1334958 | 2.6G | Go bridge, 13 days; possible heap retention |
| cursor (3 procs) | 282033… | 1.2G | Nathan's editor + background agent |
| python (memory_service + voice_service) | 410849/1692648 | 1.0G | expected services, fine |
| java (bitnami) | 2089327 | 0.93G | `-Xmx1g`, 13 days, at its cap (stable, not a leak) |
| mount.ntfs-3g | 1177 | 0.34G | ro backup-mount FUSE cache (`/mnt/windows`, `/mnt/win-backup`) |
| desktop session (gnome-shell, sunshine, beam, journal, claude, dockerd, jellyfin, …) | | ~4.5G | normal |

Not owners: **page cache** — 31G `Cached` + 3G `Buffers` + 3.7G
`SReclaimable` ≈ **38 GiB, reclaimable, the real cushion**; and **~8 GiB
in swap, full** (`SwapCached` only 134 MiB = mostly cold pages).

The non-engine jarvis containers total only **~3 GiB** (kafka 0.96G, voice
0.5G, memory 0.48G, everything else <200M). Plane and HA live on other
boxes (111.1.2.222 / 111.1.2.200); here only the `plane-bridge` +
`jarvis-ha` bridge run (2.6G + 0.02G). So: **the desktop owns ~30 GiB,
the two engines ~15 GiB, the rest of the stack ~3 GiB.** The stack is not
the RAM problem.

## What breaks first in a low-RAM event

1. **Reclaimable page cache (~38 GiB)** — dropped first, silent, no user
   impact. This is the cushion.
2. **Swap (already 8/8G full)** — any new anonymous page beyond the ~51 GiB
   base has nowhere to go → **thrashing** → everything slows (inference
   included). The first real symptom is a slowdown, not a crash.
3. **OOM killer** (if anon can't be satisfied), ordered by `oom_score`:
   - **firefox (856) and resources (748) first** — both `oom_adj=+100`,
     deliberately sacrificial. Killing firefox reclaims ~21 GiB → likely
     ends the event. User loses the browser; the stack is safe.
   - **Then the `oom_adj=0` group: the engines (706–708)**, java (672),
     python (668). *This* is where it breaks the stack. A brain OOM = the
     2026-11-04 incident (this conversation dies, engine down until manual
     restart).
4. A **transient spike** (photo-window art host buffers, a Jellyfin
   transcode, a bench run) adds ephemeral anon on top of a full-swap
   ~51 GiB base. **A photo window or transcode during a low-RAM moment is
   the most plausible way the event gets big enough to reach the engines.**

Direct answer to "what breaks first (engines, a photo window, a
transcode)": **firefox first (by design), then — if the event is large
enough — the engines; a photo window / transcode is what most likely makes
it large enough.** The engines are the thing that must never break first,
and today they're only protected by "the desktop apps are a bit more
OOM-prone," not by any negative `oom_score_adj`.

## Safe prune/restart policy per class

- **Never touch:** brain `llama-server` (1321583, serving this conversation)
  + iGPU helper (1756184). No restart, no OOM.
- **Protect (the key fix):** pin the engines to negative `oom_score_adj`
  (brain `-1000`, iGPU `-500`) so the OOM killer exhausts
  firefox/resources/all normal procs before an engine.
- **Kill now** (known bug, already flagged, `oom_adj=+100`): the
  `resources` flatpak (7.3G, PID 24051) — the cpu-load-audit recommended
  killing it 2 weeks ago and it wasn't done; busy-poll leak, grown 3.5×.
  `kill 24051` (flatpak relaunches on next open). Frees ~7 GiB.
- **Restart to reclaim** (leak, safe): firefox (21.6G, 30 days,
  `oom_adj=+100`) — ask Nathan (his browser); frees up to ~20 GiB.
  Biggest single win.
- **Restart** (heap growth, recoverable, idempotent): plane-bridge (2.6G,
  systemd) — confirm steady-state vs. growth before calling it a leak.
- **Watch** (low priority): java (0.93G at `-Xmx1g` cap — leave);
  ntfs-3g (0.34G ro backup FUSE cache — unmount `/mnt/windows` +
  `/mnt/win-backup` if the disk is removable); cursor (1.2G — leave).
- **Reclaim the full 8G swap:** after killing resources + trimming firefox
  (~28 GiB anon gone) the high-water drops and cold pages swap back in; or
  a controlled `swapoff -a && swapon -a` in a maintenance window. Track
  `SwapFree`. Don't reboot for this.

## Options / next steps (for Nathan)

1. **Kill the `resources` flatpak** (7.3G) — do without asking (known bug,
   already recommended in cpu-load-audit, `oom_adj` already +100).
2. **Pin engine `oom_score_adj` negative** (brain -1000 / iGPU -500) — the
   structural guardrail; a small mechanism (compose `command` prelude or a
   watchdog pin). Highest value.
3. **Restart firefox** (21.6G, 30-day leak) — ask Nathan; frees ~20 GiB.
4. **Restart plane-bridge** (2.6G) — cheap, confirms whether it's a grower.
5. **Add a RAM readout** to `jarvis-stack-status` / the 08:00 digest:
   swap% + `MemAvailable` + top-5 anon by RSS (mirrors disk-budget opt 5).
   Catches a slow firefox/plane-bridge grower *before* swap is full.
6. **(Optional)** Reclaim the 8G full swap via controlled
   `swapoff -a && swapon -a` in a window, once anon is trimmed.

## Recommendation

Do **#1** (kill resources, no ask) and **#2** (pin the engines) — #2 is the
one real mechanism change and it's what makes the whole budget safe. Then
bundle #3 + #4 to Nathan as "your browser has been up 30 days and is
holding 22 GiB." The structural answer to "what breaks first": the OOM
design already sacrifices the desktop before the stack, but the engines are
only **softly** protected (`adj=0`); pinning them negative turns "low RAM
*might* kill the brain" into "low RAM kills the browser, always." #5 (the
standing readout) is what stops the next silent full-swap from going
unnoticed — swap sitting 8/8G full *while 62G shows available* is exactly
the thing a top-RSS + swap% line would have surfaced weeks ago.
