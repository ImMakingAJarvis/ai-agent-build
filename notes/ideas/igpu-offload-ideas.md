# igpu-offload-ideas — offload the *reading*, not the *reasoning*: five brain-round tasks that fit the iGPU 3B

Think job 2026-11-23. Question: which brain-round tasks could move to the iGPU
helper (Qwen2.5-3B, :11435), with a quality bar per task and the brain cost it saves.

## What I found

**What a brain round costs (measured, not estimated).**
- Average completed round: **0.267 kWh ≈ 3.5¢, 6–15 min wall clock**
  (notes/ideas/agent-cost-ledger.md: 134 completed jobs / 38 kWh over 7d).
- The heavy recurring ones: `audit-weekly-2026-11-23` ran **38 min, 0.249 kWh,
  22 MB transcript**; a chat fix round 38 min / 0.17 kWh; think rounds 6–14 min /
  0.03–0.08 kWh. Brain lifetime ledger: 16.05M generated tokens; the iGPU helper:
  **50K** — the 3B is almost idle today.
- The ledger note's headline: *"the waste is scheduler churn, not tokens"* —
  643 failed attempts in 7d, each one a full brain round that claimed context
  before dying.

**What the helper is and isn't** (docs/igpu-model-handler.md).
Qwen2.5-3B Q4_K_M, **32K ctx, prefill ~115 tok/s, decode ~13.2 tok/s, zero CPU
cores, zero VRAM, always on** (survives photo swap windows). Sweet spot: long
input → short structured output. A 30K-token read ≈ 4.3 min + 300-token output
≈ 23 s, all free of the 4090 and the CPU. Dory 4B was benchmarked and rejected
(3.56 tok/s, 3.8× slower) — the 3B stays the model.

