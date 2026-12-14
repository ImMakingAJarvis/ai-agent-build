# alerting-design — six conditions deserve a DM; everything else is a panel

Think job 2026-11-25. Question: which failures should actually DM Nathan versus
sit on the dashboard, and what is the minimum alert set (conditions, thresholds,
delivery path), grounded in the 11-04 engine-down, the 11-22 Plane 429, and the
watchdog's known blind spots. Builds on `monitoring-in-production.md` (zero
alerting exists today), `loop-reliability.md` (the idle events),
`plane-reliability.md` (the 429 root cause) and — read while writing this —
`watchdog-in-production.md` + `watchdog-coverage-audit.md` (the watchdog's 20
days of production noise and the audit options that never landed).

## What alerts exist today (read live)

- **jarvis-watchdog** (60 s loop, `scripts/jarvis-watchdog`): probes brain :11434,
  iGPU :11435, engine/rabbitmq/worker containers, agent-run unit; restarts what is
  dead (≤3/hour per component) then **escalates to a Discord DM** (`escalate()`,
  deduped once per key per hour). Also tails agent.log for round deaths carrying
  the ECONNREFUSED signature, and DMs maintenance-window expiry.
- **08:00 think digest** — batch, quiet when idle. **No Prometheus rules, no
  alertmanager** (Grafana's provisioned alerts file is a commented sample).
  Everything else is silent by construction.

So the DM surface today is exactly: *"I restarted X"* (info) and *"I tried X
three times and it's still dead"* (escalation) — for six components only.

## The three grounding incidents, and what each implies

1. **11-04 engine-down (5 h dark).** An explicit `docker stop` of the brain left
   nothing to re-arm it; 11 rounds died silently on ECONNREFUSED and the owner
   discovered it himself. Now fixed by the watchdog — and the fix proves the
   design rule: **auto-heal quietly, DM only when healing fails.** The "I
   restarted it" DMs are noise; the escalations are the signal. Second rule from
   §4 of the incident doc: container *Up* is not *serving* (the network-less
   zombie) — alert on a **probe**, never on `docker ps` state alone.
2. **11-22 Plane 429 (an hour lost).** Plane was *reachable* the whole time —
   our own shared API key throttled itself, and a permanent 409 label loop
   (6,398 lines since Oct 31, ~1 call pair every 2 min, 24/7) stands as a
   constant tenant of the key's budget. Lesson: for an external dependency,
   reachability is the weak alert; **sustained client-side failure against it
   (429/409 rate in the bridge journal) is the real one.** And the 409 loop
   must be *fixed* before any such alert exists, or the alert is a constant
   false positive.
3. **Watchdog blind spots (read from the script).** It does not watch: Plane or
   plane-bridge, the dashboard, disk, the job queue, Kafka/switchboard, the swap
   window, or any container besides engine/rabbitmq/worker (jellyfin, voice,
   chat, memory, task-runner, plane-bridge are unwatched) — and **nothing
   watches the watchdog**. It detects round *deaths* with the ECONNREFUSED
   signature but not round *hangs* (the 11-19 round hung ~11 h with the loop
   "active" and the job "running" — invisible), and not death storms with other
   signatures (11-19's 635 killed rounds carried no ECONNREFUSED line). It also
   cannot see a **stalled queue**: the 33 h Nov 16→17 phantom gap had a *live,
   idle-polling* loop and an empty store, so no threshold over "queue empty"
   could have fired — that class needs the chat→store handshake check
   (`loop-reliability.md` option 3), not an alert.

## The split: DM vs dashboard vs digest

**DM (agent-can't-work or unattended-damage classes) — the minimum set:**

| # | Condition | Threshold | Grounded in |
|---|---|---|---|
| 1 | Brain dark outside a swap window | probe :11434 fails 2 consecutive 60 s cycles, no maintenance window | 11-04 (already exists — keep as-is) |
| 2 | Round death storm / livelock | ≥3 round deaths in 15 min (any signature), or same job ≥5 attempts in 30 min each <5 min → park it and DM | 11-04 (11 silent deaths), 11-19 (635 kills, healthy brain) |
| 3 | Agent stalled with work queued | no round *started* in 6 h while store has ready+waiting > 0 (check jobs.jsonl + store, not agent.log mtime — the loop writes idle-poll lines even when idle) | 33 h phantom gap (partial), 23 h 11-11 gap |
| 4 | Swap window stuck | window open > 30 min (the bracket costs ~2 min; 30 is 15×) — resourced gauge on :9104 already exists | 11-19 flap (127 DMs came from the window mechanism) |
| 5 | External dependency storm | plane-bridge journal: 429s > 10/h (scope to 429s; the 409 loop is a bug to fix, not a condition) | 11-22 |
| 6 | Root disk > 90% | node_exporter (or plain `df`); one-shot, re-alert after 24 h | none yet — 75.5 % used now; 180 d retention + growing agent.log makes this a clock, not an if |

Plus a meta-condition: **watchdog freshness** — a 5-min cron confirms the
watchdog's state file is <5 min old, DMs if stale. 11-04's lesson is that a dead
failsafe is how a dark machine becomes a 5 h dark machine.

**Dashboard only (watch, never ping):** free-VRAM trend (~4.4 GB now), brain queue
depth (ready/failed/parked — failed=63 is a hygiene backlog, not an emergency;
trend it, DM only its *rate of climb*), round duration + context fill (not metrics
yet — `monitoring-in-production.md` #3), swap-window open/age gauge, Kafka lag,
RabbitMQ depth, worker cost/token ledger, Plane item states.

**08:00 digest (batch view):** think notes (exists), daily coverage % + top gaps
(`loop-reliability.md` #5), failed-queue count, and the **chat→store cross-check**
("confirmed since last digest: N, of which M never appeared in the store") — the
only signal that catches the phantom-queue class.

## Delivery path

One path, already proven: **`jarvis-discord notify`** (owner DM). No alertmanager,
no new service. Requirements, all grounded in observed failures:
- **Fire-on-state-change only**, per-condition dedupe — but `watchdog-in-production.md`
  shows 1 h dedupe is wrong for *unrecoverable* states (the network-zombie
  engine_ct re-DM'd 25× in 23 h). Unrecoverable escalations need **backoff**
  (1 h → 6 h), not a steady hourly scream.
- **Match on the result record, not quoted prose.** Two of the logwatch
  escalations were false positives from *text* in successful rounds (including
  the audit's own summary message). Any new log-based condition (2, 3, 5) must
  key off structured fields (exit/`terminal_reason`, journal rate), never grep
  prose.
- **Never DM the expected.** "rounds are dying … while in a maintenance window —
  *expected*" was DM'd 6–7×. Maintenance-window states are logged, not sent.
- A **global cap** (~4 DMs/hour) so no single flapping source can reproduce a
  127-DM night (11-19).

Production baseline: 64 DMs in 20 days, ~50 % noise. The noise fix is part of
this design, not an afterthought — new conditions added on top of a noisy
watchdog just add noise.

## Options (cheapest first)

1. **Fold the new conditions into the one PR `watchdog-in-production.md` already
   proposes** (audit options 1–4 + the logwatch noise fixes): condition 4
   (window age) *is* the audit's `check_resourced`, 3 (stall) is the
   stuck-round class, 6 (disk) is its disk probe, and the meta-watchdog
   freshness check is its option 4 — which now has production evidence (two
   real watchdog deaths). Adding condition 2 (death storm, structured match)
   and 5 (Plane 429 rate) to that same PR keeps one script shape, one Discord
   path, one dedupe/backoff policy. No new infrastructure anywhere.
2. **Fix the 409 loop first** (`placement.Sync` needs the 409 tolerance PR #277
   gave `planlabels.Sync`, plus the soft-deleted-label question) — precondition
   for condition 5 being meaningful, and it frees the shared key's budget
   (the actual 11-22 cause).
3. **Digest lines** for the two things no threshold can see: coverage %/top gaps
   and the chat→store cross-check.
4. **Prometheus rules + a small rule→Discord bridge** later, as the durable home
   for the metric-based conditions (4, 6, eventually Kafka lag) once the brain
   queue and round-duration metrics exist (`monitoring-in-production.md` #2/#3) —
   tuning thresholds in a rules file beats tuning them in bash.
5. **Write the DM/dashboard/digest split down** (short `docs/alerting.md` or a
   section in `docs/agent-run.md`) so the default for a new failure mode is a
   panel, not a DM.

## Recommendation

Do **#2 now** (it is the only live bug and gates the Plane alert), then **#1** as
the single watchdog PR — my condition table is the threshold sheet for it, and
the noise rules (backoff for unrecoverable states, structured matching, no
"expected" DMs, global cap) are non-negotiable prerequisites inside the same PR,
because ~50 % of the watchdog's DMs so far were noise. Keep the minimum DM set at
the table above — conditions 1–6 plus watchdog freshness, every one traceable to
an incident that already happened or a clock that is visibly running (disk) — and
push everything else to panels and the 08:00 digest. Defer #4 until the missing
metrics exist; keep #3 as digest lines, not alerts.
The design rule to keep: **auto-heal quietly, DM on failed healing or on
agent-can't-work, and never DM a trend.**
