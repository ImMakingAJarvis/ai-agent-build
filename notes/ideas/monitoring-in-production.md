# monitoring-in-production — the stack is scraped and retained, but half of it is unread and the incident-relevant half isn't there

Read back live (2026-11-25) from the running Prometheus (9090, all 10 targets `up`),
the two Grafana dashboards, and the compose/provisioning config. No code; findings +
options only.

## What is actually scraped and retained

`docker/monitoring/prometheus/prometheus.yml`: **10 scrape jobs, 15s interval, 180d
retention**, 832 distinct metric names, on a volume with ~222 GiB free. Retention and
disk are *not* the constraint here — the constraint is that nobody reads most of it.

| job (target) | what it carries | visualized? |
|---|---|---|
| `node` (9100) | CPU/RAM/disk/swap/net/pressure (281 names) | ✓ `dashboard.json` |
| `nvidia_gpu` (3001) | util/temp/power/fan/clocks/VRAM (8) | ✓ `dashboard.json` |
| `llama_engine` (11434) | model info, tok/s, tokens, slots, ctx fill | ✓ `dashboard.json` |
| `token_ledger` (9102) | all-time token cumulative (per day/week/month) | ✓ `dashboard.json` |
| `resourced` (9104) | swap window open/age, leases, VRAM/RAM held, queue depth | ✓ `machine.json` |
| `switchboard` (9103) | listeners, wakes, timeouts, forwards (6) | ✓ `machine.json` |
| `jarvis_worker` (9101) | `jobs_total`, `jobs_duration_seconds`, `jobs_*_cost_dollars`, live `llamacpp:*` | ✗ **no panel** |
| `rabbitmq` (15692) | 127 `rabbitmq_*` + 121 `erlang_vm_*` (aggregate) | ✗ **no panel** |
| `kafka` (9308) | topic depth/offset, consumer-group lag (8) | ✗ **no panel** |
| `prometheus` (9090) | self (179) | (self-monitoring) |

So **6 of the 9 non-self jobs are visualized**; `jarvis_worker`, `rabbitmq`, and `kafka`
have 180 days of retained data and **zero panels**.

## The four incident queries, scored

Framed against the one overnight incident on record (2026-11-19: a hung round held a
"running" job ~11 h, undebounced Steam detection flapped the game window — 127 DMs,
"game gets the GPU" violated, queue stalled). That is exactly a NoBrakes-night query set.

- **GPU margin** — ✓. `nvidia_gpu_mem_total_mb - used` = **~4.4 GB free now**; a free-VRAM
  gauge exists and is derivable. Fine.
- **Swap windows** — ✓✓. `machine.json` covers window open/age, opens/closed totals,
  active leases, VRAM/RAM held per device, lease wait, lease queue depth. Best-covered area.
- **Round sizes** — ⚠️ **gap**. The worker exposes `jobs_duration_seconds` (background-job
  wall-time, 2 completed, tagged `model=qwen3.8-27b queue=background`) and
  `jobs_*_cost_dollars`, but **no panel** reads them. The **local brain round's own wall-time
  and per-round context size are not metrics at all** — the context-window guard measures
  67K/128K but never exports it. A hung 11 h round (11-19) would be invisible in Prometheus
  today.
- **Queue depth** — ⚠️ **mixed**. RabbitMQ ready-depth is scraped but **aggregate-only — the
  exporter strips the `queue` label**, so you see "19.4k ready across 34 queues" and cannot say
  *which*. The **brain job queue** (the ready/parked/waiting/failed number `jarvis-stack-status`
  prints) is **not a Prometheus metric at all** — it's read straight from the store, so there is
  no historical curve and no alert on it.

## Two live anomalies the data flagged

1. **RabbitMQ backlog, unattributable.** `rabbitmq_queue_messages_ready` = **~19.4k and
   climbing a few/second**, across **34 queues**, with no per-queue label. The live path is
   Kafka (`jobs.cpu` 3.2k, `jobs.igpu` 393, `events` 31k total depth); this is likely the
   pre-Kafka shadow backlog. Cannot confirm the queue name from Prometheus because the label is
   stripped. → identify it, then drain/archive.
2. **Kafka lag is blind.** `kafka_consumergroup_lag` returns **empty** (no consumer groups
   reporting) even though `jobs.cpu` has 3.2k total messages. Note the `*_depth` metrics are
   *cumulative offsets*, not backlogs — so depth alone is misleading and lag is the right number,
   but it's currently unreadable. → confirm whether workers consume via groups and lag is wired.

## Zero alerting

The Grafana alerting provision file is **fully commented** (a sample); there is **no alertmanager
service and no Prometheus rules**. Nothing can warn on "GPU free-VRAM < 2 GB", "window open > 5
min", "brain `failed` queue climbing", or "round running > 30 min." For an unattended NoBrakes
night, a dashboard you must *manually* check is not a safety net — and the 127-DM flap was a
throttling failure, which monitoring can't fix but a thresholded+throttled alert could have caught
the stuck window.

## Options / next steps

1. **Add an "Agent ops" dashboard** from metrics that already exist but are unread: worker
   `jobs_duration_seconds` / `jobs_total` / `jobs_*_cost_dollars`, `llamacpp:n_busy_slots_per_decode`
   + `n_tokens_max` (engine busy + context fill), a RabbitMQ ready-depth row (per queue once
   labeled), a Kafka lag row. No new exporters — just panels on retained data. Highest value, lowest
   effort.
2. **Export the brain job queue as a metric** (ready/parked/waiting/failed/running/done). The
   agentjob store already holds these and `jarvis-stack-status` reads them; a tiny exporter (or the
   store exposing `/metrics`) makes "is `failed` climbing, how big is the backlog" queryable and
   alertable with history. The single most incident-relevant missing signal.
3. **Export the brain round's duration + context size.** The guard already measures prompt size per
   round; have it (or agent-run) emit a `jarvis_round_prompt_tokens` gauge + a round-duration
   histogram keyed by job id. Directly closes the "hung round invisible" gap from 11-19.
4. **Add a minimal alert set + a sink.** A few Prometheus rules (window open > 5 min; free-VRAM <
   2 GB while a game/stream is active; brain `failed` increase over 1 h; round duration > 30 min)
   bridged to the existing Discord-notify path **with throttling**. Decide alertmanager vs. a small
   rule→Discord bridge.
5. **Investigate + cut the RabbitMQ backlog.** Label the exporter by `queue`, confirm it's the
   pre-Kafka shadow, drain/archive it, and decide whether to keep scraping RabbitMQ at all post-cutover.
   Optionally drop the ~121 `erlang_vm_*` metrics (RabbitMQ Erlang VM internals) via
   metric_relabeling — pure noise here.

## Recommendation

Do **#1 and #2 first**: #1 re-uses retained data (no new exporters) and makes the three unread jobs
visible; #2 adds the one incident signal that is entirely absent (brain queue depth). **#3 and #4**
are the real NoBrakes-night hardening (round observability + alerting) and are the actual answer to
"what would I query at 3 a.m." **#5** is the cleanup/investigation the data itself flagged. Don't cut
retention or disk — 180d on a 900 GiB volume is cheap; the problem is attention, not storage.
