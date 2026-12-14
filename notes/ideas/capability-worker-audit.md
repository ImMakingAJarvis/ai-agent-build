# capability-worker-audit — 5 of 6 cap queues were lost in the 11-22 rabbitmq wipe and the workers never re-declare them; the cpu fallbacks of llm.small/image.describe have never been leasable

Checked live 2026-11-25 ~13:00 UTC (worker logs, RabbitMQ mgmt API,
`jarvis-mq caps`, `internal/capworker`, `internal/resources`,
`config/capabilities.yaml`, compose).

## Cap → worker map (what each executor does)

| Capability | Container(s) | Placement(s) | Does | Deliveries (logs since 11-12) |
|---|---|---|---|---|
| echo | jarvis-cap-echo | cpu | sleeps, writes artifact, replies — the Phase-2 wait/wake gate | last 11-23 02:32, ok |
| llm.small | jarvis-llm-small-worker-gpu / -cpu | gpu (7B Q4, 6.5 GB free-VRAM lease) / cpu | batch sub-tasks: summarise/classify/extract over files → result.json | gpu 2, **cpu 0** |
| image.describe | jarvis-image-describe-worker-gpu / -cpu | gpu (Qwen3-VL-2B) / cpu (Qwen3-VL-8B) | image(s) → caption + t2i prompt + tags, JSON per image + index | gpu 3, **cpu 0** |
| image.generate | jarvis-image-gen-worker | gpu (art :8120, Z-Image-Turbo/FLUX.2 klein, needs_brain_out) | text-to-image via the art service | 11 |
| audio.transcribe | jarvis-audio-transcribe-worker | cpu (faster-whisper small int8) | clip(s) → transcript JSON + txt + index | 4 |
| bench.run | jarvis-bench-worker (one process) | registered `@cpu`; device is per-request input | llama-bench pp/tg or live tok/s vs an engine → report.md + index.json | **0** |

Non-cap containers in the same fleet: `jarvis-worker` (legacy class
scheduler, consumes jobs.cpu/gpu/igpu — one consumer each, empty),
`sched-tick`/`sched-audit` (cadence publisher/weekly audit subscriber —
audit ran 11-23 08:00), `token-ledger` (:9102, Prometheus only),
`switchboard` (:9103, flow wakes), `kshadow` (RabbitMQ→Kafka mirror +
dry-run gate, NO-GO as of 11-23, window ends ~11-30). No capability has
zero workers; no cap worker is orphaned without a cap.

## Finding A — the 11-22 23:41 rabbitmq recreation wiped the cap queues, and the SDK never re-declares

