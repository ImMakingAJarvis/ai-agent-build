# readout-corpus-synthesis — the corpus says "measure the loop, fix the event layer, close the notes loop" — and none of it is queued

Read 2026-12-06 from: 36 `*-readout`/`*-audit` notes + 3 `*-in-production`
notes in `notes/ideas/`, 3 weekly audits in `notes/audits/`, ~10 newer think
notes (ram-budget, driver-matrix, moshi-readiness, job-store-reliability,
runbook-coverage, …), `IDEAS.md` (vote board), the full job store
(1030 jobs), `notes/agent/done.md`, open PRs. ~50 notes total, ~10 weeks old
(11-07 → 12-06).

## Top ten findings by impact (across the corpus)

1. **The capability/event layer is half-dead since the 11-22 RabbitMQ wipe,
   and four notes independently re-diagnosed it.** `tick()` aborts on a
   missing queue → the resourced window controller is bricked (photo work is
   dead); 5 of 6 cap queues were lost and workers never re-declare them; the
   round-preamble catalog still advertises all of it as `depth=0` (a lie the
   brain plans around). The Kafka cutover gate can't go green while the AMQP
   side is down. *Sources: photo-pipeline-readout, capability-usage-readout,
   capability-worker-audit, restart-history-audit, kafka-gate-readout.*
