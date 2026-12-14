# brain-toolcall-reliability — 0 protocol-level failures in 30.5k calls; 2.9% execution failures that climb ~3× as context fills

Think job, 2026-11-26. Feeds the tool-use axis of the gate in
`notes/ideas/brain-upgrade-gate.md` (today that axis is `agent-local
check` PASS — one Bash call, one try, no rate).

## Method

One Python pass (~3 min) over every brain transcript in
`~/.local/share/jarvis/jobs/` (562 rounds, Oct–Nov 2026, 9 GB of
Claude Code stream-json), counting API requests (`message_start` +
`input_tokens`), tool_use blocks, `tool_result is_error`, stream
`error` events, result subtypes, and retries (identical-input repeat of
the last failed call). The scan script was ephemeral (`/tmp/tcrel.py`
this round) — it is the seed for a permanent tool if this becomes work.

## What we found

**Scale:** 562 rounds, 26,569 API requests (47.3/round), 30,511 tool
calls (54.3/round; Bash 73%, Edit 12%, Read 11%).

**Protocol-level malformed tool calls: 0 observed in 30.5k calls.**
No stream error events, no unknown-tool rejections, no validation
failures in any transcript. Two honesty caveats:
1. The engine runs with `--log-disable` (docker-compose.yml, engine
   service), so server-side parse failures are *invisible* — a tool call
   the model mangles and the harness silently recovers would not show
   here.
2. 190/562 transcripts (34%) end with no `result` event (killed
   mid-round or older harness), so round-level completion is only
   measurable over the 372 that have one.

**Tool-execution failures: 889 → 2.91% per 100 calls (158 per 100
rounds).** Class breakdown:

| class | n | what it is |
|---|---|---|
| exit_code | 743 (84%) | command failed (grep no-match, test fail, traceback) — the agent iterating, not a model defect |
| other_error | 74 | mostly context-guard blocks (`Blocked: sleep 45…`) — harness, not model |
| notfound | 52 | `String to replace not found` (Edit) — genuine model error (stale file state) |
| other | 20 | `File does not exist` / wrong path — genuine model error |

So ~1.3 pts/100 calls are model-attributable, ~1.6 pts are environment
(commands, guard). Monthly: 2.35 → 3.01 per 100 calls (Oct → Nov), a
mild rise confounded with heavier work (20 → 78 calls/round).

**Where it spikes with context size** (error rate of requests by
`input_tokens`): **3.27% at <20K → 5.52% at 20–40K → 9.52% at 40–60K**
(n=63 — thin, one or two bad jobs move it). Above 60K there are only 28
requests total: the context guard (nudge 65/75%, block 85%,
docs/context-window.md) keeps real rounds out of the worst region. The
region 40–80K is therefore *both* the observed slope's steepest part
*and* the least-tested part of real operation.

**Retry/recovery:** 0 identical-input retries; 675 same-tool retries
with changed args — the brain adapts rather than repeats. 260 of 261
rounds with a tool error still reached a success result. Failure is
cheap today; the loop has no stuck-detection, it just trusts the model
to adapt.

## Options (concrete, in suggested order)

1. **Instrument first (cheap, no window).** Drop `--log-disable` (or
   `--log-destination /var/lib/jarvis/engine.log`) so server-side
   malformed-tool-call parse failures are visible; add a per-round
   tool_calls/tool_errors pair to `jarvis-stack-status` or a nightly
   CSV (the /tmp scanner is the prototype). Without this, "0
   malformed" stays an unprovable claim and any model swap's baseline
   is blind to its most likely failure mode.
2. **Tool-protocol battery in `bench/coding/`** (new runner, same
   OpenAI-endpoint style): scripted multi-turn conversations that must
   use tools (Bash/Edit/Read on a fixture repo), ~500 calls. Count:
   malformed JSON (needs #1's server log or client-side inspection),
   unknown tool, invalid args, truncated calls at max_tokens, duplicate
   calls, calls after task completion. Runs against :11434 with the
   brain up — costs nothing, exactly like the coding battery's step 0.
3. **Harness-level mini-job battery:** 10 scripted mini-jobs through
   `agent-local -p` (edit file, fix failing test, make a branch, …) —
   the real path, not a simulation. Measure completion, error rate,
   stuck (identical consecutive retry) count.
4. **Context-decay sweep:** same tool task padded to 25/50/75/100%
   fill; measure the slope. This is the axis the upgrade-gate's needle
   sweep does *not* cover (needle proves recall, not tool competence,
   under load).
5. **(Fix, not gate):** make the loop record why a round has no
   `result` event (kill vs natural exit) so completion is measurable
   over 100% of rounds, not 66%.

## Proposed gate thresholds (add a "Tool calls" row to the
brain-upgrade-gate table)

| check | 27B baseline | candidate gate |
|---|---|---|
| Protocol malformed (500-call battery) | 0 (unproven; needs #1) | 0 — hard fail |
| Invalid-arg / unknown-tool rate | ~0 observed | ≤ 2% per 100 calls |
| Tool-execution failure (fixture tasks) | 2.9% per 100 calls | ≤ 4% per 100 calls |
| Mini-job completion | not measured (run baseline first) | ≥ 9/10 |
| Stuck: identical consecutive retries | 0 | 0 |
| Error rate @ ≥75% context fill | 9.5% @40–60K (thin n) | ≤ 2× its own <25% baseline |

## Recommendation

Do #1 + #2 this quarter (one small PR: compose flag + a
`bench/coding/run_toolcalls.py` mirroring `run_exercises.py`), run both
against the 27B to get the *first* baseline — the coding battery's step
0 argument applies verbatim, we have no tool-call number today, only
this one-off scan. Then wire the table's "Tool calls" row into the
upgrade gate, replacing `agent-local check` (keep it as the 30-second
smoke test it was always). The risk this protects against is
asymmetric: a MoE swap that scores equal on the coding battery but
mangles tool JSON at 5% would still *look* fine to every existing check
and would only surface as slow, flaky rounds in production.
