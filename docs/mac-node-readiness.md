# M1 Max MacBook node: readiness checklist

Last checked: 2026-12-16

## Decisions for Nathan (status)

Decisions 1 and 2 are resolved (2026-12-16); 3 and 4 stay at their defaults.

1. **DHCP reservation + `mac.host` fact** — RESOLVED 2026-12-16
   - The Mac has a DHCP reservation at **111.1.2.83** (Nathan, 2026-12-16).
     Verified: `ssh mac-m1` works from Nathan's Mac (dedicated key
     `~/.ssh/id_ed25519_mac_m1`), and the box reaches it (ping + port 22).
   - Hardware confirmed on the network: MacBookPro18,2 (M1 Max), 64 GB,
     macOS 15.3, on AC power — matches the plan's sizing.
   - Remaining: mac-3 writes `mac.host: 111.1.2.83` into
     `config/facts.yaml` and `config/nodes.yaml`; the `<mac-ip>`
     placeholders resolve to it.

2. **Remote Login (SSH from the box to the Mac)** — RESOLVED 2026-12-16: YES
   - Remote Login is on at 111.1.2.83. The sonnet cards (mac-2, mac-7,
     mac-8, mac-13, mac-14) may SSH into the Mac themselves.
   - Key: a dedicated `~/.ssh/id_ed25519_mac_m1` on Nathan's Mac
     (`ssh mac-m1`, `IdentitiesOnly yes`), authorized in the Mac's
     `~/.ssh/authorized_keys` on 2026-12-16. The box needs its own key
     added to that file before the sonnet cards can use it from there —
     mac-2 should carry that step.

3. **Serve on battery?** — default NO
   - The node drains on battery. No action needed unless Nathan wants the
     default changed.

4. **Raise the GPU cap (`iogpu.wired_limit_mb`)?** — default NO
   - 48 GB is enough for layout A (one copy, 8 slots). Raise only if mac-8
     benchmarks show two copies win.
   - **Action**: deferred until mac-8 runs on the Mac hardware.

## Card readiness matrix

### Ready now (box-side code, no Mac hardware needed)

These cards write scripts, configs and code on the box (amd64, Linux). They
do not need the Mac to be present.

| card | title | depends | status |
|---|---|---|---|
| **mac-1** | `scripts/mac-node` + launchd plists + mac-brain spec | none | ✅ ready |
| **mac-10** | multi-arch images + `TARGETARCH` Dockerfiles + `docker-bake.hcl` | none | ✅ ready |
| **mac-11** | comms: RabbitMQ LAN bind + mailbox grant + `cmd/redis-lan` proxy | none | ✅ ready |

**Evidence**: these cards create new files (`scripts/mac-node`,
`docker-bake.hcl`, `cmd/redis-lan`) and update existing Dockerfiles. All
build and test on the box. No Mac hardware or Remote Login needed.

### Ready once queued (lw-4 merged 2026-12-14)

