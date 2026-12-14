# owner-goal-readout — Nathan asks three questions; the note stream answers none of them

Think job 2026-12-09/10. Scope: the owner's own goals, read from conversation
notes, `notes/agent/asked.md` (149 lines), and the Discord logs (Nov 25 → Dec 10).
Distinct from `digest-in-production` (the artifact's mechanics) and
`ideas-landing-audit` (which recommendations landed) — this one asks what the
owner actually wants and what the loop should do without being told.

## 1. What Nathan actually asks for (themes that recur)

Reading ~150 asked.md entries and every Nathan line in the Discord logs, his
asks collapse into three durable themes plus one surface he keeps using:

1. **"Is it working, and which brain is it?"** — the single most repeated
   probe. "Are you good?" / "Are you qwen4?" / "What API key is wrong?"
   (12-09), "the sonnet worker is stuck?" (11-30), "the grafana dashboards
   are broken" (11-21), "What happened with the qwen4 benching?" (12-05),
   "How large is the current context window for the qwen4?" (12-10). He is
   checking the agent's health, identity and model at least weekly.
2. **"What were the results?"** — bench/model outcomes, asked until answered:
   qwen4 results asked 12-05 **and again 12-07** (the first answer was wrong —
   "Those are Qwen 2.5, and 7B, so couldn't have been more wrong"); MoE
   results wanted as a website page (11-18); tokens/month in Grafana; disk in
   Grafana. Results must be *surfaced*, not computed.
3. **"Is work moving on the board?"** — "Why are you not running the ELR
   tasks?!" (11-27), "There's so much work to do on plane!" (11-25), "Are you
   really out of work? Is ELR all done? If it's not, schedule all the work
   that's left to local" (12-02), fullauto on, fix-before-build ordering
   asked repeatedly Oct 26–28, ELR backlog "needs to move" (11-28). Plane/ELR
   progress is his proxy for the whole system earning its keep.

The surface he uses for all three: **plain Discord chat** (63% of owner
traffic was one resubmitted message per `discord-live-readout`) plus the
:8080 dashboard pages he asks to be built (queue, gallery, /benchmarks,
/logs). He does not read Plane threads, and (see §2) he does not read the DMs
we send.

**The one ask he has never gotten:** "add a health endpoint" — resubmitted
**310 times** by 11-27 (`discord-live-readout`) and **13 more times** Dec 4–9,
each resubmission queueing a fresh job; the 11-22 batch was "claimed queued
but missing from disk" (`ask-vs-queue-gap`), the TST-3 Plane run_task
**failed**, the local script job was **skipped**. His most-repeated request is
the one thing the pipeline has never delivered. That is the readout's headline.

## 2. What he has never reacted to

- **The vote board: 0 of 16** (`think-loop-readout`, re-confirmed: the Vote
  column in `IDEAS.md` is still empty 14 days later). Of ~89 idea notes,
  ~7 landed and none of them because he voted (`ideas-landing-audit`).
- **The daily digest DMs**: zero mentions of the digest in any Discord log;
  `think-loop-readout` found no digest→queue reactions — work that queued did
  so because he asked for it in chat, not because a digest surfaced it. The
  08:00 DM is currently a message to nobody.
- **The idea-note stream as a category**: 156 files in `notes/ideas/`, and no
  evidence he has ever opened one. The vector graph indexes them; he doesn't
  query the graph either — he asks in chat.

Pattern: every channel we built *for him to react through* (vote column,
digest, idea notes) has a zero reaction rate. Every channel he uses *his own
way* (chat, dashboard pages) produces real asks. The reaction infrastructure
is inverted.

## 3. Is the note stream answering his questions or generating new ones?

**Generating.** Sample the last two weeks of think notes: backlog sizing,
digest format, worker image staleness, env inventory, worktree hygiene,
switchboard listener cleanup, note-index coverage. These are internally
useful and none of them is a question Nathan asked. Meanwhile his actual
questions keep coming back unanswered or answered-wrong (qwen4 bench numbers;
health endpoint; "Are you done with work?"). The stream is also self-referential
by construction: think jobs audit the note stream, which produces notes about
the note stream. The 85-failed / 94-parked / 6-ready queue (snapshot today)
is the machine's real state and it appears in almost no note he could see.

Three concrete failures visible in the record:
- Wrong-answer risk: the 12-05 bench answer mixed Qwen 2.5/7B numbers into a
  qwen4 question — notes were not the source of truth when he asked.
- Lost asks: 70 of 87 parked jobs are dead weight tied to dead asks
  (`ask-vs-queue-gap`); his resubmissions queue duplicates instead of getting
  an answer or a receipt.
- Unfulfilled promise: the health endpoint (his #1 ask, 300+ submissions) has
  no owner, no note recommendation that shipped, and no live check.

## 4. Options / next steps

1. **Deliver the health endpoint as the flagship fix.** One job: a
   `/health` (or `jarvis-health`) that answers "is the agent/brain/worker
   alive, which model, which queue state" — from inside the dashboard container
   and the engine, verified live per the definition of done. It converts his
   most-repeated ask into a standing answer and makes §3's "is it working?"
   probes a one-line reply instead of a chat investigation. Cheapest option
   with the highest owner-visible value.
2. **Retire the vote ritual; route think output to his three questions.**
   Stop appending to the idea pile by default. Each think job should end in
   either (a) a queued job with a Plane item he can see, (b) a line in the
   daily Discord *chat* (not a DM digest he doesn't read) phrased as an answer
   to one of his three questions, or (c) dropped. Cap the pile: no new idea
   note without a named consumer.
3. **Make results answerable on demand.** A single "results" reply path:
   when he asks "what were the results of X", answer from the job store +
   `/benchmarks` page data with the model name and date attached, and mark the
   ask answered in the job store so a resubmission gets the cached answer
   instead of a duplicate job (fixes the 310× resubmit pattern at its root:
   dedupe + receipt, as `discord-live-readout` already recommended).
4. **Keep ELR/Plane moving and report outcomes, not audits.** His "is work
   moving" theme means the loop's idle capacity should prefer board work
   (ELR cards, stuck `elr-bm-*` baselines) over internal think jobs; when a
   card lands, post the outcome to him in chat with the PR link.

## 5. Recommendation

Do **1 and 3 now, 2 as the policy change, 4 as the standing preference**:
ship the health endpoint (his ask, never delivered — it is also the smallest
possible proof that the ask→deliver loop works), add resubmit-dedupe +
receipt so repeated asks get answers instead of job clones, and redirect the
think stream from self-audit toward the three questions he actually asks
(health/identity, results, board progress). The vote column and the DM digest
should be marked dead unless he reacts to them once — three weeks of zero
reactions is the data, not a bug in his attention.

If Nathan agrees, the follow-up jobs are: `health-endpoint-flagship` (option
1, local driver, verified live from inside the container), `ask-dedupe-receipt`
(option 3), and a one-line policy change in the think-brief ("prefer board
work; every note must name a consumer"). Per think-job rules I queue nothing
myself — the digest surfaces this and he decides.