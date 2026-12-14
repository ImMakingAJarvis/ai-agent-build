# helper-context-drift — brief is a week stale and the 3B helper invents answers outside it

**Checked (2026-11-26):** deployed `/opt/jarvis-helper/context.md` vs repo
(`scripts/jarvis-helper-context.md`, in sync, both last touched 11-18/19 — the
brief is 7 days old); every brief claim checked against this round's snapshot,
`docker-compose.yml`, PATH and systemd; then a 5-question live probe of the
helper itself.

## Findings

1. **Probe: 4 of 5 drifted, two are confident inventions.**
   - "What service owns port 9092?" → *"rabbitmq"* — **wrong**: 9092 is Kafka
     (`jarvis-kafka`); RabbitMQ is 5672/15672/1883. Kafka is not in the brief
     at all, and the model filled the gap with the nearest broker.
   - "What is the kshadow container for?" → **invented** ("a shadow service
     for security or monitoring … starts `node_exporter`"). Real: the Kafka
     phase-1 dual-write mirror (docs/kafka-migration-plan.md §5). The brief's
     "NEVER invent … say 'not in my context'" instruction was not followed.
   - "How do I restart jellyfin?" → right command, but derived from the live
     snapshot, not the brief — jellyfin is not in the brief and has been up
     3 weeks (it predates the brief's creation; a gap from day one, not drift).
   - "Photo gallery port, is it running?" → *"8120, run `docker compose ps`
     to check"* — hedged. `jarvis-art` and `jarvis-bench` are `Exited (0)`
     since ~11-13 (13 days); photo work runs as code (`jarvis-photo`). The
     brief still lists both as live services with ports.
   - Control "restart voice" → correct, from the brief (first call 41 s /
     0.5 tok/s cold; the rest 2–4 s — cold start or iGPU contention, not brief
     drift).
2. **Coverage gaps (added after the brief):** kafka, kafka-exporter, kshadow
   (all up 4 days; cutover planned ~11-30), sim-racetrack (3 days, in
   compose), review-sonnet/opus/fable/sweep (in compose, never started — no
   containers exist), evb37-demo (standalone reel demo container, outside
   compose).
3. **Listed but stopped:** art (8120), bench (8121) — `Exited (0)` 13 days.
4. **Phantom CLI:** `enqueue` is in the brief's "on PATH" list — it is on no
   PATH and in no `scripts/` file.
5. **The live snapshot is truncated:** `live_snapshot()` in `scripts/jarvis-helper`
   pipes `docker compose ps` through `head -30`; the output is now 33 lines,
   so the helper's snapshot is missing **token-ledger, voice, worker** (the
   last three alphabetically). It grows silently as the stack grows — the
   voice answer above worked only because the brief covers voice; "is voice
   running?" is currently unanswerable from the helper's own snapshot.
6. **No history to audit:** `/tmp` session files keep only the last 10
   exchanges and there is no persistent answer log; conversation notes record
   no prior bad helper answer. Drift is only discoverable by re-probing.
7. **Still true:** machine facts (Ubuntu 26.04.1, 4090/iGPU split), systemd
   units (resourced active; igpu/ollama units inactive as documented), key
   paths, model endpoints, and the EVB-27 swap-window section. Minor: rabbitmq
   now also exposes 15692 (mgmt) — not in the brief.

## Options

1. **Refresh the brief + reinstall** (~30 min): add kafka/kafka-exporter/
   kshadow (one line each, point at docs/kafka-migration-plan.md), jellyfin,
   sim-racetrack, review-* (noted as not started), `jarvis-kq`; mark art/bench
   "stopped since 11-13 — photos run as code (`jarvis-photo`)"; remove
   `enqueue`. Re-run `scripts/install_helper.sh`.
2. **Fix the truncation** (2 lines): `head -30` → `head -50`, or a
   `--format` one-line-per-service view (name + state, no command column —
   also roughly halves the snapshot's prompt size).
3. **Make refusal stick:** the probe shows the 3B model invents rather than
   refusing when a topic is absent. Add an explicit negative example ("a
   service not in the table or the snapshot → say 'not in my context', do not
   guess what it does") and repeat the rule at the end of the brief, where
   small models weigh it more.
4. **Drift check in the loop:** a small script diffing compose service names
   against the brief's table + the deployed-vs-repo context file, plus 3
   canned probe questions; run it weekly (sched-tick) or as a think-backlog
   entry. Cheap insurance: the ~11-30 Kafka cutover is a second drift wave
   (rabbitmq → kafka) coming.
5. **Log the answers:** append each Q/A + timestamp to
   `~/.local/share/jarvis/helper-log.jsonl` (one line in the script) so
   future drift is auditable instead of re-probed.

## Recommendation

Do **1 + 2 now** in one small PR, fold **3** into the same brief edit, and
adopt **5** in the same PR (one script line). The probe shows this is not
cosmetic staleness: the helper confidently misinforms the brain about which
broker owns 9092 and invents kshadow's purpose — and the brain asks the
helper exactly these questions before making restart decisions. **4** is
optional, worth scheduling after the Kafka cutover lands.
