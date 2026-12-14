# token-ledger-readout — 19 days of real numbers (1.29B brain tokens, 96% cache), but the ledger is write-only: no panel reads it, and per-job attribution still doesn't exist

Read back on 2026-11-26 from: `~/.local/share/jarvis/token-ledger/state.json`,
`internal/tokenledger/` + `cmd/token-ledger/main.go`, Prometheus (180 d
retention, 15 s scrape), `jobs.jsonl` (255,893 lines), the Grafana dashboard
JSON, and the 2026-11-20 `agent-cost-ledger` note.

## What the schema stores and retains

- **state.json (576 bytes, forever):** 2 engines × 3 kinds
  (`prompt`, `generated`, `prompt_cached`) × `{last, cumulative}` = 12
  numbers. All-time cumulatives, folded across engine restarts (a counter
  going backwards = restart, new value added on top). **No timestamps, no
  history, no per-job or per-day rows.** Atomic rewrite every 15 s; deleting
  the file resets history; it never grows.
- **Prometheus (180 d retention):** the 6 series `jarvis_tokens_total{engine,kind}`
  (never-resetting counters) plus `jarvis_token_ledger_engine_up` and a
  last-poll gauge. This is where the day/week/month resolution lives
  (`increase[1d|1w|1M]`) — for 180 days, then only the headline total
  survives (in state.json).
- **Per-job: nothing.** The job store's `input_tokens`/`output_tokens`
  columns exist but are dead — exactly 3 rows have values (all 2026-10-21,
  6–30 tokens each, sonnet CLI path). Cost note lever 2 ("per-round token
  accounting") has not landed. The ledger itself is engine-global by design;
  it can never answer "tokens per job class".

## The real numbers (ledger started 2026-11-07, ~19 days)

| window | brain prompt (new prefill) | brain generated | brain cache reads | igpu (all) |
|---|---|---|---|---|
| all-time | 50.7 M | 20.8 M | 1.244 B | 1.15 M prompt / 54.9 K gen |
| 14 d (11-12→26) | 27.3 M | 12.9 M | 719 M | 305 K / 26.7 K |
| 7 d (11-19→26) | 18.1 M | 10.1 M | 529 M | 291 K / 26 K |

- **Week-over-week it's accelerating, not steady:** vs the cost note's
  11-13→20 week (11.2 M prefill / 4.0 M gen / 243 M cache): prefill **+61 %**,
  generated **+152 %**, cache reads **+118 %**. Daily generated peaked at
  ~2.0 M on 11-24 (vs ~0.8 M/day in the first week). The cost note's
  "~$5/week" power estimate is stale; the recent run rate implies roughly
  double the variable (generation) component.
- **96.1 %** of all-time prompt-side traffic is cache reads (96.7 % in 7 d) —
  same shape as the cost note's 95.5 %, now confirmed at 19-day scale. The
  dominant "consumer" is structural: the agentic loop re-sending context
  every turn, not any one job.
- **Engine split:** iGPU (helper) ≈ 2.2 % of brain prefill, 0.3 % of
  generated. Brain is everything.
- **Daily shape (generated):** two zero days, 11-15 and 11-17 (brain idle or
  down — consistent with the MOE testing window); a prefill bump on 11-19
  (1.84 M vs ~1 M neighbors) that matches the 600-reclaim restart storm's
  session bootstraps (~600 × ~2 K new prefill); heaviest days 11-23/24.
  Top *identifiable* consumer events: the 11-23/24 work burst, then the
  11-19 storm (visible in prefill, invisible in generated — each kill died
  in ~3 s). Per-job names: unmeasurable, by the gap above.

## Who reads it

**Effectively nobody — the ledger is currently a write-only monument.**

- Prometheus scrapes it (the only consumer that stores anything).
- **Grafana: zero panels reference `jarvis_tokens_total`.** The
  "Cumulative Engine Tokens" panel reads raw `llamacpp:prompt_tokens_total` —
  the *resetting* engine counter, the exact bug PR #187 (2026-11-07) built
  the ledger to fix. The brain last restarted ~11-23 (Up 38 h at snapshot),
  so the panel's "cumulative" has been showing only the last 3 days' count.
  The spec's claim ("Grafana shows the historical all-time total") is
  aspirational, not implemented.
- The 11-20 cost note queried it once. No alerts, no dashboard cost card,
  no digest, no watchdog touches it.

## Options

1. **Repoint the Grafana panels at `jarvis_tokens_total`** (cumulative panel
   → the ledger series; add an `increase[1d|1w|1M]` bucket panel). ~10 min:
   dashboard JSON + Grafana reload. Makes the ledger's original purpose
   real and kills the silent reset-bug in the panel.
2. **Per-round token accounting** (cost-note lever 2): the SDK result event
   already carries usage — write it into `state.json` + the existing
   (dead) `input_tokens`/`output_tokens` columns in `jobs.jsonl`. This is
   the *only* path to tokens-per-job-class; the ledger can't do attribution.
3. **Daily snapshot line in state.json** (timestamp + the 6 cumulatives):
   makes the file self-describing past the 180 d Prometheus window and
   immune to a Prometheus wipe. A few lines; existing fields untouched.
4. **Set `JARVIS_POWER_RATE`** (cost-note lever 3, 5 min, no code) so the
   `kwh` already in the job store becomes dollars; combined with #2, $/job
   and $/class become lookups.
5. *(optional)* Prometheus alert: brain 1 d token rate > 3× the 14 d
   average. Would have flagged both the 11-19 storm's prefill bump and this
   week's volume doubling.

## Recommendation

Do **#1** as the small immediate fix (a panel is quietly showing a
resetting counter — the ledger's data is invisible today). Queue **#2** as
the real follow-up to the cost note: it's what "tokens per job class"
actually requires, and the schema half of it (the columns) already exists.
Ride **#3** and **#4** along with #2 (both are minutes of work); #5 only if
the volume keeps climbing. No changes to the ledger itself are needed —
after two weeks of running it has parsed, folded and survived restarts
without a single lost counter.
