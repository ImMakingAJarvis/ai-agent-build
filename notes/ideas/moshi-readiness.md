# moshi-readiness — everything is built and mostly live; only the real call and the commit-to-main are missing

## What is actually built (as of 2026-12-05)

All four ELR cards' code exists and three are deployed — but **none of it is on
`main`, and there is no PR**. It lives on the `epics/ELR-1` branch (worktree
`.wt-elr-140`), in the uncommitted main-working-tree diff, and in the deployed
containers. `main` has no `docker/moshi/`, no `moshi:` compose service, no
`specs/moshi.md`.

- **ELR-138 (server + GPU lease) — done, deployed.** `jarvis/moshi:local`
  image (14.5 GB: torch 2.7.1 **cu124** + moshi 0.2.13, py3.10). Compose
  service `moshi`, profile `voice` — never starts on its own, only
  `jarvis-swap out --voice` / the resourced window controller run
  `docker compose --profile voice up -d moshi` from `$REPO` (the main
  working tree). Weights **prefetched and cached**: 15 GB in
  `/opt/jarvis-moshi/hf` (`moshiko-pytorch-bf16` + `moshi-artifacts`) — a
  window now pays for load only, not download.
- **ELR-139 (voice window on the tick policy) — done, live-verified.**
  2026-12-03 19:02 UTC: the MOSHI acceptance path passed (window opens,
  moshi loads, ready via `GET /` 2xx) and the BRAIN regression passed
  (brain back). `jarvis-swap` reads `VOICE_CALL_ENGINE` from `local.env`,
  default **moshi**; the stack-status Voice line reports
  `engine: moshi` right now.
- **ELR-140 (MoshiBridge in the voice service) — done, deployed.**
  sphn opus, `\x00`/`\x01`/`\x02` framing, inner-monologue surfacing
  (throttled), iGPU text fallback, session test. I grepped the **running**
  `jarvis-voice` container: it has the full bridge including the monologue
  commit. But the full e2e (`elr-140-e2e`: trigger → window → live
  `/voice/ws` round trip → iGPU fallback → goodbye) **failed 12-03 21:29** —
  moshi exited 1 at 21:24 (see below) and the e2e round itself died on
  "Prompt is too long". The audio round trip was never demonstrated.
- **ELR-141 (live verification + default decision) — NOT done.** The
  `elr-141-moshi-verify` job finished 12-05 02:38 but only *documented* the
  next steps; it explicitly recorded "the NO_TORCH_COMPILE fix is not
  live-verified". No real call, no measurements, no decision on the item.

## What is actually blocked

- **Weights: not blocked.** Cached (above).
- **cu124 wheel: resolved.** The Dockerfile pins the cu124 torch index on
  purpose (plain pip pulls CPU torch). The one live failure left was
  inductor's first-JIT "Failed to find C compiler" (no gcc in the image) —
  fixed by `NO_TORCH_COMPILE=1` (eager mode), commit `f8da4da` (12-04).
  The 12-03 21:24 crash predated that commit in the compose it came from;
  the controller's path (`jarvis-swap`, main-tree compose) **has the env**,
  so the next controller-opened window should start clean.
- **One-conversation lock: a constraint, not a blocker.** Moshi's server
  allows one `/api/chat` at a time (server-side lock; the bridge holds at
  most one — a second would *hang*, not queue or fail). Consequence for the
  default decision: moshi-as-default means **exactly one caller at a time**
  (Nathan's phone and the `/voice` speaker page can't both be in a call).
  Worth recording as an accepted limitation, or gating the default on it.
- **Eager-mode real-time performance: unmeasured.** The plan's own escape
  hatch: if eager is too slow for real-time 24 kHz, add `build-essential`
  to the image and let inductor compile (image rebuild, ~15 GB).
- **Durability: the real exposure.** The live system runs off the
  uncommitted working-tree compose; a reset of that tree re-breaks voice
  windows. The Epic branch is the delivery vehicle per the ELR card text,
  but main never receives this, so the branch + working tree drift is
  unbounded.

## Options for the cheapest next step

1. **Let Nathan's next call be ELR-141 (cost: zero).** The default is
   already moshi, the fix is in the live compose, weights are cached — his
   next voice call runs Moshi in a window. Downside: no measured numbers
   for the decision, and a bad call conflates eager-slowness, echo and the
   lock; the iGPU text fallback is the safety net.
2. **One small igpu-window job: re-run the e2e via the main-tree compose
   (cost: one voice window, ~10–15 min brain-out).** Synthetic `/voice/ws`
   round trip through MoshiBridge + measure first-reply latency in eager
   mode. Proves the 12-03 failure is fixed and gives the decision its
   latency number. Keep it a dedicated round — the last e2e round blew its
   own context ("Prompt is too long").
3. **Commit the moshi slice to main (cost: a small build round, no GPU).**
   Commit the working-tree diff (compose service + `NO_TORCH_COMPILE` +
   `specs/moshi.md` + bridge) onto `epics/ELR-1` (mostly already there, up
   to `f8da4da`) and sync the working tree from the branch, or a small PR
   to main. Removes the uncommitted-file single point of failure.
4. **Preemptively rebuild the moshi image with `build-essential`** so the
   first window never has to choose eager-vs-compile. Costlier; only worth
   it if option 2 shows eager is too slow.

## Recommendation

**Option 2 now, option 3 folded into the same job, then option 1.**
One igpu-driver job that (a) opens a voice window from the main tree,
(b) runs the failed e2e path and records first-reply latency, and (c)
commits the working-tree diff onto the epic branch. If eager mode measures
fine, the decision is then just ratification: keep `VOICE_CALL_ENGINE=moshi`,
record it on ELR-141 with the latency number and the one-conversation
limitation, and let Nathan's next real call be the confirmation. If eager
is too slow, that job's result points straight at option 4. Board states
(139/140 still "In Progress" as of 12-05) should be moved in the same pass
— the Plane API was in its 429 storm during this round, so states were not
checked live.
