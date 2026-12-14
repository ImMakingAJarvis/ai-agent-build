# lan-peers-readout — the two off-box dependencies are unmonitored, and one of their paths is already dark

Think job 2026-12-05. Two peers off-box hold state this stack depends on:
**Plane** (work board) at 111.1.2.222 on the Synology NAS `TempleOfTime`, and
**Home Assistant** at 111.1.2.200 (house + voice satellite). Everything below
is from this box's perspective: bridge logs, read-only endpoints, local docs.

## What runs on each, what data lives there

**Plane (NAS, :8088).** Plane CE (2026 build, Django+uvicorn behind Caddy,
Postgres volume on the NAS). One workspace `jarvis` with **94 projects**
(25 real epics per `PLANE_PROJECTS` + AAB legacy + ~69 probe/test debris,
up from 50 total on 11-25 — see `board-hygiene-readout.md`), ~310+ items,
comments, webhook registrations (session-API only), and the bot accounts
(`jarvis-bot2`, whose key is `PLANE_API_KEY` in `agent.env`). Webhook
delivery latency ~100 ms. **From this box we can only touch the HTTP API** —
no NAS creds, SMB/NFS closed (`docs/work-board/NOTES.md` P1), so the Postgres
volume and uploads are invisible and unmanageable from here.

**HA (2026.11.2, port 80 behind a proxy).** 2074 entities. What matters to us:
- the **voice satellite** "Home Assistant Voice 09897c" (Voice Preview
  Edition puck, wake word "Hey Jarvis") — runs the Assist pipeline (wake
  word + STT + conversation + TTS via google_translate);
- the hand-installed **jarvis_voice integration**
  (`conversation.jarvis_voice_http_111_1_2_27_8100`) that posts turns to
  this box's voice service :8100 (last used 2026-11-24);
- the **MQTT integration** subscribing to this box's `rabbitmq:1883` for the
  Jarvis headline sensors (queue depth, current job, model, GPU) published
  by `jarvis-ha`;
- the house itself (lights, GE/SmartHQ appliances, vacuum, climate,
  automations) — driven by the agent through the `homeassistant` MCP.

## What is backed up — nobody knows

The 2026-11-20 `backup-audit.md` verdict still holds: **Plane's Postgres
volume is "out of scope — docker volume, likely unbacked up"**, and HA is
"its own machine with its own SPOF". Neither box is reachable for backup
tooling from here (no NAS access; no SSH/Supervisor access to the HA box).
HA OS has built-in Supervisor snapshots but whether any are enabled or
exported is only checkable from the HA UI. Both need a one-line ask of
Nathan (NAS Hyper Backup for the Plane volume; HA snapshot schedule) —
we cannot verify them ourselves.

## What breaks when each dies

**Plane down →** webhook delivery stops (caught up by the bridge's 15-min
catch-up once it recovers); `jarvis-board` / `jarvis-review --board`
comments and item transitions fail, so the PR workflow stalls at
"update the Plane item"; board→queue (new cards) stops. The local queue,
agent-run, and the brain are unaffected. If the NAS volume dies with it:
all board history (the machine's work record) is lost; webhook/bot setup is
re-creatable but manual.

**HA down →** the house voice satellite dies completely (wake/STT/TTS all
live on that box; the browser/PWA voice chat on this box survives). Jarvis
sensors become unobservable (the publish side here keeps running — only
visibility dies). All MCP/REST house control dies. Nothing on this box's
compute or queue is affected.

## Findings from today's live read

1. **The Jarvis MQTT sensor path is dark.** No `Jarvis Agent` sensors exist
   on HA (only the jarvis_voice conversation entity), and the `jarvis-ha`
   publisher has emitted **zero log lines since 2026-12-04 01:24** (~43 h —
   exactly when the engine container last restarted; it was mid-poll of
   `engine:11434`). The process is alive but hung, most likely blocked on a
   dead connection with no timeout. Follow-up: restart the container and
   give the engine poll a client timeout.
2. **The satellite device itself is `unavailable` right now** (assist,
   media player, device tracker all down; last conversation 11-24) — house
   voice is currently dark on the satellite side, independent of #1.
3. **`/home/agent/planekey.txt` is stale** (401 "credentials were not
   provided"); the live key is `PLANE_API_KEY` in `agent.env` (bot
   `jarvis-bot2`). Docs naming the old file should stop pointing there.
4. The bridge's last activity (Dec 04 21:40) was a burst of
   "re-triggered finished run job" catch-ups — the known finished-job
   re-dispatch class (`loop-redispatches-finished-jobs`); worth a look when
   that bug gets its fix.
5. Plane probe projects keep multiplying (94 now); the hygiene readout
   stands.

## Minimum monitoring from here — options

Today **nothing** watches either peer: no 222/200 targets in
`prometheus.yml`, no peer lines in `jarvis-stack-status`, no `health:` field
in `specs/plane.md` / `specs/home-assistant.md` (so `/map` shows them
probe-less), and the watchdog covers six local components only (see
`alerting-design.md`).

1. **Peer lines in `jarvis-stack-status`** (~10 min): `GET /api/v1/users/me/`
   with the bot key (expect 200) and `GET /api/` with the HA token (expect
   200), 10 s timeout each, `--json` fields too. Both probes hit the real
   API+DB, not the frontend; keys already live in `agent.env`. Every round's
   prompt would then show a dead peer to the brain.
2. **Watchdog escalation** (~15 min, reuses the existing `escalate()`
   pattern): DM after N=3 consecutive peer-probe failures, deduped per
   hour — the "I tried X three times and it's still dead" channel.
3. Prometheus blackbox on the Plane frontend `/` (200, no auth) — cheap but
   proves only Caddy+static files, not API/DB; HA has no unauthenticated
   probe. Panels, not signals.
4. `health:` targets in the two external specs → live dots on `/map`.
   Plane's frontend works unauthenticated; HA's needs the token, which the
   map's probe mechanism may not carry — verify before assuming.

**Recommendation: do 1 + 2 together** — the stack-status line makes the
failure visible in every round (cheapest thing that changes behaviour), the
watchdog DM makes it reach Nathan when he is away. 3/4 are nice-to-have
once those exist. Separately: the two "one-line asks" (Plane volume backup,
HA snapshot schedule) and the jarvis-ha restart+timeout fix belong in real
jobs — queued only if Nathan says so via the digest.
