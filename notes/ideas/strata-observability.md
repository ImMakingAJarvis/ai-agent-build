# strata-observability — what the Strata brain exposes, what Grafana charts, and the gaps left

Think job, 2026-12-09/10. The brain switched to Strata 0.2.29-cuda13 serving
`qwen4-35b-a3b-ud-iq4_xs` (MoE + MTP drafting), and this week's PR #332
(`1987867` strata tracking + `bd0f3a2` gauge fix) moved the metrics plumbing
onto the new engine. This note is the **metrics plumbing** readout — distinct
from `monitoring-in-production` (whole stack) and `engine-behavior-budget`
(VRAM/throughput budgets). All facts below verified live against Prometheus
(127.0.0.1:9090), the engine (/metrics) and origin/main this round.

## 1. What is measurable about the new engine

Strata's `/metrics` (container `jarvis-engine:8080`, host `127.0.0.1:11434`)
is **Bearer-key gated** and **content-negotiated**: with
`Accept: text/plain` it returns Prometheus exposition; without it you get one
giant JSON status blob (specs/engine.md documents this; a plain `curl` shows
the JSON and can look "broken"). What each side carries:

**Prometheus-exported (text format, scraped every 15 s):**
- `vllm:*` — `prompt_tokens_total`, `generation_tokens_total`,
  `prefix_cache_hits_total`/`prefix_cache_queries_total` (cache hits),
  `kv_cache_usage_perc` (KV), `num_requests_running`/`waiting`,
  `num_preemptions_total`, TTFT / inter-token / e2e latency histograms, and
  `spec_decode_num_draft_tokens_total`/`..._accepted_total` — the **MTP
  draft acceptance rate** (JSON shows ~75% accepted: 501/662 on the last
  request).
- `strata:*` — `last_decode_tok_s` (the gauge that works; ~303–325 tok/s
  right now), `live_tok_s` (reads 0 between bursts — why #332 switched the
  gauge), `live_prefill_tok_s_mean` (~4600 tok/s), `live_prompt_read`,
  `live_slots`, `live_state`, `totals_prompt_seconds_total` /
  `totals_decode_seconds_total` (busy fraction), `engine_max_context`,
  plus gpu_util/mem/temp/power, cpu, ram.

**JSON-only (not in Prometheus):** per-request records for the last 500
requests (`decode_tok_s`, `prompt_ms`, `reused` tokens, `hit_rate`,
`drafts_offered/accepted`), the **conversation cache** stats (parked/restores/
evictions, 225.9M reused of 232.2M prompt tokens = ~97% reuse), MoE expert
slot counts (config only), PCIe rx/tx.

**MoE routing: not measurable anywhere.** Strata exports expert *capacity*
(10240 slots, 16.6 GiB cache) but no per-expert routing/utilization series.
That is an engine-side gap — nothing on our side can chart it until Strata
exports it.

**Token cumulatives across restarts:** token-ledger (`jarvis_tokens_total`,
`jarvis_token_ledger_engine_up`, `..._last_poll_timestamp_seconds`) folds
whatever counters the scrape finds — `internal/tokenledger` prefers
`llamacpp:*` names and falls back to `vllm:*` per counter, so it spans the
swap without a migration. It scrapes brain **and** iGPU with the key.

## 2. What Prometheus / Grafana actually scrape and chart

Scrape side (specs/prometheus.md, verified): job `llama_engine` →
`jarvis-engine:8080/metrics` with `authorization.credentials_file`
(`/etc/strata-key/strata-api-key` ← host `/var/lib/jarvis/engine/strata-api-key`,
prometheus runs as uid 1001 to read the 0600 mount). `up{job="llama_engine"}=1`
and strata:/vllm: series are seconds fresh. Retention 180 d. **No scrape job
for the iGPU engine** (jarvis-engine-igpu:11435) — its metrics reach only the
token-ledger totals, never the TSDB.

Chart side (file-provisioned Grafana, live container md5-matches the
`docker/monitoring/...` copy): rows GPU Overview / System CPU&Memory / System
Disk / GPU Power&Clocks / Model Run Info. The engine panels:
- **Token Throughput**: `rate(vllm:generation_tokens_total[5m])`,
  `rate(vllm:prompt_tokens_total[5m])`, gauge `strata:last_decode_tok_s`.
