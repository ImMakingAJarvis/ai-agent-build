# worker-image-drift — the cap-worker images are ~3 weeks behind the worker SDK, carrying a vlmserver deadlock and a sync reply-to bug

Checked 2026-12-02 ~20:10Z (docker image timestamps, `git log` on the SDK packages,
`specs/*-worker.md`, `docs/event-driven.md`, the 2026-11-25 capability-worker-audit note).

## The fleet and how stale each image is

The "worker SDK" is `internal/capworker` (the seed of EVB-19) plus the shared packages
every cap worker links: `internal/queue` (the v2 envelope), `internal/vlmserver` (the
llama.cpp coprocess), `internal/catalog`, `internal/resourced`. All 8 images build with
`COPY . .` from the **repo working tree at build time** (`docker/jarvis-go/Dockerfile`),
so an image's code = the checkout it was built from — not a pinned commit.

| image | built | links vlmserver | behaviour it is missing (since build) |
|---|---|---|---|
| audio-transcribe-worker | 11-12 02:41 | no | sync reply-to (EVB-38), CallRefusal, mailboxes, review-queues |
| bench-worker | 11-12 02:41 | no | same |
| image-gen-worker | 11-12 12:09 | no | same |
| image-describe-worker | 11-12 13:40 | **yes** | same **+ vlmserver deadlock fix (43 s gap — borderline)** |
| llm-small-worker | 11-12 13:40 | **yes** | same **+ vlmserver deadlock fix (43 s gap — borderline)** |
| cap-echo | 11-16 02:17 | no | sync reply-to (15 min later), CallRefusal, review-queues |
| review-worker | 11-19 22:39 | no | ~none (post-dates the queue commits) |
| worker (legacy class) | 11-30 13:42 | no | current — not a capworker-SDK worker |

~13 behaviour-commits landed on the SDK packages 11-12 → now. All 6 capworker-SDK workers
(image-gen, audio, bench, image-describe, llm-small, cap-echo) are behind; the two VLM
workers are the ones that can actually misbehave.

## What stale code changes behaviour

1. **vlmserver idle-unload deadlock** (`ee98e43`, 11-12 13:39 — touches
   `internal/vlmserver/vlmserver.go` + `capworker/{capworker.go,lease.go}`). On the idle
   unload of the llama.cpp coprocess, `Stop` could block forever: the Wait goroutine read
   `s.waitDone` at send-time *after* Stop had nilled it → send to a nil channel → the worker
   **mutex held (26 min observed)** with the in-flight message **unacked** → AMQP redelivery
   and a wedged worker that stops consuming. It wedged the Phase-2 gate run 4. Only
   image-describe + llm-small use vlmserver, so only they carry it. The 43 s between the
   commit and their build means the images almost certainly predate the fix.
2. **Sync `jarvis-mq call` replies to the wrong queue** (`1fbb394` + `d20b92b`, EVB-38,
   11-16 02:31). For a direct-reply-to request the broker rewrites the delivered reply-to
   property to the caller's private queue while the JSON envelope keeps the base name; the
   stale capworker replies on the envelope name, so a **synchronous `call` times out**. The
   async `submit` (flow-queue) path is unaffected — the two agree there — so ordinary cap
   submits still work; only sync probes (e.g. `jarvis-mq call echo`, the gate's round-trip)
   break on the 6 pre-11-16 images.
3. Lower-impact: catalog `CallRefusal` sync gate (EVB-38), agent mailboxes in `queue`
   (EVB-35, 11-13), review-queue constants (11-19) — the linked `internal/queue` is simply
   behind. The cap workers don't call those APIs, so this is drift, not a live bug.

## The rebuild procedure

Per worker (each `specs/*-worker.md` Deploy section):
`docker compose build <svc> && docker compose up -d <svc>`. The dual-placement workers share
one image — build the gpu-named service, `up -d` both:
`docker compose build image-describe-worker-gpu && docker compose up -d
image-describe-worker-gpu image-describe-worker-cpu` (same for llm-small).
**`docker compose restart` does NOT rebuild** — it re-runs the old image. `build` re-runs
`COPY . .`, so you must build from a working tree current with `origin/main` (this checkout
is on `phase-reel-web`, HEAD 11-21 — rebase to main first, or you bake the branch in).
Workers hold no durable state (leases release on exit; the VLM coprocesses are per-container
and idle), so the rebuild is low-risk and touches no model.

## The rule that keeps workers on the SDK tip — it does not exist yet

There is **no test, CI check, or watchdog line** that compares a running image to the SDK.
Today "keep the workers on the tip" is only a memory note (EVB deploy: SDK changes need the
8 images rebuilt) and the per-spec Deploy command (which says *how*, never *when*). Drift
accumulates silently until someone rebuilds — which is how the five 11-12 images sat 3 weeks
carrying the deadlock.

## Options

1. **Rebuild the 6 stale cap images now** from a main-current tree (image-gen, audio, bench,
   image-describe, llm-small, cap-echo). Clears bugs #1 and #2. Cheap, low-risk.
2. **Stamp the SDK commit into each image** (Dockerfile `ARG GIT_SHA` → image label + a
   `/version` line): `docker inspect --format '{{.Config.Labels.jarvis_sdk_sha}}'` vs
   `git rev-parse` of the SDK = a one-line "am I current?" check.
3. **Make drift visible in the snapshot**: `jarvis-stack-status` already prints container
   up-times — add "cap-worker image N commits behind the SDK tip" so it is in every round's
   prompt, not just a manual audit.
4. **`scripts/rebuild_workers.sh`** — rebuild all 8 (or the cap set) and print before/after
   shas; the human procedure the memory note describes, as a command.

## Recommendation

Do **1** now — a one-command-per-spec repair that removes the only two live bugs (the
deadlock, the sync-reply timeout). Then land **2 + 3** as the durable fix: stamp the SDK
sha into the image and have the digest/stack-status flag when an image is behind. That turns
"I have to remember to rebuild" into "the machine tells me when a worker is stale" — which
is the actual rule the job is after, and the difference between the next drift being found in
a weekly audit versus in the round where it first bites. **4** is the convenience wrapper on
top; skip it until 2/3 prove the signal is useful.
