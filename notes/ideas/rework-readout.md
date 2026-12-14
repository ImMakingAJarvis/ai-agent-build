# rework-readout — Shipped ≠ asked: five rework families, and the brief/ask discipline that would cut them

Think job 2026-12-09. Sources: `notes/conversations/agent-2026-1[12]*.md`
(Open/Did lines), `notes/conversations/discord-*.md` (owner verbatims),
`notes/ideas/cli-footgun-inventory.md`, `ask-vs-queue-gap.md`,
`driver-routing-audit.md`, memory index. Scope note: this is the *divergence*
family — work that shipped but was not what Nathan asked, or that shipped
twice. It is deliberately distinct from `ask-vs-queue-gap` (asks that never
reached the queue) — the intake-loss problem is already documented there.

## The five rework families (with evidence)

**F1. Re-dispatch of already-done work (most frequent, most visible).**
The loop re-dispatches finished jobs; rounds then re-verify or worse, redo.
Evidence: three separate "job re-dispatched; work already on epics/ELR-1"
notes (e772f09, 4804092, 0165aa6); the finish-on-ready no-op +
mark-running/Recover race cost "4 re-dispatch incidents in one week"
(ELR-129/130/134, elr-m4-9e — cli-footgun inventory, "costliest" footgun);
the 11-19/11-20 re-dispatch storms made 80% of all Discord bot messages
exact dupes (519 + 990) — that is rework the owner literally saw in chat.
Root cause is mechanical (job-store state machine), not brief quality.

**F2. Wrong target from a vague brief.**
Discord 11-04 23:31Z: *"That has to be wrong. I specifically asked for an
ability to set it with this discord daemon, not the worker."* The ask never
named the component; the build targeted the worker. Same family: the 11-22
"add a health endpoint" ask (target service ambiguous even in the surviving
context — ask-vs-queue-gap A1). Pattern: one-line asks with no target
service, no acceptance criterion → builder picks a plausible target.

**F3. Driver flips and over-spec.**
Three distinct incidents: (a) 33 ready ELR jobs bulk-created with
`driver: sonnet` when the queue default is local — full-auto honored the
spec, so 33 jobs ran on the cloud driver until a manual flip
(driver-routing-audit); (b) a `driver:` line *inside a job body* made
agent-run fall back to the local driver — ELR-83 ran on local 4× in one day
before PR #321 (12-05); (c) a stale `jarvis-jobs` binary (built pre-91ba9e4)
made `requeue -driver` print usage rc=2, so `jarvis-swap out` never flipped
the marker, the brain stayed stopped through a photo window and jobs piled
up. Pattern: the driver is decided in three places (spec, job body, queue
default) and nothing cross-checks them; a stale binary silently defeats the
flip.

**F4. Skip/timeout after an ask.**
Asks that time out get skipped or re-asked rather than parked with a
continuation: m9-7d asked 18:44 and 19:01 (both timed out), re-notified
19:35, card still Blocked; the EVB-36 reviewer-flow continuation "timed out
at 2h — sonnet answer never came"; the 11-21 17:25 ask stayed open across
the 11-22 owner question (typed reply went to the oldest waiter —
discord-notify-reliability). CLAUDE.md already mandates yield-with-
continuation as the timeout path, but the *ask* path (jarvis-discord ask)
has no TTL and no park-on-timeout: an unanswered ask either blocks the
round or gets answered wrong by the next asker.

**F5. Merged-but-not-deployed → rebuild churn.**
The jarvis-chat container (created 12-07) predated the Strata cutover:
stale `ENGINE_URL`, no key mount → every LLM reply failed until a redeploy
(12-09/10, PR #335 hardening). Same shape: SDK changes needing all 8 worker
images rebuilt (restart keeps old code — evb-deploy memory), the dashboard
container PR #332's round had rebuilt minutes before deploy, the stale
jarvis-jobs binary in F3(c). Pattern: "deploy" is a manual, per-component
step with no version stamp on what is actually running, so divergence
surfaces as an outage or a redo instead of at merge time.

Adjacent but distinct: the 12-05 *"Those are Qwen 2.5, and 7B, so couldn't
have been more wrong"* is a knowledge-staleness error (which model is
loaded), not a brief error — it belongs to the swap-knowledge thread, and
the weekly audit's stale-docs finding is the same disease.

## Patterns behind the families

1. **State-machine gaps beat brief gaps.** F1 (the biggest family) is not
   about briefs at all — it is finish/requeue/Recover races. No amount of
   brief discipline fixes it.
2. **Briefs lack target + acceptance.** F2 cases are one-line asks; every
   time a target service or acceptance line is missing, the builder
   guesses. Kanban cards are better (content + acceptance), but the job
   note can still contradict the board — ELR-83's note claimed "deps are
   done" while the card was Blocked (verified live 12-05).
3. **Driver decided in 3 places, validated in 0.** Spec driver, body
   `driver:` line, queue default. PR #321 killed one path; the others are
   unguarded.
4. **Ask has no lifecycle.** No TTL, no park-on-timeout, no dedupe, and
   replies route to the oldest waiter.
5. **No deploy receipt.** Nothing records "what version is running", so
   post-merge staleness is discovered by failure.

## Options / next steps

- **O1 — Idempotent guarded finish (kills F1).** The cli-footgun
  inventory already recommends it: `finish` on a ready/finished job is a
  verified no-op that reports "already done, PR #n", done/fail aliases, and
  a Recover exemption for PID-less finished jobs. This is the single
  highest-value change: it converts re-dispatch storms from redo-work into
  a one-line verification. Small PR, well-specified.
- **O2 — Enqueue-time brief validator (cuts F2/F3).** In `jarvis-jobs add`
  (and the chat→queue path): reject/warn when (a) a `driver:` value in the
  body conflicts with the spec/queue driver, (b) a kanban-backed job has no
  card content or the card is Blocked while the note says deps done,
  (c) a one-line ask has no target service token. Cheap, mechanical, runs
  where the bad brief enters.
- **O3 — Ask lifecycle (cuts F4).** TTL on open asks; on timeout, the round
  must yield with a continuation (already the rule — enforce it in the CLI,
  not just CLAUDE.md); replies route to the *current* job's waiter, not the
  oldest. Fold into the discord-notify-reliability send-log work if that
  becomes real.
- **O4 — Deploy receipts (cuts F5).** Every install script and compose
  service stamps a version/build-time marker; a small checker (fold into
  jarvis-stack-status or the weekly audit) diffs running-vs-main and flags
  drift at merge time instead of outage time.

## Recommendation

Do **O1 first** — it is the largest family, the fix is small and already
designed (cli-footgun-inventory O1, absorbing standin-finish-race +
job-store-reliability), and it protects every later change from re-dispatch
churn. Then **O2** as one small PR (the validator is ~50 lines in the add
path plus the chat enqueue site). O3/O4 wait: O3 overlaps the send-log
design, O4 is a quality-of-life audit tool — both better as separate jobs
if the digest shows they still matter after O1 lands.

Nothing here needs the GPU or an owner decision except that O1–O4 become
real work — Nathan picks from the 08:00 digest.