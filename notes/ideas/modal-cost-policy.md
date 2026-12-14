# modal-cost-policy — when a cloud model is worth its money vs the local brain (break-even points + proposed decision rules)

Think job 2026-12-12. No code, no PR. Sources: `notes/ideas/agent-cost-ledger.md`
(measured week of 2026-11-13→20), `notes/ideas/power-economics.md`,
`docs/modal-smarter-ai.md` (Modal investigation, 2026-11-21), done.md's
token-ledger-readout entry (19d: brain 1.29B tokens, 96% cache).

## What the measured numbers say

**Local brain (default driver).** A round costs electricity only:
~0.27 kWh per completed job ≈ **3.5¢** (agent-cost-ledger, 134 jobs);
marginal cost of a think night ≈ 50¢; whole box ~$22–25/mo as it runs
(power-economics). Token volume is enormous (11M new prefill + 243M cache
reads/week) but at $0/token it only costs wall-clock and VRAM.

**Cloud sonnet (review flow, MOE benches).** **~$57 all-time across 16 real
API jobs ≈ $3.5/round**, of which 93% is cache writes+reads — the agentic
loop re-sends context every turn. 38 of 54 sonnet-driver jobs never even
started (bad key), so real spend is concentrated in working rounds.

**Cloud opus/planner.** Not separately measured; same shape, higher rates.

**Modal (serverless GPU, if/when built).** $30/month free allotment ≈ 12 h
of A100-80GB at $2.50/hr; beyond that it is pay-per-second like any cloud.

**The phantom-spend trap:** local transcripts carry Anthropic-shaped usage
blocks; pricing them at list rates fakes $636 "API spend". Any policy built
on numbers must price only jobs whose driver is actually cloud (the
token-ledger-readout note recommends repointing the Grafana panel at this).

## Break-even points

Let L = marginal local round ≈ **$0.36** (power delta) and C = cloud sonnet
round ≈ **$3.50** measured. C/L ≈ **10×**.

1. **Quality/rework break-even (~10 failed local rounds).** If the local
   brain cannot do a job well, each local retry costs L plus the wall-clock
   and the risk of a bad PR landing. One cloud round costs C ≈ 10 local
   rounds. So cloud pays when local success probability is low enough that
   ≥10 expected local attempts (or one rework cycle of a shipped artifact)
   are worse than one cloud pass. Code review is the clearest case: a bad
   merge costs far more than $3.50 in rework and trust — which is exactly
   why the sonnet reviewer flow (EVB-36) already earns its keep.
2. **Parallelism break-even (queue depth).** Cloud rounds run alongside the
   brain; local rounds serialize behind the swap window and the queue. The
   $3.14 delta buys parallelism: it is worth it when the job is
   time-sensitive AND the local queue is deep (today: ready 11, parked 98).
   When Nathan is waiting on an answer, ~$3.50 of latency insurance is
   cheap; when the job can wait a day, it is not.
3. **Capability ceiling.** Some things the local brain structurally cannot
   do: >24 GB VRAM models, frontier reasoning, vision at scale. For those
   the comparison is not cost-vs-cost but possible-vs-impossible — cloud
   wins by default, subject to the privacy line.
4. **Modal free tier.** The first ~12 h/month are $0, so "is it worth
   setting up" breaks even at any use; the real break-even is **after** the
   free tier: $2.50/hr A100 ≈ $3.50 per 1.4 h of GPU time ≈ one sonnet
   round's worth per ~84 min. Paid Modal only beats paid sonnet if the
   70B-class model's quality per dollar beats sonnet's on our job mix —
   unmeasured; that is what the P1 spike (docs/modal-smarter-ai.md §8) is
   for.

## Options

1. **Codify the status quo (recommended floor).** Cloud stays opt-in, per
   CLAUDE.md. Formalize the three cases where cloud is pre-justified:
   (a) review gates (sonnet reviewer flow), (b) job spec or owner names the
   model, (c) queue-deep + time-sensitive parallelism. Everything else is
   local. Zero build cost; just a sentence in docs and the round brief.
2. **Monthly cloud budget with a hard cap.** Set a $30–50/mo cloud budget
   (Anthropic + Modal combined), surface monthly spend in the token ledger
   and `jarvis-stack-status`, alert at 80% via the 08:00 digest. Prevents
   the $57-from-nowhere drift and makes case 2 above auditable. Small build
   (a Grafana panel + a digest line) — pairs naturally with the
   token-ledger-readout recommendation.
3. **Retry-aware escalation rule.** When a local job fails N times (say 2)
   for model-quality reasons (not infra), the queue may escalate it to
   sonnet automatically instead of a third local attempt — break-even point
   1 encoded as a scheduler rule. Needs a failure-reason taxonomy first;
   medium build, do only if local failures are actually frequent (the
   93 failed jobs are mostly infra churn, not quality — so this may not
   pay yet).
4. **Modal within free tier only.** If/when Nathan green-lights the spike,
   cap at $30 with no card/overage (decision point 5 in modal-smarter-ai
   §9 answered "no"), and treat paid Modal as a separate monthly decision
   at the review gate (P4). This note adds the break-even math above to
   that decision.

## Recommendation

Option 1 now, option 2 as the only follow-up worth building. The honest
summary: **local is ~10× cheaper per round and good enough for everything
except review gates, named-model jobs, and parallelism-insensitive work that
can wait** — and even the cloud spend to date ($57 all-time, ~$3.5/round)
is small enough that the policy's real job is to keep it *visible* (budget
cap + ledger panel) rather than to cut it. Modal's free tier changes the
economics only if the spike shows the 70B class earns ≥12 h/month of use;
until then it is a decision, not a cost question.

Open questions for Nathan (for the digest, not blocking): (a) approve the
$30–50/mo cloud budget + digest alert? (b) is the reviewer flow's spend the
right shape, or should reviews move to `local` once the brain is strong
enough? (c) Modal go/no-go is still pending from 2026-11-21.