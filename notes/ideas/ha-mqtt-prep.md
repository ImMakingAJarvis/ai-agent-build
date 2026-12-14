# ha-mqtt-prep — Pre-flight for kafka phase 4 (mosquitto + rabbitmq retirement): only the MQTT half is ready; the retirement is sequenced ahead of the cutover that hasn't happened

**TL;DR** — `kafka-mqtt` sits at the head of the ready queue but its
precondition (phase 3, per-family cutover) has not happened: the KQUEUE
switch does not exist in `internal/queue`, the phase-2 dry-run gate is
red at 15.2 h/168 h, and `kafka-cutover` is parked on the approval
question. Retiring rabbitmq now would kill every AMQP consumer (~30
packages, 21 compose services) — not just MQTT. The MQTT half
(mosquitto + jarvis-ha repoint + the HA integration that was never
added) is fully independent and safe to ship today — and it is also the
fix for the broken sensor path (`notes/ideas/jarvis-ha-mqtt-trace.md`).

## What is actually wired to rabbitmq :1883 (verified 2026-11-23)

1. **jarvis-ha** (compose service `ha`): `HA_MQTT_URL: mqtt://rabbitmq:1883`,
   creds `HA_MQTT_USER=jarvis` / `HA_MQTT_PASS` from `ha.env` (same pair as
   the AMQP user). Publishes 11 retained values + 11 auto-discovery configs
   + availability every 30 s. Client: paho.mqtt.golang v1.5.1 (MQTT 3.1.1 —
   fully compatible with mosquitto, incl. LWT).
2. **The HA-side MQTT integration: does not exist.** The 2026-11-20 trace
   confirmed zero `mqtt` config entries on HA; the one-time setup in
   `ha/README.md` was never done. There is nothing on the HA side to
   migrate — the integration gets created fresh, pointed at mosquitto.
3. **ha/README.md** documents the RabbitMQ plugin (broker, creds,
   troubleshooting) — needs rewriting in the same PR.
4. **kshadow / jarvis-kq: NOT on 1883.** Zero MQTT references in
   `cmd/kshadow/`, `internal/kshadow/`, `cmd/jarvis-kq/`, `internal/kq/` —
   kshadow consumes the AMQP mirror queue on 5672, kq is pure Kafka. The
   job prompt's premise that "kshadow/kq consumers" hang off :1883 is
   wrong; they hang off **5672** (see below).

## What "retire rabbitmq" breaks beyond MQTT

- **Everything on AMQP (5672).** 21 compose services carry
  `RABBITMQ_URL` (kshadow, chat, review-*, dashboard, ha, worker,
  wake-queue, switchboard, cap-echo, sched-tick/audit, the six cap
  workers, bench-worker), plus the host systemd consumers of
  `internal/queue` (task-runner/agent-run, plane-bridge, resourced,
  jarvis-jobs/jarvis-mq CLIs). Phase 3 is not done: no `KQUEUE_*` switch
  in the package, gate red, cutover parked. **Retirement = total job-
  system outage.**
- **The rollback path itself.** The mirror queue + `kq.watermark` (both
  named for deletion in the job) are the only way back to AMQP (§7).
  Deleting them before cutover removes the escape hatch.
- **4 of the 11 HA sensors.** The queue-depth sensors
  (`jarvis_queue_{voice,fix,coding,background}`) read the RabbitMQ
  *management API* (QueueInspect), not MQTT. Retirement needs a Kafka
  replacement source (`jarvis-kq depth` per family or exporter) — the job
  does not mention it. Gap in the job spec.
- **Remote capworker** (`cmd/capworker-remote`) dials `amqp(s)://…:567x`
  from off-LAN boxes — broker retirement severs it; needs a Kafka path.
- **Prometheus** scrapes `jarvis-rabbitmq:15692` (rabbitmq_prometheus);
  the target goes dark (kafka target on 9308 already exists — just drop
  the old job). No grafana provisioning references found.
- **`rabbitmq/definitions.json`** (17 static queues, 3 exchanges) has no
  Kafka equivalent — topics are on-demand; verify the `dead` queue is
  drained before volume retirement, and keep the `rabbitmq_data` backup
  (the job already requires it).
- **Watchdog note**: the 2026-11-04 MQTT failure mode (0-byte dets file)
  is RabbitMQ-plugin-specific; after the swap the failure mode is
  mosquitto's data dir — update the spec/watchdog wording.

## Cutover order that keeps HA seeing the sensors

Because the HA integration doesn't exist yet, the order that minimizes
downtime is *broker first, integration last*:

1. Fix the power/cost swap (`cmd/jarvis-ha/main.go:97`, trace option B)
   — one restart serves both.
2. Add `mosquitto` compose service: listener 1883 on **0.0.0.0**,
   `allow_anonymous false`, password file with **the same credentials as
   today** (HA-side config then never changes), `persistence true` + a
   volume (retained configs must survive container recreation — this
   volume replaces what the RabbitMQ broker held).
3. Drop the `1883:1883` host mapping from `rabbitmq` (recreate; AMQP
   untouched).
4. Repoint `ha`: `HA_MQTT_URL: mqtt://mosquitto:1883`,
   `docker compose up -d ha` → restart re-runs `Discover()`, re-publishing
   all configs + values retained to mosquitto.
5. **Now** add the MQTT integration in HA (host `111.1.2.27`, 1883, same
   creds) → entities appear immediately from retained state. Mosquitto
   *does* redeliver retained messages to wildcard subscribers, so the
   plugin's retained/wildcard discovery gap (trace finding 3) simply
   disappears — no restart-ordering trick needed.
6. Verify: eleven `sensor.jarvis_*` under the Jarvis Agent device;
   `docker stop ha` → all unavailable (LWT), `docker start ha` → back.

HA-side impact: zero, because the integration is added after the new
broker already has data.

## Options

- **A — Split the job (recommended).** `kafka-mqtt-1` = steps 1–6 above
  (mosquitto + swap fix + HA integration; rabbitmq untouched, parity
  still green). `kafka-retire` = the rest, re-queued *after* phase 3 with
  the extra acceptance criteria above (queue-sensor re-source, remote
  worker path, Prometheus target drop, specs). The MQTT half unblocks the
  HA sensor path today; the retirement half waits for a cutover that
  hasn't happened.
- **B — Run the job as written and stop when "rabbitmq gone" turns out
  unsafe.** Leaves a half-done job and a muddled PR; worse than A.
- **C — Wait for the full phase 3, then do phase 4 whole.** Blocks the HA
  sensors for weeks (gate 168 h + 8 families × 24 h, after the gate
  itself is fixed — both think memos are NO-GO) for no benefit: the MQTT
  half depends on nothing in phase 3.
- **D — Fix the phase-2 gate first** (the 12 structural stale would-dos:
  9 `cap.echotest` probes at a workerless capability, 3 `jobs.cpu` plane
  tasks with no lifecycle event). That is `kafka-cutover`'s problem
  (parked, pending the Discord approval question), not this job's — but
  it is the true blocker of the retirement half.

## Recommendation

**A.** Split `kafka-mqtt` into the safe mosquitto+HA half (do now, also
ships the sensor fix and retires the 2026-11-04 failure mode) and the
rabbitmq-retirement half (after phase 3, with the flagged acceptance
gaps closed). Nothing in this note was changed; it is a pre-flight memo.
