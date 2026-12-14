# modal-brain-policy — go/no-go on the $30 Modal A100 for the three candidate job classes

Think job, 2026-11-23. Closes out `docs/modal-smarter-ai.md` (PR #286,
merged 2026-11-21): which job classes are worth the remote A100-80GB, the
cost/latency/privacy trade, and a recommendation. Modal pricing facts are
the doc's (verified on modal.com 2026-11-21); the driver/queue facts below
were re-verified live today.

## What I found

1. **The cloud path is currently dead on this box (verified live).** The
   `ANTHROPIC_API_KEY` in `~/.config/jarvis/agent.env` — what the
   agent-run service loads and the sonnet/opus drivers use — returns
   **401**. That is the stated cause of the ~60 API-driver jobs in the
   failed pile (queue: 63 failed; "expired key" is one of the triaged
   causes). But the secret-store `claude-api-key` is **alive** (200,
   sonnet answered a 5-token test call). So the doc's §6.7 counter-argument
   ("we already have sonnet") is only *potentially* true: a two-line ops
   fix plus Nathan's spend approval restores it. Until then the only
   "bigger brain" that works is the local 27B.
2. **The 128K MoE ladder can't move to Modal as planned — the models
   don't fit.** The CTX suite targets Qwen3.8-Flash-Next (~100 GB
   IQ4_XS) and GLM 5.3 flash (~110 GB IQ2_XXS): both bigger than
   A100-80GB. On the 4090 they run as hybrids whose context collapses to
   single-digit K (`moe-scout.md`). Local ladder state: 3 of 12 points on
   disk (`~/.local/share/jarvis/bench/moe-128k/`), readout pending as its
   own think job (`moe-128k-readout`). What Modal *can* answer is the
   question behind the ladder, reframed: "does a VRAM-resident MoE beat
   the 27B brain at 128K?" — Qwen3.6-35B-A3B (Q4 ≈ 20.5 GB: gets only
   ~48–96K ctx on the 4090; full 128K with headroom on the A100) and
   80B-A3B class (Q4 ≈ 45 GB: fits no local GPU, ~2–3× brain decode,
   full 128K). The bench harness (`bench/coding/`) is an
   OpenAI-compatible client — it points at the Modal endpoint unchanged.
3. **Economics.** A100-80GB at $2.50/hr → $30 ≈ 12 h ≈ 12–24 heavy rounds
   (1–2 h each, 1–4 min cold start). The same volume on sonnet would cost
   ~$25–240/mo (a heavy agentic round re-sends its whole context each
   call: a few M input tokens, mostly prompt-cache reads, + 50–200K
   output; $3 in / $15 out per MTok, cache reads at 10%). Local 27B:
   ~$0.03 of electricity per round, 48 tok/s, 128K. So Modal never beats
   local at the *same* job; it wins only where local can't (size/ctx) or
   where we'd otherwise pay frontier tokens. Speed: 70B Q4 on the A100
   is bandwidth-bound (~2 TB/s ÷ 40 GB ≈ 40 tok/s) — brain speed with a
   bigger model; an 80B-A3B MoE decodes much faster (3B active).

## The classes, verdict

| Class | Local 4090 | Sonnet (if key fixed) | Modal A100 | Verdict |
|---|---|---|---|---|
| Long planning rounds / stuck epics | 27B runs but is the slow option on multi-hour epics | frontier quality, ~$2–10/round | 70B/80B-A3B, 1–2 h batch, cold start amortized to 2–4% | **worth it — primary case** |
| Bigger reviewer | local reviewer = same model as the author (proves the loop, no cross-model opinion) | sonnet default, currently broken | 70B likely > 27B, < frontier | **fallback only** — sonnet stays default; modal as free cross-model fallback if the key dies again or budget caps |
| 128K MoE ladder (reframed) | can't: hybrids collapse ctx; the two target models fit no local GPU | n/a (needs open weights) | 35B/80B-A3B VRAM-resident @128K — the only place this question runs | **worth it — answers a question the 4090 structurally can't** |
| Short jobs / voice / secret-bearing / personal content | — | — | cold start = 10–25% overhead under 10 min; egress policy | **not worth it / excluded** |

## Cost / latency / privacy trade

- **Cost**: $0 within 12 h/mo; hard cap at sign-up. The real cost is
  opportunity — a runaway round burns 1/12 of the month (mitigated by the
  cap + a spend line in `jarvis-stack-status`, doc §4.5).
- **Latency**: 1–4 min cold start per round (to be measured in the P1
  spike, not assumed). Amortizes over >30 min of work; disqualifying
  under ~10 min. Interactive paths are untouched — different GPU, no
  swap-window interaction at all.
- **Egress/privacy**: round prompts, notes and tool output go to Modal.
  Repo code is public (low risk); notes and job content are private.
  Policy: no secret-bearing jobs, no personal/Discord-derived content, no
  home (HA) data, no photo work on `driver: modal`. 1 TiB free egress is
  far above real round traffic (tens of GB/mo).
- **Risk**: the $30/mo is a marketing term, not an SLA. The opt-in driver
  makes this a non-issue by design: if the term changes, jobs requeue to
  local/sonnet exactly like a down engine; nothing depends on it.

## Options

- **A. No-go** — keep the status quo; just fix the `agent.env` key so
  sonnet is real. Cheapest, but heavy-round volume keeps paying tokens
  and the 128K MoE question stays unanswerable anywhere we own.
- **B. Full go** — spike → driver → all three classes including reviewer.
- **C. Scoped go (recommended)** — spike + driver, but route only
  planning/stuck-epic rounds and the MoE bench; reviewer stays sonnet
  with modal as free fallback. Cap at exactly $30; overage is a P4
  decision, never automatic.
- **D. Skip the spike, go straight to P2** — rejected: cold-start time,
  free-tier GPU availability and the payment-method requirement are
  precisely the unknowns the spike exists to measure.

## Recommendation

**C — go on the P1 spike** ($0, ~half a day), with the budget cap and the
class policy set at sign-up. Sequence: (1) independent of Modal — fix the
`agent.env` key (the secret-store key is alive; Nathan approves the
spend) and unblock the ~60 failed cloud jobs; (2) the spike benchmarks
both a 70B dense and an 80B-A3B, and grades whichever looks good on
`bench/coding/` during the same GPU hours — free quality evidence for the
planning class; (3) P2 driver only if cold start measures under ~3 min
and the free tier actually yields A100-class. Then route planning rounds
and the MoE bench; monthly P4 review: keep free / pay more / retire.

Decision points for Nathan (condensed from doc §9): go/no-go on the
spike; his account + a card for the $30 cap (or no card = hard stop when
the allotment runs out); the privacy line (class policy above); cap
$30 flat vs a small overage. Model choice is delegated to the spike's
numbers.