2. **The notes corpus has no lifecycle, so it re-derives itself.** 90+ notes,
   ~7 landed, 0 votes ever on `IDEAS.md`; the photo brick was diagnosed 4×;
   the weekly audit re-derives the same findings every week (only 1 of 3
   audits was ever applied, PR #258); the 08:00 digest — the only feedback
   loop — is unverified and truncates at 8 of 17 notes. *Sources:
   ideas-landing-audit, weekly-audit-readout, think-loop-readout.*
3. **Observability is write-only: the data exists, nobody reads it, and the
   incident-relevant half is missing.** Token ledger: zero Grafana panels,
   dead per-job columns, no per-job attribution possible by design. No metric
   for the brain job queue (failed=67 and climbing, unqueryable), no round
   duration/context metric. Stale VRAM numbers in CLAUDE.md + the upgrade
   gate doc are actively mis-driving decisions. *Sources: token-ledger-readout,
   monitoring-in-production, vram-headroom-readout.*
4. **Watchdog watches 6 targets; the two components that silently stall the
   job pipeline (resourced, switchboard) are unwatched, and logwatch is ~50%
   noise.** No stuck-round probe, no disk probe, no meta-watchdog (2 real
   deaths are the production evidence). *Sources: watchdog-coverage-audit,
   watchdog-in-production (already merged the fix list: audit 1–4 + logwatch).*
5. **No reaper/cleanup anywhere in the event layer, and it has live victims.**
   Listeners are never removed (404 churn), mailboxes are never cleaned, and
   the deadline sweeper is listener-driven — so parked jobs with no listener
   can never wake: `kafka-cutover` and `elr-bm-2-baseline` are stuck past
   deadline *right now*. *Sources: switchboard-audit, listener-cleanup-audit,
   mailbox-staleness-audit.*
6. **The agent's entire memory is a single copy on the system disk.** No
   off-box backup ever planned for the state that exists; the NAS copy is
   blocked on one human action (the `Jarviss` share) that is the *same* gate
   for Reel and Jellyfin. ~85G on disk is safe to prune now. *Sources:
   backup-audit, backup-plan-status, disk-budget, jellyfin-usage-readout.*
7. **LAN security: six services open, one real login wall.** The dashboard
   `:8080` (kanban writes, job transcripts, Discord logs, the secrets page
   UI) is open to the whole LAN — the basicAuth code already exists, so it is
   ~zero work. Grafana is `admin`/`admin`; the metrics trio is LAN-bound.
   *Sources: lan-security-audit, lan-peers-readout (off-box deps unmonitored,
   one path already dark).*
8. **Instruction/doc drift is structurally unguarded.** 4 stale lines in the
   guaranteed instruction files; `system-frame.md` is the stale core; 8 of 13
   code-baked images stale with no stamp. The specs test enforces specs but
   nothing enforces CLAUDE.md, system-frame, or image freshness — all three
   audits recommend the same shape of guard test in the `go test ./...` gate.
   *Sources: instruction-drift-audit, docs-drift-audit, local-image-drift,
   vram-headroom-readout.*
9. **Queue hygiene: a zombie scheduler, dead parked weight, and misrouting at
   the engine wall.** The raw RabbitMQ scheduler runs 4 dead queues + 1 stuck
   message and zombies across broker restarts; 70 of 87 parked jobs are dead
   weight; local/igpu misrouting is "structural and terminal" (no vision —
   jobs die at the engine wall). *Sources: scheduler-readout,
   ask-vs-queue-gap, driver-routing-audit, driver-matrix.*
10. **Voice is production-broken and stale.** `schedule_job` silently doesn't
    work (the CLI was never baked into the voice image — a feature the voice
    prompt actively advertises); the service is 268 commits behind main; the
    Moshi slice (ELR-138/139/140) built and deployed but its e2e round-trip
    never passed; wake quality is unmeasured at every layer. *Sources:
    voice-in-production, moshi-readiness, voice-wake-quality.*

## Overlap — the same finding, multiple notes

- **Event-layer brick** (finding 1): 5 notes → one fix set (tick 404→depth 0,
  worker re-declare on reconnect, catalog prints truth).
- **Notes lifecycle** (2): 4 notes → `Status:` header + digest "still open: N"
  + audit apply-job.
- **Reapers** (5): 3 notes → one switchboard PR (listener reaper + store-driven
  sweeper + mailbox age caps).
- **Unread metrics** (3): 2 notes → one "Agent ops" dashboard + token panels.
- **Stale docs/numbers** (8): 4 notes → guard tests in the go gate.
- **NAS share** (6): 3 notes → one human ask unblocks backup + Jellyfin + Reel.

## The standing rule (readout → queued job)

Nothing today turns a recommendation into a job: `IDEAS.md` has a vote column
no one fills, and the digest prints titles without the next action. Proposed
rule, ~30 lines of `think_digest.py` + one line in the think-job template:

1. **Header per note**: `Status: open|queued|landed|dropped` + `Next:
   <one-line job spec or the human ask>`. The landing round writes
   `Landed: PR #n` (one grep-able line; the digest cross-checks titles
   against `notes/agent/done.md` to catch missed updates).
2. **Digest upgrade**: print "still open: N"; for any open note whose
   `Next:` is a single-owner action (one round of code/ops) that has survived
   **two digests unqueued**, print it as a ready-to-run job spec (suggested
   id, driver, one acceptance line) so the owner's reply is just "do 3".
3. **Human-gated items are batched, never re-noted**: votes, ears, the NAS
   share → one weekly DM with `-choices`, not another note.

## What is worth doing that nobody has queued

Verified against the full job store + done notes + open PRs: **zero** of the
corpus's recommendations have an apply job. Ranked, with the ELR caveat —
the runtime-internal items (#2) may be superseded by the in-flight ELR epic
on `epics/ELR-1`, so check its scope before building; the rest are stable
stack:

1. **Event layer**: tick 404→0 + worker re-declare + honest catalog (unblocks
   photos, the swap window, and the Kafka gate). The #1 unqueued item, 5 notes.
2. **Switchboard reaper + store-driven sweeper** (2 stuck jobs live today) —
   *pending ELR-1 scope check*.
3. **Watchdog PR** (audit 1–4 + logwatch dedupe) — production evidence, stable script.
4. **LAN auth PR** (env wiring + 3 port binds; code exists) — hours-scale.
5. **Backup**: nightly rsync to `/mnt/ssd1t` (~10 min) + the one NAS-share ask.
6. **Read the data**: token-ledger Grafana panels + "Agent ops" dashboard
   (panels on retained data, no new exporters).
7. **Notes lifecycle** (the meta-fix above) — ~30 lines.
8. **Drift guard tests** in the go gate (instructions, system-frame, image stamps).
9. **Voice**: bake `jarvis-jobs` into the image + redeploy from main (one confirmed prod bug).
10. **One batched human DM**: NAS `Jarviss` share + the Piper call + the vote
    on this list — three gates, one message.

**Recommendation**: queue 1, 3, 4, 5, 6, 7 now (stable, unqueued, each fits
one round); hold 2 for the ELR-1 scope check; fold 8 into the next docs PR;
let the 08:00 digest carry item 10 and this note's vote line. If only one
thing lands this week, make it #1 — four notes, a live outage, and it gates
the Kafka cutover.
