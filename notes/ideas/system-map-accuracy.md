# system-map-accuracy — map is in sync with main; one probe and two status fields are wrong

(think job think-system-map-accuracy, 2026-11-26. Fetched live `/api/map` +
`/api/map/health` from :8080, diffed against the round-start
`jarvis-stack-status` snapshot, and reproduced every failing probe from a
sibling container on the compose network.)

## What was checked

- Live map has **54 nodes**. The spec ids embedded in the running dashboard
  binary match the working tree's `specs/*.md` **exactly** (0 nodes without a
  spec in the tree, 0 specs missing from the map) — the 4-day-old image is
  not stale on spec content.
- 31 of the 33 running containers + all 4 systemd services map 1:1 onto
  nodes. All 20 live probes agree with reality **except kshadow**.

## Findings

1. **The kshadow tile is falsely down (the only genuinely wrong tile).**
   The container has been up 4 days, but the spec's probe
   `http://127.0.0.1:15672/api/queues/%2F/kq.mirror` runs *from inside* the
   dashboard container, where 127.0.0.1 is the container itself →
   `connection refused` (reproduced). The probe is doubly wrong: even with
   the right hostname (`rabbitmq:15672`, which does resolve and answer from
   the dashboard's network) the RabbitMQ management API returns **401** —
   auth required, and specs must not carry credentials. kshadow itself has
   no listener (it writes a state file on a shared volume), so no
   per-service HTTP probe is possible.
2. **Two running things are invisible on the map** (no spec, not in
   compose):
   - `jarvis-sim-racetrack` (8200, 3 days, healthy) — its compose service
     and `specs/sim-racetrack.md` exist in the **unmerged** worktree
     `.wt-elr-31/`; the container was deployed from that worktree on 11-23.
     The map gap is a by-product of the unmerged PR, not a missing spec in
     main.
   - `evb37-demo` (reel:local, 10 days) — a manual demo container for Reel
     PR #287. Not a service; no spec needed until reel lands in compose.
3. **review-queues: the spec's status contradicts its own body.**
   Front matter says `status: active`, but its "Failure modes" section says
   "the services are defined but not brought up as of 2026-11-19 (plan job
   12 defers `docker compose up` to the merge)" — and indeed none of the
   four containers (`jarvis-review-sonnet/opus/fable/sweep`) exist on this
   machine. The tile reads active while nothing runs.
4. **art/bench show down outside swap windows — by design, but the tile
   reads broken.** Both containers have been `exited` since 2026-11-13; the
   window controller runs `docker compose up -d art bench` when it opens a
   photo window (docs/brain-swap.md:96). The probes are *correctly* down —
   but Go renders Docker's DNS failure for a stopped container as
   `server misbehaving` (the net package's "DNS server misbehaving", trimmed
   by `shortErr`), which reads like an HTTP/2 anomaly. The art spec's
   Purpose sentence ("waits for free VRAM, then 503s") implies 24/7 uptime
   and is slightly stale vs the runbook.
5. `engine-voice` has no container at all; `status: optional` — the map is
   correct, no action.

## Options

1. **Two spec fields + one rebuild (the one change that keeps it
   current).** One small PR: `specs/kshadow.md` health →
   `tcp://rabbitmq:15672` (a tcp target is the rabbitmq spec's own
   convention, needs no auth, and the dial is proven to succeed from the
   dashboard's network — it reaches the 401) and `specs/review-queues.md`
   status → `disabled` (vocabulary: active|optional|disabled|external)
   until the plan-job-12 bring-up. Then `docker compose build dashboard &&
   docker compose up -d dashboard` — specs are embedded at build time, so
   the rebuild is what makes the field changes visible. After that, every
   tile tells the truth.
2. **Merge the elr-31 PR** (sim-racetrack compose + spec). The *next*
   dashboard rebuild then picks the spec up automatically — no separate map
   work.
3. **Optional polish (skip unless the digest wants it):** a `window`/gated
   flag in the spec standard (or a UI hint) so art/bench tiles read
   "window-gated" instead of bare "down"; and a one-line `shortErr`
   improvement in `internal/dashboard/systemmap.go` mapping
   `lookup X on 127.0.0.11:53: server misbehaving` to
   "container down (DNS)".
4. **evb37-demo:** leave un-specced; remove the container when the Reel
   demo ends.

## Recommendation

Option 1 — it is the only *false* statement on the map (kshadow) plus the
only *stale status field* (review-queues), and the rebuild is the same one
that will later absorb sim-racetrack when elr-31 merges. Nothing else needs
syncing: the embedded spec set already equals the tree.
