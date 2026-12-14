# cursor-hosted-model-policy — keep hosted for agent work, add a free local lane via engine-lan

**Date:** 2026-12-12 · think job `think-cursor-hosted-model-policy`

## What I found

- **Cursor runs on this box** (`/usr/bin/cursor`, config `/home/nathan/.config/`,
  last log 2026-12-10). Its `settings.json` has **no BYOK / custom-endpoint
  config** — every request goes through Cursor's hosted API (wraps
  Claude/GPT). `docs/cursor-local-model.md` confirms the built-in chat is
  locked to hosted; the supported local path is the **Continue extension**
  pointed at an OpenAI-compatible endpoint.
- **A local lane now exists**: `engine-lan` (compose, up since today) exposes
  the Strata brain on the LAN at `111.1.2.27:11440` — OpenAI-shaped `/v1/*`
  and Ollama-shaped `/api/*`, auth handled server-side (`specs/engine-lan.md`).
  It was built for off-box clients (Hermes on the Mac was the first ask), and
  it is exactly what Cursor/Continue would need.
- **The old doc is stale but its constraints still hold**: the brain model is
  qwen4-35b-a3b (MoE) on the 4090 holding ~22.9 of 24.0 GB. Only **one** model
  fits, so a dedicated local "coder" model for Cursor would mean unloading the
  brain — which serves every agent round, the swap window and photo jobs.
  Model swapping for interactive use is a non-starter (docs/cursor-local-model.md
  §5–6 already concluded this).
- **Cost picture**: hosted Cursor spend is not recorded anywhere on this box —
  the token ledger (`specs/token-ledger.md`) only folds **local** engine
  counters into Grafana. So the cost side of the comparison is currently
  one-sided: we can see local token burn, not Nathan's Cursor bill.
- **Privacy picture**: with hosted models, repo code context leaves the box to
  Cursor's servers and the model providers. The repos here are personal
  infra (paths, env var names, service topology — secrets themselves are
  stored write-only and never in the tree, so exposure is moderate, not severe).
  Standing rule in the agent's CLAUDE.md: **cloud models are opt-in, local is
  the default** — that rule is about *my* jobs, but it points at the same
  direction for Nathan's tooling.
- **History**: the 2026-11-20 CPU-load incident was Cursor's *background agent*
  running unscoped `rg` across the filesystem (33 leaked threads, load 35).
  That is a local-resource hazard of Cursor agent mode regardless of which
  model backs it — worth scoping its workspace roots.

## Options

1. **Stay hosted, add Privacy Mode** (zero effort). Keep the subscription for
   interactive/agentic coding where frontier quality matters; enable Cursor's
   privacy mode so code is not retained or used for training. Doesn't change
   cost, only retention.
2. **Add the free local lane: Continue → engine-lan.** Point Continue's chat at
   `http://111.1.2.27:11440/v1` (or Ollama shape `/api`) with a placeholder
   bearer. Use it for boilerplate, drafts, one-file edits and anything
   privacy-sensitive; keep Cursor's hosted models for multi-file agent work.
   Marginal cost ≈ electricity (the brain is already running 24/7), and token
   usage shows up in the ledger/Grafana.
   *Caveats:* it competes with agent rounds for the one brain — run it when
   the queue is idle, not mid-round or during a photo swap window (engine-lan
   tolerates brain-down but answers will fail); 35B-A3B MoE on a 4090 is good,
   not frontier; Tab autocomplete stays hosted.
3. **Test whether Nathan's Cursor version accepts a custom OpenAI endpoint
   (BYOK) natively.** If current Cursor supports it for chat at all, it removes
   the Continue extension. Verify Tab/Agent limitations before relying on it —
   the repo doc (v3.24.18) found them locked to hosted.
4. **Don't** load a separate local coder model for Cursor (qwen3-coder:30b etc.).
   VRAM is full; the swap workflow kills brain availability for the whole agent
   stack. The brain *is* the coding model.
5. **Make hosted cost visible.** Ask Nathan to check the Cursor dashboard once
   and note the monthly figure in `notes/agent/system.md`; optionally add a
   hosted-spend row to the cost idea in `notes/ideas/agent-cost-ledger.md` so
   local vs hosted comparisons are data, not guesswork.

## Recommendation

**Hybrid — option 1 + 2 (+ 5 as a follow-up for Nathan):**

- Keep Cursor's **hosted models on** for interactive agent work: that is what
  the subscription buys, and local 35B-A3B is not yet a substitute for
  multi-file agentic edits (the pending "benchmark local vs hosted code
  quality" task in the old queue says the same).
- Turn on **Privacy Mode** to cut the retention half of the privacy cost.
- Wire **Continue → engine-lan (`111.1.2.27:11440`)** as the free, private
  lane for boilerplate and sensitive-repo work when the job queue is idle.
  It is already deployed and spec'd; the only new step is a `~/.continue`
  config on Nathan's side.
- Scope the Cursor background agent's workspace roots (the 2026-11-20 lesson).
- Once, get Nathan's actual Cursor $/month into the notes so the cost side of
  this policy stops being a guess.

No code, no new service, no GPU changes required — the local lane already
exists; this is a usage-policy choice.