- `jarvis-rabbitmq` is a **fresh container started 2026-11-22T23:41:09Z**
  (RestartCount 0). Its data volume was lost: all dynamic queues are gone
  and only post-wipe artifacts exist (flow.* are all 11-23+; the 17
  static queues came back from `rabbitmq/definitions.json`;
  `events.live-test`'s 20 251 msgs are ≈3 days of refills).
- `cap.echo` survived because a submit after the wipe re-declared it
  (`runSubmit` → `EnsureCapQueue` before publish). The other five
  (cap.llm.small, cap.image.describe, cap.image.generate, cap.bench.run,
  cap.audio.transcribe) have no submitter and the workers only call
  `EnsureCapQueue` **once, at process start** (capworker.go Run, line
  ~366). The consume-error path (line ~447) retries `Consume` with a 1 s
  backoff — it never re-declares.
- Result: four workers (bench, audio, image-describe-gpu, and
  image-gen/llm-small-gpu whenever their lease is granted) spin
  `NOT_FOUND - no queue` at ~1/s: 41 905–86 299 exception lines per
  worker per day for 3 days. The workers did reconnect fine 11 s after
  the broker wipe (23:41:15-27) — this is a declare-once bug, not a
  reconnect bug.
- Mitigating fact: a `jarvis-mq submit` re-creates its queue, so a
  request submitted today would be held on the broker and picked up by
  the spinning consumer within ~1 s. The capabilities are half-alive:
  they work per-submit, but `jarvis-mq caps` shows depth=0 for all of
  them (missing queue reads as empty) and the log storm hides any real
  error.

## Finding B — the cpu placements of llm.small and image.describe have never been leasable (since 11-12, day one)

Both cpu workers log `lease: …@cpu denied: device cpu has no VRAM`
34 142 times each over 13 days and have made **zero** deliveries.
Cause: `capabilities.yaml` puts the residual CUDA-context floor
(658 MB llm.small, 580 MB image.describe — the llama.cpp binary always
inits CUDA even at `--n-gpu-layers 0`) in the cpu placement's `vram_mb`;
the resourced ledger (`internal/resources/resources.go:282`) denies any
VRAM request on a non-`gpu` device. The model has no way to say "this
cpu placement also wants a bit of gpu VRAM." Consequence: the catalog's
"runs alongside you on cpu" fallback line is a promise that has never
held — a batch llm.small/image.describe request submitted while the
brain is idle (no 6.5 GB free for the gpu lease) sits on the queue until
a swap window or the 2 h default deadline, because the cpu fallback
cannot start.

## Finding C — bench.run's catalog lists an igpu placement with no worker

The catalog says `where=igpu,cpu`; the single bench-worker registers as
`bench.run@cpu` (location hardcoded, device is per-request input and the
container mounts /dev/dri, so it can bench either device). Functionally
fine, but the catalog tells the model a priority-5 iGPU consumer exists
that does not, and the worker's real lease is the cpu RAM lease.

## Finding D — minor, already known

`sched.hourly`/`sched.daily` fire with 0 consumers (62/3 msgs buffered
since the wipe; flagged in nightly-schedule-review 11-23); `dead` holds
2 messages; no handler errors, panics or OOMs anywhere in the worker
logs — the only failure modes are A and B.

## Options

1. **Restart the five spinning worker containers now** (no code):
   `docker compose restart bench-worker audio-transcribe-worker
   image-describe-worker-gpu image-describe-worker-cpu image-gen-worker
   llm-small-worker-gpu llm-small-worker-cpu` — Run() re-declares the
   queues, spin stops, queues are back for the cutover gate's AMQP side.
   Cheap, safe (leases release on exit; nothing holds the 4090).
2. **Fix the SDK (capworker)**: on a consume error, re-run
   `EnsureCapQueue` before retrying (at minimum on NOT_FOUND), and cap
   the backoff on a missing queue (exponential to 30-60 s, one log line
   per step) so a wiped broker can't cost 40-80k lines/day. This is what
   makes Finding A a non-recurrence — the next rabbitmq recreation
   self-heals in a minute instead of needing a human.
3. **Fix the cpu lease model (Finding B)**: either extend the lease
   request to multi-device (cpu RAM + gpu VRAM floor — the honest model)
   or stop advertising the residual floor in the cpu placements and
   reserve it on the gpu side; until fixed, correct the catalog/cost
   lines so the brain stops expecting a cpu fallback that cannot start.
4. **Make bench.run's catalog honest**: one placement entry (cpu lease,
   per-request device), or add a `-location` flag and run a second
   instance for the igpu placement.
5. **Watchdog line**: surface cap-worker 404-spin or lease-denial
   storms in `jarvis-stack-status` / the 08:00 digest (e.g. mgmt API:
   expected cap queue missing, or a worker's last log line), so a
   wiped-broker state is visible without reading logs.

## Recommendation

Do 1 this round if a worker round picks it up (it is a one-command
repair), then 2 as the real fix — it is small, in one file, and protects
every cap against the next broker wipe (and the Kafka cutover's family
flips, which will churn queues by design). 3 is the second-priority fix:
until it lands, any llm.small/image.describe job parked on the cpu
fallback is dead on arrival; at minimum the catalog line should be
corrected so submissions stop assuming it. 4 is a catalog edit, 5 is a
nice-to-have on top of the kafka gate's existing dashboard tile.
