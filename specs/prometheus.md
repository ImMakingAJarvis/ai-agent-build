---
id: prometheus
name: Prometheus
summary: Scrapes the engines, workers, exporters, switchboard, resourced, token ledger and jobsd; 180-day retention.
group: monitoring
kind: container
status: active
compose: [prometheus]
ports: ["9090"]
health: http://prometheus:9090/-/healthy
docs: [docs/services.md]
depends_on:
  - to: engine
    why: "llama_engine job (the brain's /metrics at jarvis-engine:8080 — strata:* on Strata, llamacpp:* on the llama.cpp rollback)"
  - to: node-exporter
    why: "host metrics"
  - to: nvidia-exporter
    why: "GPU metrics"
  - to: token-ledger
    why: "all-time token counters"
  - to: switchboard
    why: "switchboard_* metrics"
  - to: resourced
    why: "lease and window metrics"
  - to: jobsd
    why: "jobsd_* metrics (jarvis-jobsd:9113 — outbox pending, doorbell publishes, mirror errors, relay pass duration)"
  - to: kafka
    why: "kafka_* exporter metrics (jarvis-kafka-exporter:9308)"
---

## Purpose

The metrics store behind Grafana. Retention 180 d (long enough for
per-month buckets; the all-time token total lives in the token ledger).

## Interfaces

- UI/API on :9090; `/-/healthy`.

## Configuration

- `docker/monitoring/prometheus/prometheus.yml` (mounted). Scrape targets
  use **container names**, not compose aliases. The `jobsd` job scrapes
  `jarvis-jobsd:9113` — jobsd publishes no host port, so the scrape is
  compose-network only (same for its `/healthz`).
- The brain job (`llama_engine`, jarvis-engine:8080) sends a Bearer key:
  Strata gates `/metrics`. The key file is mounted read-only from
  `/var/lib/jarvis/engine/strata-api-key` to `/etc/strata-key/` and
  referenced via `authorization.credentials_file`. Without it the target
  answers 401 and stays down.

## Data

- Named volume `prometheus_data`.

## Deploy

    docker compose up -d prometheus      # config change: docker compose restart prometheus

## Verify live

    curl -s 127.0.0.1:9090/-/healthy
    curl -s '127.0.0.1:9090/api/v1/targets' | grep -o '"health":"[a-z]*"' | sort | uniq -c

## Failure modes

- Targets on a compose alias the recreated worker lost (2026-10-29,
  PR #113).
- Quoted metric names with colons parse as strings in PromQL — write
  them unquoted.
- A bind-mounted config rewritten in place (new inode) while the
  container runs — the container keeps serving the old unlinked inode
  (visible as `…//deleted` in `/proc/self/mountinfo`) and reload picks
  up nothing. `docker compose up -d --force-recreate` the service
  (found 2026-11-22: the kafka job was absent for 11 days this way).
