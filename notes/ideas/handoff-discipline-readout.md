# handoff-discipline-readout — resumes followed the handoff; the scaffold's queue dump is the one thing working against the rule

Think job (idle-time readout, 2026-12-02). Question: since EVB-27 made the
photo swap window automatic, did return rounds follow "First thing on return"
or re-plan? What are the failure modes? And which format rule keeps resumes
cheap?

## Sources

- `~/.local/state/jarvis/swap.log` (3,949 lines, 2026-11-05 → 11-19; no
  window logged after 11-19 16:15 — no photo work since).
- The only two archived handoffs: `notes/archive/brain-handoff.md` (Nov 12
  avatar, EVB-27 era) and the EVB-7 one (Nov 8, manual window) preserved in
  commit 8f388bc.
- Return-round notes: `agent-2026-11-08.md` (EVB-7 verify round),
  `agent-2026-11-12.md` (avatar 03:34, Phase-4 gate 23:35),
  `agent-2026-11-13.md` (game-window debug).
- `docs/brain-swap.md` (protocol), `docs/agent-run.md` ("Photo window"),
  the scaffold in `scripts/jarvis-swap` (`cmd_handoff`), one sampled
  continuation (`jobs/chat-1794474399-e223/continuation.md`, 21 lines).

## Did return rounds re-plan? No — in every observed case they resumed.

1. **EVB-7 (Nov 8, manual window).** Return round's own words: "continuation
   round per the handoff — verify the manual photo window (acceptance #4) and
   close EVB-7." Did exactly the handoff's if/else: verified `.sent` marker,
   closed board + job, archived the handoff. (agent-2026-11-08.md:281)
2. **Avatar (Nov 12, EVB-27 era).** Window 03:28:09→03:29:31 (73 s for two
   photos); return round at 03:34 inspected the two candidates, set the
   avatar, archived the handoff. (agent-2026-11-12.md:46-58)
3. **Capability windows (for=image.generate)** never use the handoff file at
   all — resume is the per-job `continuation.md` + switchboard wake, a
   stricter path. The 23:35 gate round (agent-2026-11-12.md:151-160) resumed
   from its continuation, found the cause of a burned window (below), purged
   it and PASSed the gate — failure handling, not re-planning.

Caveat: the handoff-file sample is n=2 (only two windows had a handoff in
EVB-27 era; capability windows use continuations instead). The continuation
path is the more-exercised one and it is mechanically enforced: `jarvis-jobs
yield` refuses an empty "In flight"/"Next steps" (invariant 8), so the woken
round *has* the exact next step. The sampled avatar continuation is 21 lines,
dense, and literally says "no re-planning."

One nuance worth keeping: the avatar handoff's "First thing on return"
addressed the *parent* job ("I only verify it happened and archive this
file"), but the next brain round that actually ran was the *follow-up* job
(fu-avatar-moth-amber, higher priority). It did the right thing anyway — but
the lesson is that "First thing on return" should name the job that will
actually run next, not the job writing the handoff.

## Failure modes (from swap.log; all bounded, the brain was never lost)

1. **Stale capability messages burn the 2 h max window** (Nov 12 19:43–21:43):
   3 leftover `cap.image.generate` messages from a pre-F7 resourced build
   (vlmserver.Stop deadlock) kept the queue depth at 3, so the window never
   drained and the brain sat off for the full MAX_WINDOW with zero output.
   The window mechanics worked; the queue data was stale. Fixed by purging
   + redeploying in the next round.
2. **Window flapping** (Nov 12 10:20–14:29): six OUT/IN brackets in four
   hours on a depth-1 queue, closes alternating drained / game-stream /
   "brain job waited 20m." Each bracket ≈ 2 min of brain downtime, and one
   stuck job was reported as "ready and waited 522h56m" (it held
   MAX_BRAIN_WAIT against a fresh re-open). MIN_WINDOW 2 m does not damp
   re-opens of a queue that never empties.
3. **First `in` fails the API check** (recurring, Nov 12–13):
   "ERROR: API check failed (curl)" ~17–25 s after brain start, retry 20–30 s
   later passes. Container is up before the model is ready. Bounded, noisy.
4. **Pre-EVB-27 leftovers** (Nov 5–7, for contrast): VRAM wait timeout after
   `docker stop` (the zombie engine, 3995 MB still held — the EVB-7 root
   cause), repeated "could not flip X to igpu" on a stale requeue CLI, and
   windows that stranded the brain off until a manual `in`. EVB-27's design
   (controller owns the bracket, executor runs as code, maintain window
   re-arms at deadline) eliminated exactly these: every post-11-11 window
   closed itself.
5. **Round-guard abort spam on game keepalives** (Nov 13/18/19): the 60 s
   keepalive retry hits "ABORT: local round … in flight" every minute while a
   long round runs; it lands between rounds eventually. By design, but it is
   the noisiest log pattern now.

## The format rule that keeps resumes cheap — and the one deviation

The rule, stated in three places: "First thing on return — one or two lines;
do NOT re-plan — the point is to resume, not restart thinking"
(`docs/brain-swap.md`, scaffold comment) vs "2–3 lines each" (CLAUDE.md).
The discipline that makes it work is mechanical, not hortatory: invariant 8
(yield refuses empty continuations) + the handoff being a *pointer* to the
durable per-job continuation.

**Deviation found: the scaffold auto-fills `## Queue at handoff time` with
`jarvis-jobs list | head -25`.** Both archived handoffs carry a ~25-line
queue dump. It (a) busts the line budget ~10×, (b) is stale by construction
(the window flips the batch to priority 1000 and drains it before the brain
returns), and (c) hands the return round a queue that no longer exists —
exactly the re-planning bait the rule exists to prevent. Every brain-written
section (In flight, Photo window, First thing on return) in both archived
files was 2–4 lines and compliant; the tooling, not the brain, is the
offender. Secondary drift: CLAUDE.md tells the brain to fill an "In flight"
section that the scaffold does not contain (it has "Jobs in this window"),
and the "2–3 lines" vs "one or two lines" wording differs across the three
sources.

## Options / next steps

1. **Remove the queue snapshot from the scaffold** (or gate it behind a
   flag). The return round has `jarvis-jobs list` one command away; the
   snapshot only adds staleness and tokens. Scaffold-only change in
   `scripts/jarvis-swap`, no behavior change.
2. **Add `## In flight` to the scaffold** so the template matches what
   CLAUDE.md tells the brain to fill, and unify the line budget to one
   canonical phrasing ("2–3 lines each, resume not re-plan") in
   `docs/brain-swap.md`, the scaffold comment and CLAUDE.md.
3. **Keep the return-round contract as-is** (runbook step 8: read handoff →
   First thing on return → verify → archive to notes/archive/). The evidence
   says it works; don't touch it.
4. *(Adjacent, not handoff discipline)* window churn on non-draining queues:
   a message-age check or a Discord ping when a window has been open >5 min
   with no drain would have caught the Nov 12 2 h burn automatically. That is
   resourced policy, a separate decision.

## Recommendation

Do 1 + 2 in one small `scripts/jarvis-swap` change (scaffold + docs wording):
the resume discipline itself is sound and enforced, and the single artifact
actively working against the "2–3 lines" rule is the scaffold's own 25-line
queue dump. Leave 4 for the digest to decide separately.