lw-4 added per-slot build leases (`Ledger.SetBrainSlots`, `brain-slot`
lease type) and is **merged** (#451, 2026-12-14), so mac-4's dependency is
gone. These cards build on mac-3.

| card | title | depends | blocked by |
|---|---|---|---|
| **mac-3** | `config/nodes.yaml` + resourced LAN listener + node tokens + node states | none | nothing (Decision 1 resolved 2026-12-16: mac.host = 111.1.2.83) |
| **mac-4** | resourced per-node brain-slot pools (remote slots leaseable) | mac-3, lw-4 | mac-3 only (lw-4 #451 merged) |
| **mac-5** | `cmd/jarvis-node`: darwin/arm64 heartbeat agent | mac-3 | mac-3 |
| **mac-9** | Nodes in `jarvis-stack-status` + dashboard resources page | mac-3 | mac-3 |

**Evidence**:
- `internal/resources/resources.go` already has `RemotePrefix = "remote:"`
  and `RecordSelfReport` for remote devices, but remote leases are denied
  (read-only accounting). mac-4 changes that.
- `config/nodes.yaml` does not exist yet (mac-3 creates it).
- `cmd/jarvis-node/` does not exist (mac-5 creates it).
- `jarvis-stack-status` has no `nodes` field in `--json` output.

### Needs Mac hardware (on the LAN now) — gated on code deps

These cards run commands **on the Mac** (arm64, macOS, Metal). The M1 Max
is on the LAN at 111.1.2.83 with Remote Login on (verified 2026-12-16), so
hardware is no longer the blocker — their code dependencies are.

| card | title | depends | blocked by |
|---|---|---|---|
| **mac-2** | bring up the brain on the Mac, measure, pick the engine flags | mac-1 | mac-1 (script); SSH from the box needs the box key added to the Mac's authorized_keys |
| **mac-4** | resourced per-node brain-slot pools | mac-3, lw-4 | mac-3 (lw-4 merged) |
| **mac-6** | local lane runs on any node's slot; lease watchdog + requeue | mac-4 | mac-4 |
| **mac-6b** | 4090 gates count only box-slot rounds | mac-6 | mac-6 |
| **mac-7** | live: first queue jobs on the Mac brain, leave and lid-close | mac-2, mac-5, mac-6, mac-6b | all above |
| **mac-8** | bench 8 slots: per-slot ctx, KV type, 1×P8 vs 2×P4 | mac-7 | mac-7 |
| **mac-12** | `mac/compose.yml`: bots on the Mac with slot leases | mac-4, mac-10, mac-11 | mac-4, mac-10, mac-11 |
| **mac-13** | live: bots and queue jobs on 8 slots, leave mid-run | mac-8, mac-12 | mac-8, mac-12 |
| **mac-14** | research + bench MLX speech models on the Mac | mac-2 | mac-2 |

## Recommended next steps

### For Nathan (decisions)

1. ~~**Answer Decision 1**~~ — done 2026-12-16: DHCP reservation at
   111.1.2.83; mac-3 writes it as `mac.host`.
2. ~~**Answer Decision 2**~~ — done 2026-12-16: Remote Login yes. The box
   still needs its own key in the Mac's `~/.ssh/authorized_keys` before
   the sonnet cards can SSH from there (mac-2 carries that step).
3. ~~**Merge PR #451** (lw-4)~~ — merged 2026-12-14.

### Queue these cards now (no hardware needed)

These are box-side code and scripts. They can be built and merged before
anything else on the Mac:

- **mac-1**: `scripts/mac-node` + launchd plists
- **mac-10**: multi-arch Dockerfiles + `docker-bake.hcl`
- **mac-11**: RabbitMQ LAN + `cmd/redis-lan` proxy

### Unblocked (lw-4 merged, Decision 1 resolved)

- **mac-3**: `config/nodes.yaml` + resourced LAN listener
- **mac-5**: `cmd/jarvis-node` heartbeat agent
- **mac-9**: Nodes in stack-status + dashboard

### Mac hardware cards

Follow the cards in order: mac-2 → mac-7 → mac-8 → mac-12 → mac-13.
Each step verifies live on the Mac hardware (M1 Max at 111.1.2.83, on the
LAN, Remote Login on).

## What can be verified on the box today

- `bash -n scripts/mac-node` (once mac-1 is built) — syntax check only.
- `GOOS=linux GOARCH=arm64 go build ./...` (once mac-10 is built) —
  cross-compile check, no QEMU needed.
- `docker compose config -q` (once mac-11 updates compose) — config
  validation.
- `go test ./internal/resources/ ./cmd/resourced/` — unit tests for the
  node registry and slot pools (once mac-3/mac-4 are built).

**NOT VERIFIED LIVE**: the Mac is on the LAN (111.1.2.83, SSH verified from
both this Mac and the box on 2026-12-16), but no node software is deployed
yet — none of the Mac behaviour can be seen working on the running stack
until the cards above are built and deployed.

## Summary

- **Decisions resolved 2026-12-16**: mac.host = 111.1.2.83 (DHCP
  reservation), Remote Login = yes (dedicated key
  `id_ed25519_mac_m1` from Nathan's Mac; the box needs its own key added
  to the Mac's authorized_keys before mac-2). Battery and GPU-cap stay at
  defaults.
- **lw-4 (#451) merged 2026-12-14** — mac-4's blocker is gone.
- **3 cards ready to queue**: mac-1, mac-10, mac-11 (box-side code).
- **Unblocked behind them**: mac-3, mac-5, mac-9, then mac-4, mac-6/6b.
- **Hardware cards gated on code deps only**: mac-2, mac-7, mac-8, mac-12,
  mac-13, mac-14 (the M1 Max is on the network).

Next action: queue mac-1, mac-10 and mac-11; then mac-3/mac-5.