**What already exists** (so the idea doesn't rebuild any of it):
- `llm.small` capability (summarise / classify / extract over files →
  result.json, with an `input_truncated` flag) — but its model is Qwen2.5-7B:
  the gpu placement needs a 6.5 GB VRAM lease, i.e. it **only runs while the
  brain is out** (swap window); the cpu placement is ~2 tok/s. So today there is
  **no fast batch-text lane that runs alongside the brain**.
- The helper already serves: voice LLM steps (while a worker is deep in a job),
  `jarvis-helper` setup questions, the `igpu-helper` mailbox identity, and the
  `!igpu` Discord command (small concrete owner tasks, e.g. "run
  jarvis-swap status and tell me what it prints").
- The 4-command pattern (submit → yield → wake) already gives park/wake
  mechanics for any capability.

**The gap in one line:** `llm.small` has no placement on the always-on :11435
endpoint. Adding one turns every offload below into a one-line
`jarvis-mq submit llm.small ...` instead of bespoke code.

## Candidates (task, quality bar, what it saves)

1. **Queue triage fan-out (parked/failed).** Today a triage round reads all 87
   parked + 63 failed specs into the brain's own window (think-parked-triage:
   9 min for the *think* version; a real triage round reads far more). Offload:
   one `classify` request per job (spec + state + transcript tail, 32K cap) →
   `{keep|requeue|skip|obsolete, reason ≤20 words}`. The brain reads a ~150-line
   table and decides. **Bar:** verdicts + reasons only; the 3B never moves a
   job; the brain re-checks every WAKE/REQUEUE (a wrong SKIP just leaves a job
   parked — cheap). **Saves:** ~1–2 MB of job specs out of the 128K window, and
   the forced 65/75/85% context-guard yields that multi-MB reads cause; the
   triage round becomes a table review.
2. **Weekly-audit digest — the single biggest item.** `audit-weekly` is the
   most expensive recurring round (39 min / 0.25 kWh / 22 MB), and most of it
   is reading notes and files. Offload: the sched-audit job fans out a
   `summarise` per notes bucket (done/system/asked/conversations + docs diff)
   *before* the brain round; the brain round reviews the digests. **Bar:**
   digests factual and flag, not judge — "orphan"/"stale" calls stay with the
   brain. **Saves:** brain round 39 → ~15 min, ~0.25 → ~0.08 kWh; makes the
   audit cheap enough to run more often than weekly.
3. **Status questions (voice/chat first pass).** "What's in the queue? Is the
   brain up?" costs a full 27B round (0.05–0.2 kWh, 6–40 min) when the answer
   is one line of `jarvis-stack-status`. Offload: the chat/voice path routes
   status questions to the helper first — it already carries the setup brief +
   live snapshot and is already instructed to say "not in my context" and hand
   off. **Bar:** answerable strictly from snapshot + brief; anything else hands
   off; log every deflection to measure the hit rate. **Saves:** a whole round
   per hit — biggest per-call saving on the list; frequency needs measurement
   from the chat logs.
4. **First-pass PR/diff summaries** for `done.md` lines and Discord
   notifications: diff ≤32K in → 3-line "what changed" out. **Bar:** factual,
   no invented claims; brain edits before anything is posted. **Saves:** small
   per event, systematic; keeps diffs out of the window after long rounds.
5. **First-pass notes drafting** (the `## HH:MM` conversation section,
   asked/done one-liners) from the transcript tail. **Bar:** verbatim-faithful,
   no new claims; brain reviews before the round ends. **Saves:** the weakest
   item — decode seconds plus taking note-writing out of the round's context
   budget (a draft could run in the Stop hook after the round). Option, not a
   first build.

**Not candidates:** triage *decisions* (driver/priority/requeue encode owner
intent — brain only); code review (a 3B misses too much; the reviewer flow with
sonnet/opus is the standard); multi-step debugging (the MoE-128K babysitting
job already autocompact-thrashed in the 32K igpu window — that is the ceiling;
the `!igpu` driver stays for fixed-script tasks); conversational fallback in
swap windows (the helper's existing job — batch work must not delay owner voice).

## What it saves in brain cost (framing)

The brain round's real costs are (a) **wall clock** — one round at a time per
driver, so every round avoided is Nathan's latency; (b) **context window** —
multi-MB reads trigger the 65/75/85% guard, forcing yields and extra resume
rounds; (c) **kWh** (~3.5¢/round — modest, the box is the heater). Offloading
attacks (a) and (b) directly and (c) modestly; it also touches the churn the
ledger note flagged — a cheap pre-flight pass (code checks first, 3B go/no-go
second) is a model-side attack on the 643-failed-attempts-per-week figure.
Measurable per round: `state.json` already carries duration + kwh, the ledger
tracks both engines' token counters, so audit-weekly before/after is a clean
A/B.

## Next steps (concrete, in build order)

1. **Add an `igpu` placement to `llm.small`** — a worker mode that POSTs to the
   existing `http://jarvis-engine-igpu:11435` instead of spawning a coprocess
   (`internal/models.Client` already takes a base URL; the gpu/cpu modes keep
   their coprocess). One `capabilities.yaml` entry + boundary comment (batch
   only, voice keeps priority, 32K cap → the `input_truncated` flag already
   exists). Small PR; the keystone for everything below.
2. **Pilot on audit-weekly** (biggest round, easy A/B): sched-audit fans out
   per-bucket digests before the brain round; compare state.json
   duration/kwh/transcript over two weeks.
3. **Pilot on triage:** the next parked/failed triage uses `classify` fan-out;
   brain keeps the decisions.
4. **Status-question router** in chat/voice: helper first, brain second,
   deflections logged; review the hit rate in the weekly audit.
5. (Optional) **Pre-flight go/no-go at claim:** deterministic checks first
   (engine up, no mmproj+image, ctx estimate), 3B verdict second; log its calls
   against actual failures to see whether it beats a coin flip.

**Recommendation:** build step 1 and pilot step 2. The igpu placement is small
and makes every later offload a config + one-line submit; the audit pilot is
the most expensive recurring round and the easiest to prove out. Hold #3–#5
until the pilot numbers land.
