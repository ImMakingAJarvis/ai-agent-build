# M1 Max MacBook node: readiness checklist

Last checked: 2026-12-14

## Decisions for Nathan (status)

All four decisions from [mac-node-plan.md](work-board/mac-node-plan.md) are still open:

1. **DHCP reservation + `mac.host` fact** — OPEN
   - The Mac's LAN address is unknown, so `config/nodes.yaml` and all
     `<mac-ip>` references stay unresolved.
   - **Blocks**: mac-3 (node registry), and the Mac hardware cards (mac-2,
     mac-7, mac-8, mac-13, mac-14).
   - **Action needed**: Nathan gives the Mac a DHCP reservation and tells
     the agent the IP. The IP becomes `mac.host` in `config/facts.yaml`.

2. **Remote Login (SSH from the box to the Mac)** — OPEN
   - **Yes**: the sonnet cards (mac-2, mac-7, mac-8, mac-13, mac-14) run
     their Mac commands themselves over SSH.
   - **No**: each card writes the exact commands, Nathan runs them on the
     Mac, and pastes the output back. Slower, but no SSH needed.
   - **Action needed**: Nathan decides whether the box's agent may SSH into
     the Mac (a key restricted to Nathan's user).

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

### Blocked by lw-4 (PR #451, MERGEABLE)

lw-4 adds per-slot build leases (`Ledger.SetBrainSlots`, `brain-slot` lease
type). mac-4 needs it. The other cards in this group build on mac-3.

| card | title | depends | blocked by |
|---|---|---|---|
| **mac-3** | `config/nodes.yaml` + resourced LAN listener + node tokens + node states | none (once DHCP done) | Decision 1 |
| **mac-4** | resourced per-node brain-slot pools (remote slots leaseable) | mac-3, lw-4 | lw-4 #451, mac-3 |
| **mac-5** | `cmd/jarvis-node`: darwin/arm64 heartbeat agent | mac-3 | mac-3 |
| **mac-9** | Nodes in `jarvis-stack-status` + dashboard resources page | mac-3 | mac-3 |

**Evidence**:
- `internal/resources/resources.go` already has `RemotePrefix = "remote:"`
  and `RecordSelfReport` for remote devices, but remote leases are denied
  (read-only accounting). mac-4 changes that.
- `config/nodes.yaml` does not exist yet (mac-3 creates it).
- `cmd/jarvis-node/` does not exist (mac-5 creates it).
- `jarvis-stack-status` has no `nodes` field in `--json` output.

### Blocked until Mac hardware arrives

These cards run commands **on the Mac** (arm64, macOS, Metal). They need
the physical M1 Max MacBook, Remote Login (or Nathan to run the commands),
and the decisions above.

| card | title | depends | blocked by |
|---|---|---|---|
| **mac-2** | bring up the brain on the Mac, measure, pick the engine flags | mac-1 | Decision 2 (SSH), mac-1 |
| **mac-4** | resourced per-node brain-slot pools | mac-3, lw-4 | mac-3, lw-4 #451 |
| **mac-6** | local lane runs on any node's slot; lease watchdog + requeue | mac-4 | mac-4 |
| **mac-6b** | 4090 gates count only box-slot rounds | mac-6 | mac-6 |
| **mac-7** | live: first queue jobs on the Mac brain, leave and lid-close | mac-2, mac-5, mac-6, mac-6b | all above + Mac hardware |
| **mac-8** | bench 8 slots: per-slot ctx, KV type, 1×P8 vs 2×P4 | mac-7 | mac-7 + Mac hardware |
| **mac-12** | `mac/compose.yml`: bots on the Mac with slot leases | mac-4, mac-10, mac-11 | mac-4, mac-10, mac-11 |
| **mac-13** | live: bots and queue jobs on 8 slots, leave mid-run | mac-8, mac-12 | mac-8, mac-12 + Mac hardware |
| **mac-14** | research + bench MLX speech models on the Mac | mac-2 | mac-2 + Mac hardware |

## Recommended next steps

### For Nathan (decisions)

1. **Answer Decision 1**: give the Mac a DHCP reservation (e.g.,
   `111.1.2.XXX`) and tell the agent the IP. This unblocks mac-3.
2. **Answer Decision 2**: decide whether the box's agent may SSH into the
   Mac. This determines how the sonnet cards run.
3. **Merge PR #451** (lw-4): it is MERGEABLE. This unblocks mac-4 and the
   node registry cards.

### Queue these cards now (no hardware needed)

These are box-side code and scripts. They can be built and merged before
the Mac arrives:

- **mac-1**: `scripts/mac-node` + launchd plists
- **mac-10**: multi-arch Dockerfiles + `docker-bake.hcl`
- **mac-11**: RabbitMQ LAN + `cmd/redis-lan` proxy

### After lw-4 merges + DHCP done

- **mac-3**: `config/nodes.yaml` + resourced LAN listener
- **mac-5**: `cmd/jarvis-node` heartbeat agent
- **mac-9**: Nodes in stack-status + dashboard

### When the Mac arrives

Follow the cards in order: mac-2 → mac-7 → mac-8 → mac-12 → mac-13.
Each step verifies live on the Mac hardware.

## What can be verified on the box today

- `bash -n scripts/mac-node` (once mac-1 is built) — syntax check only.
- `GOOS=linux GOARCH=arm64 go build ./...` (once mac-10 is built) —
  cross-compile check, no QEMU needed.
- `docker compose config -q` (once mac-11 updates compose) — config
  validation.
- `go test ./internal/resources/ ./cmd/resourced/` — unit tests for the
  node registry and slot pools (once mac-3/mac-4 are built).

**NOT VERIFIED LIVE**: none of the Mac behaviour can be seen working on the
running stack until the M1 Max arrives and the cards above are deployed.

## Summary

- **3 cards ready now**: mac-1, mac-10, mac-11 (box-side code).
- **2 decisions block progress**: DHCP reservation (blocks mac-3), Remote
  Login (determines how sonnet cards run).
- **1 PR blocks the slot pool**: lw-4 (#451) is MERGEABLE, waiting for
  review/merge.
- **9 cards need Mac hardware**: mac-2, mac-4, mac-6, mac-6b, mac-7, mac-8,
  mac-12, mac-13, mac-14.

Nathan's next action: answer the two open decisions, merge lw-4, and queue
the three ready cards.