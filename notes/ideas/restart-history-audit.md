# restart-history-audit — the stack is stable; the swap-window controller has been silently bricked since 11-22

**Method.** `docker events --since 14d` replays nothing (the daemon's event log is
bounded — 33 containers with 10 s healthchecks evict history within minutes;
live streaming works). Durable sources used instead: `docker inspect` state
(StartedAt/RestartCount/OOMKilled), persistent json-file container logs
(startup banners), `swap.log` (old controller, ends 11-19), `resourced.log`
(window controller), `watchdog.log`, and `notes/agent/done.md`.

## Restart ledger — last two weeks (11-12 → 11-26, times UTC)

No OOM anywhere (OOMKilled=false on all 33). Zero watchdog re-arms in the
window (last re-arms 11-07/11-10; instance up since 11-08, NRestarts=0; all
"brain down" lines in-window are maintenance windows correctly ignored).
The uneven uptimes are **deploys**, not instability:

- 11-12 13:36 + 13:43 `jarvis-memory` — PR #247 (kanban comments, vector-graph
  indexing) + PR #231 (EVB-28 resourced + workers deploy).
- 11-13 18:57 `jarvis-worker` recreated — EVB-29 (PR #251) era deploy.
- 11-19 09:51 + 09:53 `jarvis-worker` ×2 (2 min apart) — consecutive deploys.
- 11-20 04:16 `jarvis-chat` recreated — REV review-queue deploy (PR job 6/13:
  `!review` commands in jarvis-chat).
- 11-21 12:15 `jarvis-grafana` — PR #284 (anonymous viewer).
- 11-22 09:55 `jarvis-kafka` + `kafka-exporter` (new), 12:22 `jarvis-prometheus`
  (new) — Kafka shadow phases 0–1 (PR #290–292).
- **11-22 23:41 `jarvis-rabbitmq` recreated — the Kafka-migration deploy
  wiped the `cap.*` AMQP queues** (corroborated by the 11-25
  capability-worker-audit: "5 of 6 cap queues lost in the 11-22 rabbitmq wipe").
- 11-23 00:06 `jarvis-kshadow` (new, PR #293 parity gate), 00:34
  `jarvis-dashboard` rebuilt (Kafka tiles), 05:00 `jarvis-sim-racetrack`
  (new, RAC sim).
- 11-25 09:52 `jarvis-engine` — maintenance window (watchdog.log brackets it:
  window set 01:52:02 PST, brain down inside, disabled 01:52:56).
- 11-26 19:56 `jarvis-voice` — voice WS streaming deploy (done line 20:06Z).

Two restart counts that are **not** weaknesses: `jarvis-chat` restarts=6 is a
by-design daily self-exit (`cmd/jarvis-chat/main.go:412`, `time.After(24h)` +
`restart: always`; starts drift +2 s/day). `jarvis-ha` restarts=981 is a
pre-window 25 h MQTT crash-loop (11-04 18:49 → 11-05 19:52, `mqtt connect:
network Error: EOF`); healthy since 11-05 19:52 — its silence after 11-25
09:52 is "no errors", not a hang.

## The pattern that names the weakest component: resourced's held tick

The engine's 37 h uptime is normal swap rhythm (windows: 12 on 11-12, 2 on
11-13, 65 on 11-19, **none since 11-19 16:15**). Since **11-22 23:41 UTC
(15:41 PST — the rabbitmq recreation), `resourced` has logged
`window: queue depth failed — holding the tick` on `cap.audio.transcribe`
→ AMQP `404 NOT_FOUND` 11,555× (every 30 s)**: the queue was wiped, the
window controller still reads it, and `cmd/resourced/window.go:480`
(origin/main) `return`s the **entire tick** on one failed queue read — so
**no swap window can open or close**. Photo work has been broken for 4+ days;
impact is latent only because no photo job has been requested since (all
photo jobs in the store are late-October, done). Side effects: the 5 wiped
cap workers also spin on 404 (known — 11-25 audit; "declare-once SDK bug"),
and the dashboard's per-capability depth feed (EVB-30 sources it from this
tick) is dead too. The tick fails on the first missing queue, so the other
four wiped queues are never even probed. No alerting exists to catch it
(11-25 monitoring think: zero alerting). The deployed resourced binary is
from 11-19 16:51 — stale vs main, running unwatched.

Secondary: `agent.log` is 10.2 GB unrotated; `resourced.log` gains ~11k WARN
lines/week from the held tick; `docker events` is not a durable audit source
on this host (container logs + swap/resourced/watchdog logs are).

## Options

1. **Fix the tick (recommend, small PR):** per-queue degradation instead of
   global abort — treat 404 as "queue migrated/absent → depth 0" for the
   brain-out decision, continue the tick; after N consecutive held ticks
   Discord/HA-escalate instead of WARN-spamming. Rebuild resourced +
   `systemctl restart resourced`. Unblocks the photo pipeline.
2. **Band-aid the workers:** restart the 5 cap workers to re-declare queues
   (temporary, pre-cutover state); real fix is SDK re-declare on connect
   (11-25 audit) or pointing depth at Kafka consumer lag post-cutover
   (kafka-exporter already feeds Prometheus).
3. **Alert on held ticks / no-window-while-photo-ready** — first concrete
   case for the zero-alerting gap the 11-25 monitoring think named.
4. **Log hygiene:** rotate agent.log (10.2 GB), rate-limit resourced WARN
   (once/15 min per reason).
5. **`stack-history` helper CLI:** join inspect state + startup-banner scan +
   swap/resourced/watchdog logs + done.md — this reconstruction took ~30 min
   of manual grepping; make it one command.

**Recommendation:** ship 1 (+ the 2 band-aid) as one small PR now — it
repairs a pipeline that has been silently dead since 11-22 and converts the
failure mode from "silent forever" to "loud once". 3 rides with the
alerting work; 4–5 are idle-time follow-ups.

*Caveats: the 11-25 engine restart is attributed to the maintenance window
by bracketing log lines (reason "unspecified"); the exact PR that recreated
rabbitmq at 11-22 23:41Z isn't pinned (Kafka phase-2 deploy window).*
