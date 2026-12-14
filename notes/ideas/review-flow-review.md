# review-flow-review — the flow has reviewed 1 PR in its life, not 10: fix the key, pick one of the two designs, then measure

## What I found (all verified live, 2026-11-23)

The job premise ("~10 PRs #290–#299 reviewed") does not hold. Every record
checked shows the EVB-36 reviewer flow was **never invoked for #290–#299**:

- Job store (`~/.local/share/jarvis/jobs/`, 694 jobs): the only reviewer jobs
  ever are `review-pr-253` and `review-pr-254`. Nothing for 290–299.
- Author-side transcripts for all 12 jobs that opened those PRs (kafka-shadow-0/1,
  kafka-tools-1, kafka-cutover, sim-rac-track-car/camera/gates/editor, the two
  plane-run_task jobs, chat-…02c8): zero `jarvis-review request` invocations,
  zero `rev-29x` corr ids.
- Switchboard docker log: no wake listener for any `rev-29x` corr (only `rev-254`).
- GitHub: **0 reviews and 0 issue comments on all ten PRs**.
- Discord verbatim logs (11-21 → 11-23): no review requests or verdicts.
- The four review queues (`review.sonnet/opus/fable/local`): RabbitMQ depth 0
  **and** Kafka dual-write-mirror depth 0 — no message has ever transited them
  since the shadow mirror began (11-21).
- The newer PR-review-queue build (REV board, 13 plan jobs): containers
  `review-sonnet/opus/fable/sweep` are defined in compose but **not running**
  (spec says "not brought up as of 2026-11-19" — still true), and the
  reviewstate record dir `~/.local/share/jarvis/review/` does not exist → it
  has never processed a review either.

So the entire measured history of cross-model review is two runs:

| PR | Date | Requested | What happened | Time | Verdict |
|----|------|-----------|---------------|------|---------|
| 253 | 11-14 | sonnet | failed in 3 s: "Invalid API key" | 3 s | — |
| 254 | 11-16 | local fallback | local brain reviewed 3-file/83-line PR in throwaway worktree, go gate green | 15 m 19 s | approve (no blocking findings), mirrored to EVB-38 |

**Caught vs missed vs false-positive: unmeasurable.** One review ever
completed, it was an approve with nothing to catch, and the reviewer was the
same model as the author (the documented "proves the loop, not a cross-model
opinion" case). **Time per review: 15 min** for 83 lines (local); cloud never
measured because it never ran.

**Root cause of the zero usage — it is a dead key, not a design flaw.**
`ANTHROPIC_API_KEY` in `~/.config/jarvis/agent.env` is 401 (stated cause of
~60 failed cloud jobs; re-verified 11-23 07:00 in think-modal-brain-policy).
The secret-store `claude-api-key` is **alive** (200, sonnet answered a 5-token
test the same round). The default reviewer is sonnet; with a dead key the
flow's primary path cannot start, and the local fallback is what #254 got.

## Options

1. **Keep + fix (recommended).** (a) Two-line ops fix: point `agent.env`'s
   `ANTHROPIC_API_KEY` at the live secret-store key. (b) Make the request a
   definition-of-done step — "Before you call a PR done" gains
   `jarvis-review request <n>` + yield, so the next PRs actually flow through.
   (c) After 5–10 real reviews, re-run this measurement and *then* decide
   tune vs drop on data.
2. **Tune reviewer choice by PR type — not possible yet.** Zero cross-model
   data points to tune against. The documented split (sonnet for code,
   opus/planner for docs-only, local fallback) is already sensible; revisit
   after option 1 produces a sample.
3. **Drop — not recommended, but name the real reason it tempts.** The flow
   cost when working is trivial (0.035 kWh, 15 min) and it caught nothing it
   shouldn't. What's dead is the key. However, there are now **two overlapping
   review designs** (EVB-36 mailbox flow, which has worked once, and the
   REV queue-worker build with sweep/revival/budget caps, which has worked
   zero times). Keeping both is the actual waste.
4. **Consolidate to one design.** My pick: the queue build — dedicated
   workers, five-minute revival sweep, `month_cap_usd`/`max_rounds` budget in
   `config/review.yaml`, release gate. Bring up the four containers, fix the
   key, send one open PR (#294–299) through it, then retire
   `jarvis-review.sh`'s mailbox path. If Nathan wants minimum change instead:
   keep the mailbox path, park the REV build.

## Recommendation

**Keep, fix the key, consolidate to one design, instrument before tuning.**
Do not tune reviewer routing or drop the flow on the strength of this sample
(n=1, all local). The next think job after the key fix + 5 real reviews
should re-run exactly this measurement — by then caught/missed/false-positive
and time-per-review will be numbers instead of "unmeasurable".

One-line for the digest: *reviewer flow reviewed 1 PR ever (254, local,
approve, 15 m); #290–299 never entered it because `agent.env`'s Anthropic key
is dead (secret-store key is live — 2-line fix) and the new queue-worker
review build was never brought up; keep + fix + consolidate, re-measure after
5 real reviews.*
