# Jarvis headline sensors in Home Assistant

Phase 7 publishes a small set of headline sensors from the Jarvis build
machine to Home Assistant via **MQTT auto-discovery**. Job-level views
(queue details, approvals, cost breakdown) stay in the Phase 6 dashboard;
Grafana keeps the hardware dashboards. HA gets:

| Entity | Meaning |
| --- | --- |
| `sensor.jarvis_queue_voice` | messages waiting in the `voice` queue |
| `sensor.jarvis_queue_fix` | messages waiting in the `fix` queue |
| `sensor.jarvis_queue_coding` | messages waiting in the `coding` queue |
| `sensor.jarvis_queue_background` | messages waiting in the `background` queue |
| `sensor.jarvis_current_job` | title of the job the agent is running now (`idle` when none) |
| `sensor.jarvis_loaded_model` | model loaded in the local engine |
| `sensor.jarvis_api_spend_today` | $ spent on API-dispatched jobs started today (UTC) |
| `sensor.jarvis_power_cost_today` | $ electricity cost of local agent jobs started today (UTC) |
| `sensor.jarvis_energy_today` | kWh sampled from local agent jobs started today (UTC) |
| `sensor.jarvis_gpu_temp` | GPU temperature (°C) |
| `sensor.jarvis_gpu_power` | GPU power draw (W) |

All entities live under one device, **Jarvis Agent**, and go unavailable
automatically if the publisher or broker drops (last-will + availability
topic).

Other HA housekeeping lives next to this file:
[`stale-entities.md`](stale-entities.md) — how to find and remove the
duplicate `unavailable` entities a re-provisioned Matter device leaves
behind.

## How it works

```
jarvis-ha (compose container, on Jarvis box)
  ├─ collects every 30s:
  │    RabbitMQ  → queue depths (QueueInspect)
  │    agentjob  → current running job (~/.local/share/jarvis/jobs/)
  │    engine    → loaded model (:11434 /v1/models or Ollama /api/ps)
  │    jobs.jsonl→ today's API spend (actual cost, else estimate)
  │    nvidia-smi→ GPU temp / power
  └─ publishes retained state to the RabbitMQ MQTT plugin (port 1883)
        homeassistant/sensor/<unique_id>/config  (auto-discovery, once)
        jarvis/sensor/<key>                      (values, every tick)
        jarvis/availability                      (online / offline)

Home Assistant (MQTT integration) ← picks up entities automatically
```

The broker is the existing `jarvis-rabbitmq` container with the
`rabbitmq_mqtt` plugin enabled — no new software. Port 1883 is exposed on
all interfaces in `docker-compose.yml` so the HA box on the LAN can
subscribe. **Authentication is required** — anonymous and `guest`
connects are refused (CONNACK rc=4; the `guest` user does not exist on
the broker). Verified 2026-12-21 with `scripts/mqtt_probe.py` on both
the loopback and LAN paths; full posture in `specs/rabbitmq.md`.

## One-time setup on the Jarvis machine

Done — `jarvis-ha` runs as the compose service `ha` (container
`jarvis-ha`, image `jarvis/jarvis-ha:local`), and the RabbitMQ MQTT
plugin is enabled. The old host unit `jarvis-ha.service` is legacy and
stays **disabled** — check health with:

```bash
docker logs --tail 20 jarvis-ha     # silence = healthy; errors repeat every 30s
docker inspect jarvis-ha --format '{{.State.StartedAt}} restarts={{.RestartCount}}'
```

## Status (verified live 2026-12-21)

- **Publisher: working.** An authenticated subscribe from the LAN address
  (`python3 scripts/mqtt_probe.py auth 111.1.2.27`) received all eleven
  value topics plus `jarvis/availability` within one 30 s cycle.
- **Auth posture: anonymous refused.** Credential-less and `guest`/`guest`
  CONNECTs are rejected (rc=4) on both paths; only broker credentials can
  connect — so the MQTT integration below needs the credentials, as its
  step 1 says. Re-check anytime with the three `scripts/mqtt_probe.py`
  commands in `specs/rabbitmq.md` "Verify live".
- **Home Assistant side: NOT set up.** HA has no MQTT integration and
  shows no `sensor.jarvis_*` entities, so nothing consumes the sensors
  yet. The setup below is still owed.
- **Discovery configs missing on the broker — retained configs do not
  survive a broker restart.** Evidence (2026-12-21): jarvis-ha started
  01:03:14 UTC and re-published the discovery configs (no error logged);
  the broker restarted 01:24:47 UTC; a subscribe to `homeassistant/#` at
  10:00 UTC found none, while `jarvis/availability` (re-published every
  30 s) was present. Same symptom as the 2026-12-14 check, where live
  fan-out was also intermittently dropped. Workaround:
  `docker compose restart ha` after any broker restart. Tracked in
  improvement proposal `imp-20261214-bd67ff`.

## One-time setup in Home Assistant

_(Not done yet — this is what the proposal above tracks.)_

1. **Add the MQTT integration** — Settings → Devices & Services →
   Add Integration → **MQTT**:
   - Host: the Jarvis machine's LAN address (the one HA already uses for
     the voice service)
   - Port: `1883`
   - Username / Password: the RabbitMQ credentials
     (`RABBITMQ_DEFAULT_USER` / `RABBITMQ_DEFAULT_PASS` from the
     docker-compose env — the same user the AMQP traffic uses)
2. **Verify** — the eleven `sensor.jarvis_*` entities appear under the
   *Jarvis Agent* device. They update every ~30 s.
3. **Add the dashboard card** — `dashboard-snippet.yaml` in this folder
   adds one card: a **Jarvis Dashboard** button that opens the Phase 6
   dashboard (`http://<jarvis-host>:8080`) in a new tab, plus a glance of
   all headline sensors. Replace `<JARVIS_HOST>` before pasting.

## Tuning

Environment for `jarvis-ha` (override in the service unit or
`/home/agent/.config/jarvis/agent.env`):

| Variable | Default | Meaning |
| --- | --- | --- |
| `HA_MQTT_URL` | `mqtt://localhost:1883` | broker URL |
| `HA_MQTT_USER` / `HA_MQTT_PASS` | – | broker credentials |
| `HA_TOPIC_PREFIX` | `jarvis` | value topic prefix |
| `HA_ENGINE_URL` | `http://localhost:11434` | model engine URL |
| `HA_PUBLISH_INTERVAL` | `30s` | publish cadence |
| `HA_GPU_CMD` | `nvidia-smi` | nvidia-smi path |

## Troubleshooting

- **Entities never appear in HA**: HA can't reach the broker. From the
  HA box: `mosquitto_pub -h <jarvis> -p 1883 -u jarvis -P <pass> -t test -m hi`
  (or check the MQTT integration's logs). Then check
  `docker ps` shows `jarvis-rabbitmq` and `ss -tlnp | grep 1883` on the
  Jarvis box.
- **Entities stuck "unavailable"**: the publisher or its MQTT connection
  is down — `docker logs --tail 20 jarvis-ha` (a `publish:` line every
  30 s means the broker connection is failing).
- **Queue sensors missing a queue**: a queue that has never been declared
  in RabbitMQ is skipped (e.g. `fix` until a fix job is enqueued).