- **Eval Time (busy fraction)**: `rate(strata:totals_decode_seconds_total[5m])`,
  `rate(strata:totals_prompt_seconds_total[5m])`.
- **Cumulative Engine Tokens**: `vllm:prompt_tokens_total`,
  `vllm:generation_tokens_total`, `vllm:prefix_cache_hits_total`.
- **Model Run Info** stats: `model_current_name/family/quantization`,
  `model_vram_bytes`, `model_params_billions`, `model_context_length`,
  `model_size_bytes`, `model_loaded` — all from `jarvis-worker:9101`, live
  and showing the qwen4-35b model.

**Old llama.cpp names: none left.** Both dashboard copies on origin/main and
the live Grafana have **zero** `llamacpp:` queries (migrated by `efb549f`,
`1987867`, `bd0f3a2`). The `llamacpp:*` series survive only as stale TSDB
history (no live series — verified `timestamp()` returns nothing), so any
panel or ad-hoc query on them is blank, and queries spanning the 12-08 swap
show a discontinuity. The only intentional `llamacpp` refs left are
token-ledger's dual-name fallback and rollback-path docs. One caveat: the
long-lived `phase-reel-web` worktree still carries the pre-migration JSON —
merging that branch as-is would regress the dashboard.

## 3. Gap list

1. **Dashboard copies diverged — the historical row is not live.** Root
   `grafana/dashboard.json` (39 top-level panels) has the "Tokens
   (historical)" row (`bb9dc23`, Nov 7: all-time stat + per-day/week/month
   `increase(jarvis_tokens_total[...])`); the provisioned copy Grafana
   actually loads (31 panels, md5-verified against the container) has **no**
   `jarvis_tokens_total` panel at all. The all-time token story is invisible
   on the live dashboard.
2. **Exported-but-uncharted series**: `vllm:kv_cache_usage_perc`, the TTFT /
   ITL / e2e histograms, `spec_decode` MTP acceptance, `num_preemptions_total`,
   prefix-cache hit *ratio* (hits/queries), `strata:live_slots`.
3. **No iGPU scrape job** — engine-igpu's llamacpp:* metrics never reach
   Prometheus/Grafana.
4. **JSON-only richness unexported**: conversation-cache park/restore/evict
   behaviour, per-request history. Useful for the loopd/snapshot story but
   needs a bridge or upstream export.
5. **MoE routing** — not exported by Strata at all; upstream wish, not our
   work.
6. **Doc drift**: docker-compose.yml's engine comment still says "/metrics
   stays keyless" (contradicts specs/engine.md + the Bearer config right
   below it); stale `llamacpp:*` history in the TSDB is unlabelled — note the
   swap time somewhere if long-horizon queries matter.

## 4. Options

- **A — Sync + extend the dashboard (small, JSON-only PR).** Make the
  provisioned copy the single source of truth: restore the Tokens
  (historical) row into it, re-sync (or delete) the root copy, and add
  cheap panels from series already exported: KV cache usage, TTFT p95, MTP
  acceptance ratio (`rate(accepted)/rate(offered)`), prefix-cache hit ratio.
  Verifiable in Grafana within minutes of a restart.
- **B — Scrape hygiene (tiny).** Add the igpu scrape job; fix the stale
  compose comment; optionally an alert on `up{job="llama_engine"}==0` or
  `jarvis_token_ledger_engine_up==0` (catches key-rotation breakage, which
  otherwise shows up as silent 401s).
- **C — Conversation-cache / per-request bridge (medium).** An exporter (or
  a token-ledger extension) that turns the JSON status into series
  (parked/restores/evictions, reuse ratio). Only worth it if Nathan wants
  cache-behaviour charts, not just totals.
- **D — MoE routing metrics.** Blocked upstream; record as a wish for the
  Strata issue tracker, no repo work.

**Recommendation:** A now (it closes the one actually-visible hole — the
historical row silently missing — and four panels for free from existing
series), B folded into the same PR since it is a few lines, C/D parked in
this note for the 08:00 digest decision. Siblings: `brain-end-state.md`
(where the brain is going), `model-lineage-readout.md` (what shipped),
`alerting-design.md` (would own B's alert half if it grows).