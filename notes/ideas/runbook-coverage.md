# runbook-coverage — specs cover single-service deploys; the five gaps are cross-service operations — rank: worker-rebuild, secret-rotation, reel day-1, Plane project, iGPU restart

Complements `model-swap-knowledge-gap.md` (what *knowledge* dies in a swap)
and `fresh-session-brief.md` (what a first round re-derives) with the
operational third: which repeat operations have a written procedure, and in
what order to write the rest.

## Where operational knowledge lives today (3 layers)

1. **Specs** — `specs/<id>.md` has a *required, go-test-enforced* Deploy +
   Verify-live + Failure-modes section. So "how do I deploy service X" is
   already covered for every service, including all 8 worker images
   (`specs/llm-small-worker.md` Deploy: build + `up -d` both gpu and cpu
   containers).
2. **CLAUDE.md** (repo + installed `docs/agent-claude.md`) — the *rules*
   around deploys: build-then-up not restart, never install a binary from a
   branch behind main, spec-in-same-PR.
3. **Private memory + think notes** — the *fan-out and coordination*
   knowledge: which SDK packages trigger a fleet rebuild, which secret feeds
   which process, what to verify after. This layer is not in the repo, not
   versioned, and is exactly what a model swap does not guarantee.

The line to draw: **a runbook is a cross-service *operation* (trigger →
scope → order → verify → rollback), not a service deploy.** Per-service
stays in the spec; the runbook links to spec Deploys and writes the
procedure *around* them. That keeps the enforced spec as the single source
of truth for commands (brain-swap.md does exactly this — the script is the
source of truth, the doc is the why + failure modes).

## The five operations, assessed

| Op | Coverage today | Missing | Cost |
|---|---|---|---|
| Rebuild worker images | per-image commands in 8 spec Deploys; CLAUDE.md build-not-restart rule | trigger→scope map (SDK pkgs `internal/capworker/queue/vlmserver/catalog/resourced` changed ⇒ all 8 images), build-from-working-tree-not-pinned-commit check, gpu/cpu pair (llm-small = 1 image, 2 containers), drift audit | ~1 page + a drift-check step |
| Rebuild reel demo | none — **there is no reel demo** (`evb37-demo` is a capworker demo on the `reel:local` base image; `reeld` has never run; reel has no spec, `spec-compliance-audit`) | it is a **day-1 deploy**, not a rebuild: needs `specs/reel.md` + a reel compose service first (standing rule: spec in same PR), then the runbook | ~1 page, gated on a spec PR |
| Rotate a secret | CLI + write-only design in CLAUDE.md; consumer *names* in `secrets-inventory.md` (think note) | the consumer map (secret → env var → process/container → what restarts: e.g. `claude-api-key` → `agent.env` ANTHROPIC_API_KEY → cloud drivers; `plane-*-bot` → review flow) + a per-secret "prove the new value is live" check | ~1 page; table already half written |
| Add a Plane project | **best documented of the five** — full command + rationale in CLAUDE.md (`plane-epic create`, name-resolve, PLANE_PROJECTS + plane-bridge restart) | verify-after (does `jarvis-board item X-1` resolve; did the bridge pick up the project) + 429-storm failure mode (memory: `plane-api-quirks`) | ~½ page addendum |
| Restart iGPU engine | CLAUDE.md one-liner + spec Deploy/Verify + model-swap procedure (replace gguf, keep .bak, restart, re-test); disabled host-unit gotcha in spec | restart-vs-model-swap distinction; post-restart checklist (11435 health, `jarvis-helper --status`, reachability by container name) | ~10 lines — fold into `specs/engine-igpu.md`, no standalone doc |

## Why this order (model-swap framing)

Rank by (frequency × blast radius) ÷ coverage — i.e. how likely a fresh
model is to execute it **wrong and silently** after a swap:

1. **Worker/capworker image rebuild — write first.** Highest frequency
   (SDK changes land often), silent failure mode (stale workers keep
   answering, just with old bugs). The gap is *proven expensive*:
   `worker-image-drift.md` (2026-12-02) found 6 of 8 images ~3 weeks behind
   the SDK, one carrying a vlmserver deadlock and a sync reply-to bug. Drift
   is the symptom of missing fan-out knowledge, not carelessness — the
   model that did the last SDK change knew, and the knowledge died with the
   context. The runbook doubles as the audit: a "check drift" section
   (image build time vs newest SDK commit) turns a think job into a 5-minute
   check, and the check should eventually be a line in `jarvis-stack-status`
   so the snapshot itself reveals drift.
2. **Secret rotation — second.** Low frequency, high blast radius (a wrong
   rotation kills cloud drivers or the Plane review mid-job, and the
   write-only store means you cannot read back what you did). Procedure is
   fixed and short: rm → re-add → update consumer env → restart consumers →
   verify with one live call per secret. Promoting the
   `secrets-inventory` consumer table from `notes/ideas/` into `docs/` is
   most of the work.
3. **Reel day-1 deploy — third, and it is blocked.** Until reel has a spec
   and a compose service (a code PR, per standing rules) there is nothing to
   rebuild — the backlog line's premise is false (reel-demo-staleness).
   Recent reel commits (TMDB, metadata) are advancing with zero deployment
   target, so the demo gap is growing. The runbook and the spec should land
   together.
4. **Plane project — fourth.** Mostly done; an addendum with verify-after +
   the 429 gotcha (lift from memory `plane-api-quirks` into the doc —
   memory is the layer a swap does not guarantee).
5. **iGPU restart — fifth.** Nearly covered; ten lines in the spec close it.

## Recommendation

- Write them as `docs/` runbooks in the brain-swap.md style (why →
  procedure linking spec Deploys → verify → failure modes), in the order
  above. 1 and 2 are a half-day of writing each (the facts are already in
  the two think notes); 4 and 5 under an hour.
- **Prefer a script where the procedure is mechanical** — the same
  principle as the swap window (controller, not memory): a
  `rebuild-workers.sh` that reports image-vs-SDK drift and rebuilds the
  stale set makes runbook 1 nearly impossible to execute wrong, and gives
  the post-swap model one command instead of a page.
- **Make the set discoverable:** the docs index (`docs-index.md`) should
  carry a "Runbooks" line (brain-swap, idle-work, kafka cutover, + new ones)
  so a new model finds "how do I do X" without a vector search. One pointer
  in the repo CLAUDE.md is enough.
- Line-draw rule for future ops: single service ⇒ spec section; cross-
  service or cross-round ⇒ `docs/` runbook; anything a model can get wrong
  silently gets a verify-after step that produces evidence, not a yes/no.
