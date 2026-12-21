# The M1 Max MacBook as a cluster node

Nathan (2026-12-13): his MacBook Pro (M1 Max, 64 GB) joins as a node on
the 10 GbE LAN and runs more copies of the Q4 brain (about 20 GB each).
They are extra local slots for the one job queue, not a second system.
resourced and the resource dashboard must see the node, its memory and
who is using it. The laptop sleeps and leaves the house, so jobs must
never be stranded on it. He also remembers a Mac voice model that ran
badly on an M1; find out which one, and what runs well now.

Framing: there is one job queue. VRAM anywhere becomes slots. A new
machine adds slots to the same scheduler (resourced leases). New
behaviour arrives as a plugin on the event bus. No private queues and
no private schedulers.

Board: epic [MAC-1](http://111.1.2.222:8088/jarvis/browse/MAC-1)
(Plane project `MAC`).

## Names — two machines, two architectures

Every card spells these out, because they are easy to mix up:

| name | hardware | OS | CPU arch | GPU API | Docker image platform | host binary target |
|---|---|---|---|---|---|---|
| **the box** | Ryzen + RTX 4090 24 GB, 111.1.2.27 | Linux | **amd64** (x86_64) | CUDA | `linux/amd64` | `linux/amd64` |
| **the Mac** | M1 Max, 64 GB unified memory, **111.1.2.83** | macOS | **arm64** (Apple Silicon) | Metal | `linux/arm64` (no GPU) | `darwin/arm64` |

- Node id: `mac-m1`. resourced device name: `remote:mac-m1`.
- The Mac's LAN address is **111.1.2.83** — DHCP reservation, resolved
  2026-12-16 (`docs/mac-node-readiness.md`, PR #716). The `<mac-ip>`
  placeholders left in the card snippets below mean that address; the
  `mac.host` fact itself is still unwritten (mac-3 adds it to
  `config/facts.yaml`).

## LAN arrival — verified live 2026-12-21

The Mac is on the LAN and reachable from the box (checked from this
round, not from the readiness doc's 2026-12-16 note):

- `ping 111.1.2.83` — 0% loss; ARP `de:98:7c:67:c9:c3` REACHABLE on the
  10 GbE USB adapter; TCP 22 open.
- **Reachable, but not registered anywhere yet** — the node is invisible
  to the scheduler:
  - resourced `/state` lists only `brain-slot`, `cpu`, `gpu`, `igpu`;
    no `remote:mac-m1`. resourced still listens on `172.17.0.1:9104`
    only, so the LAN cannot reach it (mac-3 adds the LAN listener).
  - `mac.host` is not in `config/facts.yaml` and `config/nodes.yaml`
    does not exist yet (both mac-3).
  - SSH from the box to `agent@111.1.2.83` fails `Permission denied
    (publickey)` — the box's key is not in the Mac's `authorized_keys`
    yet (mac-2 carries that step; Nathan's own `ssh mac-m1` works from
    the Mac side).
- Plane: the MAC project holds MAC-2 (card mac-1, Blocked), MAC-3
  (card mac-10, Ready) and MAC-4 (card mac-11, Blocked). **The mac-3
  card — node registry, LAN listener, `mac.host` fact — has no Plane
  item yet**, and it is the card that makes the node real to the stack.

## Today (checked live 2026-12-13)

- **The brain on the box:** Strata `0.2.29-cuda13` runs
  Qwen4-35B-A3B UD-IQ4_XS. The GGUF is 20,516,282,464 B (19.1 GiB). At
  q4_0, each 256K slot costs about 2.0 GiB of KV (about 7–8 KiB per
  token; `docs/engine-choice.md`). Speed is about 245 tok/s for one
  stream and about 400 tok/s across 4 slots.
- **resourced already knows remote devices (EVB-37):**
  - `POST /device-report` → `RecordSelfReport`; `ExpireRemotes`
    expires a silent device after 3 min.
  - `remote:*` devices are **read-only accounting**: a lease on them
    is denied.
  - resourced listens on `172.17.0.1:9104` only, so the LAN cannot
    reach it.
- **Per-slot brain leases are in lw-4 (PR #451, open, conflicting):**
  - resourced: `Ledger.SetBrainSlots` and `FreeBrainSlots`, plus
    `Lease.Slot`.
  - jarvis-jobs: `internal/brainlease`.
  - agent-run: `local_workers`.
  - The node pool cards below build on that PR. They do not duplicate
    it.
- **Local dispatch:**
  - `jarvis-jobs next` checks `driverUp(local)` against
    `JARVIS_BRAIN_URL` (default `http://127.0.0.1:11434`).
  - `scripts/agent-local` takes the engine URL from
    `ENGINE_URL`/`OLLAMA_URL`.
  - It reads the key from `/var/lib/jarvis/engine/strata-api-key`.
  - So there is one fixed engine per box.
- **Buses:**
  - RabbitMQ 5672 and Redis 6379 are bound to 127.0.0.1 on the box.
    MQTT 1883 is on all interfaces.
  - `docs/remote-capworker.md` assumes the LAN can reach 5672 and
    resourced. As deployed, it cannot.
  - `rabbitmq/remote-user.sh` makes a least-privilege `remote-<node>`
    user, but grants no `agent.*.inbox` access.
  - Redis has no password.
- **engine-lan** (:11440) proxies the box brain to the LAN with no
  client auth. Hermes on the Mac was its first client.
- **Multi-arch:**
  - No Dockerfile uses `TARGETARCH`, and nothing builds `linux/arm64`
    or `darwin/arm64`.
  - `docker/review/Dockerfile:30-31` downloads an amd64 `gh`.
  - The CUDA images (engine, moshi, voicechat, art, vlm, igpu,
    nvidia-exporter) are box-only by nature.
- **Voice:**
  - Moshi is a 4090 tenant in the voice window (ELR-140).
  - The model that "ran badly on an M1" is almost certainly **Moshi
    MLX**. Its FAQ says: *"Can Moshi run on a M1 … Sadly we do not
    think this is currently possible."* Field reports range from
    "extreme slow even with q4" (M1 16 GB) to "conversation stops after
    ~5 minutes" (M1 Max 64 GB, issue #51).
  - Nothing about it is in the repo or the job history.

## What runs on an M1 Max (research, 2026-12-13)

- **Docker on macOS has no Metal**, so the brain runs natively. Only
  GPU-free helpers may run in Docker Desktop (`linux/arm64`).
  Containers reach the native brain at `host.docker.internal:<port>`.
- **llama.cpp, built from source, is the fastest measured path.**
  Qwen4-35B-A3B Q4_K_M on an M1 Max 64 GB (llama.cpp b12973):
  - pp512 614 tok/s and tg128 50 tok/s;
  - about 24 GiB wired;
  - at 98.6K context, 572 pp / 35 tg (Q8_0).
  - With MTP (`--spec-type draft-mtp`), generation reaches 49–53 tok/s
    against a 41–42 baseline. But **MTP needs `--parallel 1`**, so it
    is only for a single-slot setup.
  - llama-server serves Anthropic `/v1/messages`.
  - Homebrew has no Sonoma bottle and lags upstream, so the node builds
    a pinned tag from source.
- **Strata on Mac** (v0.2.29 dmg, Metal engine) has a Terminal server
  with `/v1/messages` and `--parallel N`, but:
  - it does **not** list our UD-IQ4_XS quant (only UD-Q4_K_XL and up);
  - its KV is int8 only;
  - its Qwen4 numbers are from an M5 Max only;
  - prompt reading is about 10× slower on macOS 15.

  It is a candidate to measure, not the default.
- **MLX:**
  - About 42 tok/s for Qwen4-35B-A3B 4-bit on M1 Max, with prefill of
    only 80–134 tok/s.
  - `mlx_lm.server` batches, but not with `--kv-bits`.
  - `/v1/messages` is only in the experimental `server_v2`.
  - It loses to GGUF on the M1.
- **GPU memory cap:**
  - By default, Metal keeps about 75% of RAM resident: **about 48 GB**
    on 64 GB.
  - Raise it with `sudo sysctl iogpu.wired_limit_mb=<MB>` (Sonoma and
    later; `0` resets it). It is lost on reboot, so a root LaunchDaemon
    sets it at boot. Guides use 55296 (54 GB) on 64 GB machines.
  - Going higher squeezes macOS into swap and can freeze the laptop.
- **Prefill is the weak point:**
  - At about 600 tok/s, a cold 70K-token Claude Code prompt takes about
    2 minutes.
  - Later turns reuse the cached prefix (llama-server keeps a prompt
    cache per slot), so only the first turn of a round pays this cost.
  - Eight cold starts at once would queue behind each other.
- **Launchd:**
  - The brain runs as a **LaunchAgent** in Nathan's logged-in session.
    No source confirms that Metal compute works from a LaunchDaemon
    before login.
  - The node therefore serves only while Nathan is logged in, which
    matches "the laptop comes and goes".
  - `caffeinate -i -s` stops idle and system sleep, but **only on AC**.
    Closing the lid still sleeps the Mac. We treat that as the node
    leaving, and do not fight it.

## Sizing — one copy at 8 slots, not two copies

Memory math (GiB):
- Weights: IQ4_XS = 19.1; Q4_K_M ≈ 21–24 wired, as measured.
- KV per token per slot: q4_0 ≈ 7.5 KiB, q8_0 ≈ 14 KiB, f16 ≈ 24 KiB.
  These are box measurements for this hybrid-attention model; mac-2
  re-measures them on Metal.
- Compute buffers: about 3.
- macOS plus apps: about 8.
- The Docker Desktop VM (bots): cap it at 6.

| layout | slots × ctx per slot | KV type | weights | KV | compute | GPU wired total | fits the 48 GB default? |
|---|---|---|---|---|---|---|---|
| **A: 1 copy** | 8 × 128K | q4_0 | 19.1 | 7.5 | 3 | **≈ 30** | yes, with about 18 left for voice |
| A | 8 × 128K | q8_0 | 19.1 | 14 | 3 | ≈ 36 | yes |
| A | 8 × 128K | f16 | 19.1 | 24 | 3 | ≈ 46 | barely; no room for voice |
| A | 8 × 64K | f16 | 19.1 | 12 | 3 | ≈ 34 | yes |
| A | 8 × 256K | q4_0 | 19.1 | 15 | 3 | ≈ 37 | yes |
| B: 2 copies | 2 × (4 × 128K) | q4_0 | 38.2 | 7.5 | 6 | ≈ 52 | **no**; needs `iogpu.wired_limit_mb=55296` and leaves about 10 for macOS + Docker |
| B | 2 × (4 × 64K) | q4_0 | 38.2 | 3.75 | 6 | ≈ 48 | at the limit |

**Recommendation: layout A.** One llama-server with `-np 8`
(`--parallel 8`), `-c` equal to 8 × the per-slot context, `-fa on`, and
`--cache-type-k/v q8_0` (or q4_0).
- It gives the same 8 slots as two copies with half the weights.
  Qwen4-35B-A3B is a MoE with 3B active, and batching is cheap on it.
  On the box, P=4 gave 1.6× the aggregate tok/s of P=1.
- It also leaves about 12–18 GB free under the default cap for a voice
  model.
- **Target per-slot context at 8 slots: 128K** (the same as the box, so
  every local job fits).
- **Fallback:** if Metal flash attention with a quantized KV is slow
  (since b10532 it dequantizes q4_0/q8_0 to F16 inside the kernel), use
  **8 × 64K f16**. If 64K is too small for Claude Code rounds, use
  **4 × 128K f16** (≈ 34 GiB).

llama.cpp splits `-c` evenly across `-np` slots unless `--kv-unified` is
set. With an explicit `-np`, use a split KV so that no slot can starve
the others.

mac-8 benchmarks A against B and the KV types, then sets the defaults.
Two copies only win if one server cannot keep 8 streams busy.

## Design

### 1. The Mac runs the model, and the box still runs the rounds

Milestone 1 needs no worktrees, git or `jarvis-*` CLIs on the Mac.

- A local job still runs as a round **on the box** (amd64): agent-run,
  its worktree, Claude Code, gh.
- Only its model calls go over the LAN to the Mac brain.
- The local lane leases **a brain slot on any node**. The lease answer
  carries the node's engine endpoint, key file path and per-slot
  context. The round's `ENGINE_URL` (`ANTHROPIC_BASE_URL`), key and
  `LOCAL_CONTEXT_TOKENS` come from that answer.

So the Mac adds 8 local slots to the same queue, and nothing else about
a round changes.

### 2. The node registry: `config/nodes.yaml`

This is a new file and the single source for the nodes. resourced reads
it, and it goes in `restart_on:`.

```yaml
nodes:
  - id: mac-m1                 # resourced device remote:mac-m1
    arch: arm64                # Apple Silicon (the box is amd64)
    os: darwin                 # macOS, Metal
    host: <mac-ip>             # = facts mac.host
    engine:
      url: http://<mac-ip>:11434
      api_key_file: /var/lib/jarvis/nodes/mac-m1/brain-api-key   # on the box, 0600
      model: qwen4-35b-a3b     # llama-server --alias
      slots: 8
      ctx_per_slot: 131072
    node_token_file: /var/lib/jarvis/nodes/mac-m1/node-token     # on the box, 0600
    owner: nathan
    allow_owners: [nathan]     # who may lease its slots
    serve_on_battery: false
    drain_grace: 10m
```

Secrets live in files. The repo only names the paths.

### 3. resourced: nodes are slots, with three states

- **A LAN listener** `111.1.2.27:9105`, beside the existing
  `172.17.0.1:9104`. It serves only these routes, and every call needs
  `Authorization: Bearer <node token>`:
  - `POST /node/heartbeat`
  - `POST /node/leave`
  - `POST /node/join`
  - `GET /healthz`

  Everything else (leases, `/state`) stays on 9104, so a Mac cannot
  take leases on the box.
- **Heartbeat** from `jarvis-node` on the Mac, every 10 s. It carries:
  - arch, os;
  - `mem_total_mb` and `wired_limit_mb`;
  - engine state: up, slots and `ctx_per_slot`, from the local
    `/health` and `/slots`;
  - AC or battery, and battery %;
  - its version.

  The answer carries `drain: true|false`, so the box can ask the node
  to drain.
- **resourced also probes** the Mac engine `/health` itself, every
  10 s. A heartbeat alone does not prove the box can reach the brain.
- **Node states:**
  - `up`: its slots are in the brain-slot pool.
  - `draining`: no new leases; current leases run to the end or to
    `drain_grace`. Entered on `mac-node leave`, on battery when
    `serve_on_battery: false`, or on battery below 20%.
  - `away`: no heartbeat for 30 s, **or** 3 failed `/health` probes in
    a row. Its leases are revoked at once.
- **Per-node brain-slot pools.** lw-4's `SetBrainSlots` becomes
  `SetBrainSlots(device, ids)`:
  - `gpu` keeps the box's pool;
  - `remote:mac-m1` gets slots 0–7 while it is `up`.

  A `brain-slot` lease request with no device takes the best free slot
  on any `up` node:
  1. the box first (fastest prefill);
  2. then the Mac.

  The lease records `device`, `slot` and `owner`. A lease on a node
  whose `allow_owners` does not include the requester's owner is
  denied.
- **Events.** resourced publishes `node.up`, `node.draining`,
  `node.away` and `lease.revoked` (with lease id, job id and reason) on
  the `events` exchange. Plugins, the dashboard and Discord notes
  listen there. There is no new bus.

### 4. Come-and-go: no job is stranded

| what happens | node state | effect on rounds |
|---|---|---|
| `mac-node leave` | draining → (leases end) → away, brain unloaded | running rounds finish; nothing new starts |
| unplugged (battery), `serve_on_battery: false` | draining | same; back to `up` on AC |
| lid closed / sleep / Wi-Fi lost / taken out of the house | away after 30 s | leases revoked; rounds killed by PID and requeued |
| `mac-node join`, or the Mac wakes with jarvis-node running | up after one heartbeat plus one good `/health` | slots join the pool |

When a lease is revoked:
1. agent-run's per-round watchdog sees it within 15 s (it polls
   `GET /lease/<id>` on 9104).
2. It kills that round's process group **by PID**.
3. It runs `jarvis-jobs requeue <job> --reason "node mac-m1 away"`.

The worktree is on the box, so only the in-flight turn is lost. The
next round resumes from the job's notes and continuation like any
retried round. A requeued job may land on the box or on the Mac. The
lease decides, not the job.

### 5. Comms over the 10 GbE LAN: reuse what exists

**The box's link is 1 GbE today.** The USB NIC `enxf44dad08206f`
reports 1000 Mb/s (checked 2026-12-13). A 10 GbE path needs a 10 GbE
NIC on the box as well as the Thunderbolt adapter on the Mac. Nothing
below depends on it, because tokens and messages are small. It only
speeds up the one-time ~20 GB model copy (about 3 min at 1 GbE) and the
image loads. mac-2 records `iperf3` throughput and RTT, so the gain can
be judged.

| traffic | path | auth (no secret in the repo) |
|---|---|---|
| brain inference for box rounds | box → `http://<mac-ip>:11434` (llama-server `/v1/messages`) | Bearer key, generated on the Mac by `mac-node install`, copied to the box key file |
| brain inference for Mac containers | `http://host.docker.internal:11434` | same key, given to the containers via `mac/.env` (gitignored) |
| node heartbeat / leave / join | Mac → `http://111.1.2.27:9105` | node token, generated on the box by `resourced node-token mac-m1`, copied to the Mac `~/.config/jarvis/node-token` (0600) |
| mailboxes `agent.<name>.inbox`, cap requests/results (`cap.*`, `flow.*`), `events` | jarvis-mq / RabbitMQ `111.1.2.27:5672` (LAN bind added in mac-11) | broker user `remote-mac-m1` from `rabbitmq/remote-user.sh`, extended with `--mailbox <name>` for `agent.<name>.inbox` |
| fast shared state and streams (presence, counters, short-lived conversation state, stream fan-out) | Redis, through `cmd/redis-lan` on `111.1.2.27:6380` → `redis:6379` | Redis ACL user `node-mac-m1`; the proxy rejects any session whose first command is not `AUTH <non-default user> …`; the ACL file is generated on the box, not committed |

Rule of thumb:
- **Durable, must arrive** → jarvis-mq/RabbitMQ (mailboxes, cap
  results, events).
- **Fast and losable, or a stream with consumer groups** → Redis.
- **Model tokens** → HTTP to the engine.
- **Node control** → resourced HTTP.

**In-flight messages when the laptop leaves:**
- AMQP deliveries a Mac consumer has not acked go back to the queue
  when its connection drops. Another consumer, or the Mac when it is
  back, gets them.
- Mailboxes are durable, persistent and have no TTL, so messages for a
  Mac bot wait in its inbox.
- Redis stream entries a Mac consumer read but did not ack stay
  pending. The box reclaims them with `XAUTOCLAIM` after 60 s.
- Model calls in flight fail. The round is requeued (section 4).

**Risks to note in the specs:**
- Binding 5672 to the LAN also exposes the main broker user. mac-11
  checks that its password is long and random first.
- engine-lan :11440 already serves the box brain to the LAN with no
  client auth (unchanged by this plan).

### 6. The Mac runner: one command

`scripts/mac-node` is a bash 3.2 script (macOS ships bash 3.2: no
`declare -A`, `mapfile`, `${x,,}` or `|&`). It is the only thing
Nathan types:

    mac-node install     # build llama.cpp (pinned tag, Metal), fetch the GGUF, write plists, keys
    mac-node start|stop  # load/unload the brain LaunchAgent
    mac-node join|leave  # tell resourced (leave = drain, then unload)
    mac-node status      # engine, slots, memory, wired limit, node state as the box sees it
    mac-node build       # darwin/arm64 host binaries, linux/arm64 images
    mac-node uninstall

launchd jobs on the Mac:

| label | kind | what |
|---|---|---|
| `com.jarvis.mac-brain` | LaunchAgent (Nathan's session) | `llama-server` on `0.0.0.0:11434`, `--api-key-file`, flags from `~/.config/jarvis/mac-node.env` |
| `com.jarvis.node` | LaunchAgent | `jarvis-node` (darwin/arm64): heartbeat; holds `caffeinate -i -s` while up and on AC |
| `com.jarvis.wired-limit` | LaunchDaemon (root, at boot) | `sysctl iogpu.wired_limit_mb=<N>`, only if mac-8 picks a value above the default |

The model file comes from Hugging Face on the Mac
(`unsloth/Qwen4-35B-A3B-GGUF`, the same UD-IQ4_XS shards as the box).
Its sha256 is checked against the box's copy, so no SSH or credentials
are needed for the 20 GB copy.

### 7. Bots on the Mac (milestone 2)

- `mac/compose.yml` is a separate compose file for the Mac, all
  `linux/arm64`. It is not the box compose: that file hardcodes
  `/home/agent` and CUDA services.
- Each bot is a GPU-free container. It reaches the brain at
  `host.docker.internal:11434` and the buses over the LAN (section 5).
- Every bot takes a brain-slot **lease** (device `remote:mac-m1`, its
  owner) before it calls the brain and releases it after. The 8 slots
  are shared by the queue's local rounds and the 4–5 bots under one
  scheduler.
- Hermes (Nathan's own app) is documented as a lease holder; it is not
  rebuilt.
- **Multi-arch images:**
  - The arch-clean Dockerfiles become `TARGETARCH`-aware.
  - `docker-bake.hcl` builds `linux/amd64` + `linux/arm64` for the
    GPU-free images and `linux/amd64` only for the CUDA ones.
  - The Mac builds its images natively (`mac-node build`), so there is
    no registry and no push secret.
  - The box checks the arm64 path by cross-compiling Go
    (`GOOS=linux GOARCH=arm64`, `GOOS=darwin GOARCH=arm64`).

### 8. Seen by the dashboard and the stack status

- resourced `/state` `devices` gains the node fields:
  - `node_state`, `arch`, `os`;
  - `mem_total_mb`, `wired_limit_mb`;
  - `slots_total` / `slots_free`;
  - `power`, `last_heartbeat`.

  `leases` already carry `device`, `slot`, `owner` and `holder`.
- dash-plan-1's resources page reads exactly these fields. One card
  per machine (the box: amd64, CUDA 4090; the Mac: arm64, Metal,
  unified memory) shows each slot and who holds it (user, job, model).
- `jarvis-stack-status` gains a **Nodes** section: state, arch/os,
  memory, slots used/free, power, last heartbeat. The MACHINE SNAPSHOT
  in every round prompt then shows the Mac.
- Owners (mu): a lease carries `owner`, and `allow_owners` on the node
  gates who may use it. The round-robin across owners covers every
  node's slots.

## Decisions for Nathan

1. **DHCP reservation** for the Mac, and its address (it becomes the
   `mac.host` fact). — **RESOLVED 2026-12-16: 111.1.2.83** (mac-3
   writes the fact).
2. **Remote Login.** May the box's agent SSH into the Mac (Remote
   Login, a key restricted to Nathan's user)? — **RESOLVED 2026-12-16:
   yes**, Remote Login is on at 111.1.2.83; the box still needs its own
   key in the Mac's `authorized_keys` (mac-2 carries that step; box→Mac
   SSH fails publickey as of 2026-12-21). Original text:
   - Yes: the sonnet cards (mac-2, mac-7, mac-8, mac-13, mac-14) run
     their Mac commands themselves.
   - No: each of those cards writes the exact commands, Nathan runs
     them, and pastes the output back in a Discord reply. That is
     slower.
3. **Serve on battery?** The default is no: the node drains on
   battery.
4. **Raise the GPU cap?** The default is no (48 GB is enough for
   layout A). Yes only if mac-8 shows that two copies win.

## Cards

Drivers (Nathan, 2026-12-12): every card runs on the local model
unless it benchmarks, restarts or swaps out a brain. Those run on
Sonnet, with the reason in the card heading.

Milestone 1 (**the Mac runs a brain and takes local jobs from the
queue**) is mac-1 to mac-7. Parallel-8 tuning, multi-bot, comms and
voice come after.

| id | driver | depends | title |
|---|---|---|---|
| mac-1 | local | - | `scripts/mac-node` + launchd plists + mac-brain spec |
| mac-2 | sonnet | mac-1 | bring up the brain on the Mac, measure, pick the engine flags |
| mac-3 | local | - | `config/nodes.yaml` + resourced LAN listener, node token, node states |
| mac-4 | local | mac-3, lw-4 | resourced per-node brain-slot pools (remote slots leaseable) |
| mac-5 | local | mac-3 | `cmd/jarvis-node`: darwin/arm64 heartbeat agent |
| mac-6 | local | mac-4 | local lane runs on any node's slot; lease watchdog + requeue |
| mac-6b | local | mac-6 | 4090 gates (swap/voice/game windows, loopd's slot-0 gate) count only box-slot rounds |
| mac-7 | sonnet | mac-2, mac-5, mac-6, mac-6b | live: first queue jobs on the Mac brain, leave and lid-close |
| mac-8 | sonnet | mac-7 | bench 8 slots: per-slot ctx, KV type, 1×P8 vs 2×P4 |
| mac-9 | local | mac-3 | Nodes in `jarvis-stack-status` and the dashboard |
| mac-10 | local | - | multi-arch: `TARGETARCH` Dockerfiles, `docker-bake.hcl`, darwin/arm64 binaries |
| mac-11 | local | - | comms: RabbitMQ LAN bind + mailbox grant, `cmd/redis-lan` + ACL user |
| mac-12 | local | mac-4, mac-10, mac-11 | `mac/compose.yml`: bots on the Mac with slot leases |
| mac-13 | sonnet | mac-8, mac-12 | live: 4–5 bots + queue jobs at 8 slots, leave mid-run |
| mac-14 | sonnet | mac-2 | research + bench MLX speech models on the Mac beside the brain |

Every card:
- Read the spec of each service you touch first (`specs/`), and update
  it in the same PR.
- `go build ./... && go vet ./... && go test ./...` passes (it includes
  `./specs`).
- `bash -n` every script you touch.
- One PR per card, with an `## Impact checked` section from
  `jarvis-impact --base origin/main`.
- Never stop or restart the box brain (`jarvis-engine`).
- In text, write "the box (amd64, Linux)" and "the Mac (arm64, macOS)".
  Never write just "arm" or "the node" where it could mean either.

---

### mac-1 — `scripts/mac-node` + launchd plists + mac-brain spec (driver: local)

Files:
- `scripts/mac-node` (new);
- `mac/launchd/com.jarvis.mac-brain.plist`,
  `mac/launchd/com.jarvis.node.plist`,
  `mac/launchd/com.jarvis.wired-limit.plist` (templates with
  `__HOME__`, `__BIN__` placeholders);
- `mac/mac-node.env.example`;
- `scripts/mac_node_test.go` (new);
- `specs/mac-brain.md` (new);
- `docs/mac-node.md` (new runbook).

The script runs on the Mac (arm64, macOS). It is written for **bash
3.2**: no associative arrays, `mapfile`/`readarray`, `${var,,}`, `|&`
or `coproc`.

Subcommands:
- **`install`:**
  - checks `uname -sm` = `Darwin arm64`, else exits 2 with "mac-node
    runs on the Mac (arm64 macOS) only";
  - needs Xcode CLT, cmake and git: it prints the `xcode-select
    --install` / `brew install cmake` line and exits 1 if any is
    missing;
  - clones `ggml-org/llama.cpp` at `LLAMA_CPP_TAG` (from the env file;
    mac-2 pins it) into `~/.local/share/jarvis/llama.cpp`, builds with
    `cmake -B build -DGGML_METAL=ON && cmake --build build -j`, and
    installs `llama-server` to `~/.local/bin`;
  - downloads the GGUF shards into `~/.local/share/jarvis/models/`
    with `curl -L --fail -C -` from `https://huggingface.co/<repo>/resolve/main/<file>`
    for each file in `MODEL_FILES` (repo `MODEL_REPO`). There is no
    Python dependency;
  - checks each sha256 against `MODEL_SHA256` (space-separated, same
    order);
  - generates the brain API key with `openssl rand -hex 32` into
    `~/.config/jarvis/brain-api-key` (0600) unless it exists;
  - copies `mac-node.env.example` to `~/.config/jarvis/mac-node.env`
    unless it exists;
  - renders the plists into `~/Library/LaunchAgents/`;
  - prints the two copy steps for Nathan:
    - the brain key to the box at
      `/var/lib/jarvis/nodes/mac-m1/brain-api-key`;
    - the node token from the box to `~/.config/jarvis/node-token`.

    With Remote Login on, it prints the `scp` lines; otherwise
    `pbcopy` hints.
- **`start` / `stop`:** `launchctl bootstrap gui/$(id -u) <plist>` /
  `launchctl bootout gui/$(id -u)/com.jarvis.mac-brain`. `start` then
  waits up to 180 s for `curl -sf http://127.0.0.1:${PORT}/health`.
- **`join` / `leave`:**
  - `curl -X POST -H "Authorization: Bearer $(cat ~/.config/jarvis/node-token)" http://${BOX_HOST}:9105/node/join|leave`.
  - `leave` then polls `GET /healthz?node=mac-m1` until the box says
    `away` or `drained` (max `DRAIN_GRACE` + 60 s), then runs `stop`.
  - `join` runs `start` first.
- **`status`:**
  - the engine: `/health`, and `/slots` with the key;
  - `sysctl -n hw.memsize iogpu.wired_limit_mb`;
  - `pmset -g batt | head -2`;
  - the node state from the box's `/healthz`;
  - exits 1 if the engine is down.
- **`uninstall`:** `stop`, `bootout` all jobs, removes the plists.
  Models and keys stay unless `--purge`.
- **`build`:** a stub that prints "added in mac-10".
- **`--dry-run`** on install/start prints every command and the
  rendered plists instead of running them. That is how the box tests
  the script.

The brain plist runs:

    llama-server --host 0.0.0.0 --port ${PORT} \
      -m ${MODEL_PATH} --alias ${MODEL_ALIAS} \
      -np ${SLOTS} -c $((SLOTS*CTX_PER_SLOT)) -fa on \
      --cache-type-k ${KV_TYPE} --cache-type-v ${KV_TYPE} \
      --api-key-file ~/.config/jarvis/brain-api-key --jinja ${EXTRA_FLAGS}

Settings:
- `RunAtLoad` and `KeepAlive` (`SuccessfulExit` false).
- Logs go to `~/Library/Logs/jarvis/mac-brain.log`.
- Env file defaults: `PORT=11434`, `SLOTS=8`, `CTX_PER_SLOT=131072`,
  `KV_TYPE=q8_0`, `MODEL_ALIAS=qwen4-35b-a3b`, `BOX_HOST=111.1.2.27`,
  `NODE_ID=mac-m1`, `DRAIN_GRACE=600`.

`specs/mac-brain.md`:
- `kind: external`, `status: optional`, `ports: ["11434 (on the Mac)"]`.
- Purpose: the arm64 macOS Metal brain.
- Sections:
  - Deploy: the mac-node commands;
  - Verify live: `mac-node status` on the Mac and
    `curl -sf http://<mac-ip>:11434/health` from the box;
  - Failure modes: lid closed → away; wired cap; prefill slow.

Test (`scripts/mac_node_test.go`, run on the box):
- `bash -n scripts/mac-node`;
- grep the script for the bash-4-only constructs listed above (must
  find none);
- run `MAC_NODE_FAKE_UNAME="Darwin arm64" scripts/mac-node --dry-run install`
  with `HOME` set to a temp dir; assert the rendered brain plist
  contains `-np 8` and `--api-key-file`;
- run it with `MAC_NODE_FAKE_UNAME="Linux x86_64"` and assert exit 2.

Check: `go test ./scripts/ ./specs/`; `bash -n scripts/mac-node`.

### mac-2 — bring up the brain on the Mac, measure, pick the flags (driver: sonnet — it starts and benchmarks a brain on the Mac)

Needs Decision 2. Without Remote Login, write the commands into the
Discord note and wait for Nathan's pasted output.

On the Mac (arm64, macOS, Metal):
1. Run `mac-node install`, then `mac-node start` with the defaults.
2. Record `sysctl -n hw.memsize iogpu.wired_limit_mb`, the macOS
   version, and the llama.cpp tag.
3. Measure with `llama-bench` and with real requests through
   llama-server:
   - pp512, pp8192, and tg128 at 1 slot;
   - the same for UD-IQ4_XS (the box's file) and Q4_K_M;
   - KV `q8_0` vs `q4_0` vs `f16` with `-fa on`;
   - MTP at `--parallel 1` (`--spec-type draft-mtp`) for the
     single-slot number;
   - the time to first token for a 70K-token prompt, cold and warm
     (cached prefix);
   - wired memory from `sudo powermetrics` or Activity Monitor at
     `-np 8`.
4. **Run Strata's Mac server too.** This is not optional: Nathan's
   layout (voice, 2026-12-13) names Strata as the brain engine on
   Metal. Use release v0.2.29,
   `strata-q4-lite-0.1.77-macos-arm64-metal`, the same release as the
   box image. Stop llama-server first (`mac-node stop`): two copies do
   not fit side by side. Then run `strata launch --no-tui --access lan
   --port 11444 --parallel 1`, and then `--parallel 8`.
   - Try UD-IQ4_XS through `--model-path` pointing at the files already
     copied. The box image's own control code does not refuse it on a
     64 GB Mac: `qwen4_family.metal_ud_hidden("UD-IQ4_XS", "metal", 64)`
     is `False` in 0.2.29. It is only missing from the Mac app's menu
     (`mac_fit.RECOMMENDED`).
   - If it refuses or fails, try UD-Q4_K_XL, the quant Strata's Mac
     release notes list.
   - Expect int8 K/V only on the Mac. The M1 Max keeps one prompt-kernel
     switch off, and prompts read about 10× slower below macOS 26
     (Strata `docs/MAC.md`).
   - Record the same numbers as step 3.
   - Step 5 picks the engine by those numbers. If llama-server wins,
     record why Strata lost in `docs/engine-choice.md`, so the choice
     against Nathan's stated layout is explicit.
4a. Record the link: `iperf3 -c <mac-ip>` from the box (both
   directions) and `ping -c 20`. The box side is 1 GbE today (§5).
5. Pick `LLAMA_CPP_TAG`, `MODEL_FILES`/`MODEL_SHA256`, `KV_TYPE` and
   `CTX_PER_SLOT` for 8 slots, and commit them to
   `mac/mac-node.env.example`.
6. Write the numbers into `docs/engine-choice.md` (new section "The Mac
   (arm64, M1 Max)") and `specs/mac-brain.md`.
7. Confirm from the box:
   `curl -s -H "Authorization: Bearer <key>" http://<mac-ip>:11434/v1/messages`
   answers a short prompt (key read from the box key file, never
   printed).

Check:
- the numbers are in the doc;
- `curl -sf http://<mac-ip>:11434/health` from the box returns 200;
- the box brain was not touched.

### mac-3 — node registry, LAN listener, node token, node states (driver: local)

Files:
- `config/nodes.yaml` (new; the mac-m1 entry from Design §2, with
  `host: <mac-ip>` until Decision 1);
- `internal/nodes/` (new: `Load(path) ([]Node, error)` with validation:
  id unique; arch ∈ {amd64, arm64}; os ∈ {linux, darwin}; slots 1..16;
  url http(s));
- `cmd/resourced/main.go`;
- `cmd/resourced/nodes.go` (new);
- `internal/resources/resources.go`;
- `systemd/resourced.service`;
- `config/facts.yaml` (`mac.host`);
- `specs/resourced.md`, `specs/facts.md` if it lists keys.

Behaviour:
- resourced loads `config/nodes.yaml` from the deploy tree at start
  (env `RESOURCED_NODES`, default
  `/home/agent/deploy/ai-agent-build/config/nodes.yaml`; a missing
  file means no nodes). Add it to the spec's `restart_on:`.
- **New subcommand** `resourced node-token <id>`: writes 32 random bytes
  (hex) to that node's `node_token_file` (dir 0700, file 0600, atomic
  write). If the file exists it refuses unless `--rotate`.
- **Second listener** on `RESOURCED_LAN_ADDR` (default empty = off; the
  unit sets `111.1.2.27:9105`):
  - routes `POST /node/heartbeat`, `POST /node/leave`,
    `POST /node/join`, `GET /healthz?node=<id>`;
  - all of them check the Bearer token against the node's token file
    with `subtle.ConstantTimeCompare`;
  - unknown node or bad token → 401;
  - any other path → 404.
- **Node state machine** in `cmd/resourced/nodes.go`
  (`type nodeState string`: up, draining, away):
  - heartbeat → record its fields on `Device` (new fields `NodeState`,
    `Arch`, `OS`, `MemTotalMB`, `WiredLimitMB`, `SlotsTotal`, `Power`,
    `BatteryPct`, `LastHeartbeat`, `EngineURL`);
  - the box's own `/health` probe of `engine.url` every 10 s, 3 s
    timeout;
  - transitions as in Design §3 (30 s silence or 3 probe failures →
    away; leave or battery rule → draining; join + heartbeat + good
    probe → up);
  - the heartbeat answer is `{"state":…, "drain":bool}`.
- On each transition, publish `node.<state>` on the `events` exchange
  (the same publisher resourced already uses, if any; otherwise log
  only and leave a TODO for mac-6).
- `/state` devices show the new fields.
- `ExpireRemotes` keeps working for EVB-37 devices that have no node
  entry.

Tests:
- a bad token gets 401, and a non-node path on the LAN listener gets
  404;
- heartbeat → up, needing the probe to pass;
- 30 s silence (fake clock) → away;
- leave → draining;
- battery with `serve_on_battery: false` → draining;
- 3 failed probes → away;
- token-file permissions are 0600.

Check: `go test ./internal/nodes/ ./internal/resources/ ./cmd/resourced/ ./specs/`.
Deploy happens after merge: `scripts/install_resourced.sh` (or the
spec's deploy step), then `curl -s http://111.1.2.27:9105/healthz`
returns 401 without a token.

### mac-4 — per-node brain-slot pools (driver: local)

Needs lw-4 (PR #451) merged first. Read its `internal/resources/slots.go`
and `Ledger.SetBrainSlots`.

Files: `internal/resources/slots.go`, `internal/resources/resources.go`,
`cmd/resourced/main.go`, tests, `specs/resourced.md`.

- `SetBrainSlots(ids)` → `SetBrainSlots(device string, ids []int)`.
  The box calls it with `gpu` (the existing behaviour). The node state
  machine calls `SetBrainSlots("remote:mac-m1", 0..SlotsTotal-1)` on
  `up` and with nil on `away`.
- `FreeBrainSlots()` returns per-device counts. `/state` gets
  `brain_slots: {device: {total, free}}`.
- A `brain-slot` lease with no device picks the box first, then nodes
  in `config/nodes.yaml` order. With `device` set, it takes only that
  device.
  - `remote:` devices are no longer refused for `brain-slot`. They are
    still refused for vram/ram leases, which stay read-only accounting.
  - The lease JSON adds `device`, `slot`, `engine_url`,
    `engine_key_file`, `model` and `ctx_per_slot` (box values for
    `gpu`: `http://127.0.0.1:11434`,
    `/var/lib/jarvis/engine/strata-api-key`, `brain.model`, the box
    context).
- **Owner gate:** a request whose owner is not in the node's
  `allow_owners` gets 403 for that device and is skipped in the
  any-device pick.
- **draining:** no new leases on that device; existing ones stay.
- **away:** every lease on the device is revoked. It is marked
  `revoked: true, reason: "node <id> away"`, kept for 10 min so
  `GET /lease/<id>` answers 410, then dropped. A `lease.revoked` event
  carries the lease id and holder.

Tests:
- the box is full and the Mac is up → the lease lands on the Mac;
- the Mac is draining → refused there;
- away → leases revoked and 410;
- the owner gate;
- vram leases on `remote:` are still refused.

Check: `go test ./internal/resources/ ./cmd/resourced/`.

### mac-5 — `cmd/jarvis-node`, the darwin/arm64 heartbeat agent (driver: local)

Files: `cmd/jarvis-node/main.go`, `cmd/jarvis-node/probe_darwin.go`,
`cmd/jarvis-node/probe_other.go` (a fake for tests on the box),
`cmd/jarvis-node/main_test.go`, `specs/jarvis-node.md` (new).

- Flags and env: `-box http://111.1.2.27:9105`, `-node mac-m1`,
  `-token-file ~/.config/jarvis/node-token`,
  `-engine http://127.0.0.1:11434`,
  `-engine-key-file ~/.config/jarvis/brain-api-key`, `-interval 10s`.
- Every interval it builds the heartbeat:
  - `arch`/`os` from `runtime.GOARCH`/`runtime.GOOS`;
  - `mem_total_mb` from `sysctl -n hw.memsize`;
  - `wired_limit_mb` from `sysctl -n iogpu.wired_limit_mb` (0 means
    the default, so report `mem_total*3/4`);
  - power and battery % from `pmset -g batt` (parse "AC Power" /
    "Battery Power" and `NN%`);
  - engine `up`, `slots` and `ctx_per_slot` from `GET /health` and
    `GET /slots` (with the key) on the local engine.

  It posts the heartbeat and logs the answer's state.
- **caffeinate:** while the state is `up` and power is AC, it keeps one
  child `caffeinate -i -s` running. It kills that child (by its PID)
  on battery, on draining or away, and on exit.
- On `drain: true` it stops nothing itself. `mac-node leave` does the
  unload, and the box just stops leasing.
- Exit cleanly on SIGTERM (launchd `bootout`).
- Build: `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/jarvis-node`
  (cross-compiles on the box). `mac-node install` builds it natively
  on the Mac into `~/.local/bin` when Go is installed. Add that step
  to mac-1's script if mac-1 has merged; otherwise note it in the spec.

`specs/jarvis-node.md`:
- `kind: host-service`, `binaries: [cmd/jarvis-node]`.
- It runs on the Mac under launchd `com.jarvis.node`.
- `depends_on: resourced` (heartbeat).
- Verify live: `mac-node status` shows "node: up". On the box,
  `curl -s 172.17.0.1:9104/state | jq '.devices[] | select(.name=="remote:mac-m1")'`.

Tests:
- `pmset -g batt` parsing on fixed samples (AC 100%; Battery 57%;
  "charged");
- heartbeat JSON shape;
- the caffeinate child starts and stops with AC/up (fake exec).

Check: `go test ./cmd/jarvis-node/ ./specs/`;
`GOOS=darwin GOARCH=arm64 go build ./cmd/jarvis-node`.

### mac-6 — the local lane runs on any node's slot (driver: local)

Files:
- `cmd/jarvis-jobs/main.go` (`driverUp`, `nextRunnableLane`);
- `internal/agentjob/slotlease.go` (from lw-4);
- `internal/brainlease/`;
- `scripts/agent-run`, `scripts/agent-local`;
- tests;
- specs: `jarvis-jobs`, `agent-run`, `resourced`.

Behaviour:
- **`driverUp(local)`** is true when the box brain is up **or** any
  node in resourced's `/state` has `node_state: up` with free brain
  slots. A down box brain then no longer blocks local jobs while the
  Mac is up.
  - The game-hold and brain-hold for the **box** GPU apply only to
    `gpu` slots.
  - A job tagged `needs-brain` or `needs-box-brain` (benchmarks) still
    takes only box slots.
- **The lease result** (mac-4 fields) is written on the job state:
  `slot_device`, `slot`, `engine_url`, `engine_key_file`, `model`,
  `ctx_per_slot`.
- **agent-run** exports `ENGINE_URL`, `ENGINE_API_KEY_FILE`,
  `LOCAL_MODEL` and `LOCAL_CONTEXT_TOKENS` from those fields for that
  round.
- **`scripts/agent-local`** reads the key from `ENGINE_API_KEY_FILE`
  when it is set, else from the existing
  `/var/lib/jarvis/engine/strata-api-key`. It never echoes the key.
- **Lease watchdog in agent-run:** every 15 s during a round,
  `GET /lease/<id>`. On 410 or `revoked`:
  - kill the round's process group by the PID agent-run started;
  - `jarvis-jobs requeue <job> --reason "<lease reason>"`;
  - one Discord line: "requeued <job>: node mac-m1 away".
- **`jarvis-jobs list running`** shows `slot_device:slot` (e.g.
  `remote:mac-m1:3`).
- **The local lane's cap counts every node's slots.** Without this the
  Mac never gets an unpinned job. On lw-4, `localLaneFree`
  (`cmd/jarvis-jobs/main.go`) caps the lane at
  `store.LocalWorkers(pool.Total)`. `pool.Total` comes from
  `brainlease.Pool`, which reads only the single `brain-slot` device. So
  the cap is the box's 3 build slots, the box is granted first (mac-4),
  and the Mac only ever sees pinned jobs or jobs that run while the box
  brain is down. Change it as follows:
  - `brainlease.Pool` sums `Total` and `Leased` over every brain-slot
    pool resourced reports as usable: the box while its brain is up and
    no window is open, and each node in state `up` (mac-4's
    `brain_slots` map).
  - `SetLocalWorkers` and `LocalWorkers` then clamp to the cluster
    total. Above it, the existing clamp-on-read brings the count back
    down by itself when the Mac leaves.
  - lw-4's default `local_workers` is 1, so one round runs at a time and
    it lands on the box. mac-7 sets it to box slots + Mac slots.
- **lw-5's throughput guard samples box rounds only.** The guard
  (`internal/throughput.Decide`, `cmd/resourced/guard.go`) sets
  `local_workers` back to 1 when any parallel round runs below
  `RoundFloor` (50%) of the 1-worker baseline. That baseline is the box:
  one stream at about 245 tok/s. A Mac round decodes at about 50 tok/s
  alone and less at 8 slots, so the first parallel Mac round would trip
  the guard and stop all parallel work. The guard's round samples skip
  rounds whose lease device is not `gpu` (the box), because a slower
  node is not a thrashing engine. A per-node baseline can come later,
  with mac-8's numbers.

Tests:
- the box down and the Mac up → `next -lane local` hands out a job
  with the Mac fields;
- `needs-brain` waits for the box;
- the agent-local key-file override (fake files);
- watchdog: 410 → kill and requeue (fake resourced, fake process);
- the box pool full (3 leased), the Mac up with 8 free, `local_workers`
  = 11 → `localLaneFree` says free and the lease lands on the Mac. With
  the Mac `away`, the same setting reads back as 3;
- guard samples: two parallel rounds, one on `remote:mac-m1` at 20% of
  the baseline and one on `gpu` at 90% → `Decide` does not act.

Check: `go test ./...`; `bash -n scripts/agent-run scripts/agent-local`.
Deploy after merge: `agent-run-restart`, plus the jarvis-jobs install
script.

### mac-6b — the 4090 gates count only box-slot rounds (driver: local)

Several gates protect the **box's** 4090 (linux/amd64, CUDA) by asking
"is a driver-local round running?". They key on the job's driver, not on
its slot. Once local rounds run on the Mac (darwin/arm64, Metal), every
Mac round would be treated as a round on the 4090:
- a photo window cannot open while one runs;
- a voice call or a game cuts it for nothing;
- loopd idles for as long as it runs.

mac-6 records the slot device on the job state (`slot_device`). This
card makes each gate skip jobs whose `slot_device` is set and is not
`gpu`. An empty `slot_device` (older jobs, or a round with no pool)
still counts, the safe side.

Files and specs:
- **`cmd/resourced/stream.go`, `localRoundsRunning()`** (`:412`).
  - What it feeds:
    - the voice yield-ask, `openVoiceWindow` (`window.go:1257`, `:1281`);
    - the game cut, `acquireForGame` (`stream.go:452`), which writes
      `restart-signal`.
  - The change: it already runs `jarvis-jobs show <id>` per running job
    to read `driver:`. Also read `slot_device:`, and skip the job when
    that is set and not `gpu`.
  - Spec: `specs/resourced.md`.
- **`scripts/jarvis-swap`, the round guard in `out`** (around `:486`).
  - Any running driver-local job makes `out` refuse, even with `--force`,
    so a Mac round would block every photo, voice and game window.
  - The change: apply the same `slot_device` skip there. Read it from
    `jarvis-jobs show <id>`, like the driver.
  - Spec: `specs/resourced.md` (it lists `scripts/jarvis-swap`).
- **`internal/agentjob/localrunning.go`, `Store.LocalRunning()`** (ELR-118).
  - It makes loopd claim nothing while a live local job runs, because
    slot 0 is shared with agent-run. A Mac round does not use slot 0.
  - The change: skip jobs whose `SlotDevice` is set and not `gpu`.
  - Specs: `specs/loopd.md` (failure mode line), `specs/jarvis-jobs.md`.

Tests:
- `localRoundsRunning` with a fake `jarvis-jobs` on `PATH`: two running
  local jobs, one `slot_device: remote:mac-m1` and one `gpu` → only the
  `gpu` id. An empty `slot_device` counts.
- `Store.LocalRunning`: only a live Mac-slot round → false; plus a live
  box round → true.
- `scripts/jarvis-swap`: extend its existing round-guard test or dry
  path, if there is one. If not, `bash -n` plus a fake `jarvis-jobs` that
  prints one running Mac-slot job, and `out --force --dry-run` passes the
  guard.

Check: `go test ./cmd/resourced/ ./internal/agentjob/`;
`bash -n scripts/jarvis-swap`.
Deploy after merge:
- `scripts/install_resourced.sh` and `scripts/install_agent_run.sh`
  (jarvis-swap);
- the jarvis-jobs install script;
- `docker compose build loopd && docker compose up -d loopd`.

Then confirm each running thing is the new build.

### mac-7 — live: first queue jobs on the Mac brain (driver: sonnet — it starts, stops and drains the Mac brain and runs local rounds on it)

After mac-2, mac-5, mac-6 and mac-6b are deployed (resourced,
jarvis-jobs and agent-run installed from main, plus loopd rebuilt;
`mac-node install` done with the binaries from main):
1. On the Mac: `mac-node join`.
2. Check `jarvis-stack-status` / resourced `/state` shows
   `remote:mac-m1` up with 8 free slots.
3. Queue 3 throwaway doc-only local jobs with `jarvis-jobs add` and
   device `remote:mac-m1`, so they do not go to the box.
4. Confirm they run with `ENGINE_URL` = the Mac, finish, and open
   their PRs. Record wall time, tokens, and first-turn prefill time.
5. **Leave test:** start one more job, run `mac-node leave`; the round
   finishes and nothing new starts on the Mac.
6. **Lid test:** start one more job and have Nathan close the lid.
   Within about 45 s the lease is revoked, the round is killed and
   requeued with "node mac-m1 away", and it later runs on the box.
6a. **Overflow, unpinned (mac-6):**
    - Set `jarvis-jobs workers --lane local <box build slots + Mac
      slots>`; `jarvis-jobs workers` must read it back unclamped.
    - Queue box-slots + 1 unpinned throwaway jobs. The extra one runs
      on `remote:mac-m1` with no tag.
    - After 5 minutes, the lw-5 guard has not set `local_workers` back
      to 1. Check `resourced.log` for "dropped to 1 local worker".
6b. **4090 gates (mac-6b):** with a Mac round running and no box
    round, queue one tiny `photo` job. The window controller opens the
    window: `jarvis-swap status` shows it, and `resourced.log` has no
    round-guard refusal. The Mac round keeps running through it, and
    the brain comes back after the photo.
7. Skip the test jobs.
8. Record the results in `docs/mac-node.md` and the spec Verify-live
   sections.
9. Tell Nathan on Discord that milestone 1 is live.

Check: every step above was seen, not assumed. Write `NOT VERIFIED
LIVE` on any step that could not run.

### mac-8 — bench 8 slots: per-slot context, KV type, 1×P8 vs 2×P4 (driver: sonnet — it benchmarks and restarts the Mac brain)

On the Mac (arm64, macOS), with no other work on its slots
(`mac-node leave` first; `join` at the end):

- **Layout A** (one llama-server, `-np 8`):
  - per-slot context 64K / 128K / 256K;
  - KV `q8_0` / `q4_0` / `f16`;
  - load: 8 concurrent streams of a 70K-token prompt plus 1K output,
    cold and then warm.
- **Layout B** (two llama-servers on 11434/11436, `-np 4` each, 64K):
  - only if A at 128K leaves more than 10 GB under the cap;
  - raise `iogpu.wired_limit_mb` to 55296 for the run and reset it to 0
    after.
- **Record per run:**
  - aggregate and per-stream tok/s;
  - time to first token (cold, warm);
  - wired GB;
  - memory pressure (`memory_pressure -Q`);
  - swap used;
  - fan or thermal throttling (`pmset -g therm`).
- **Pick:**
  - layout, `SLOTS`, `CTX_PER_SLOT`, `KV_TYPE`;
  - the fallback slot count;
  - whether `com.jarvis.wired-limit` is needed (and its value).

  Write them to `mac/mac-node.env.example`, `config/nodes.yaml`
  (`slots`, `ctx_per_slot`), `docs/engine-choice.md` (Mac section) and
  `specs/mac-brain.md`.
- If B wins, add `engine2` to the node entry and a card to make
  mac-4's pool span two endpoints. Do not build that here.

Check: numbers in the docs; `mac-node status` shows the chosen layout;
the node is back `up`.

### mac-9 — Nodes in `jarvis-stack-status` and the dashboard (driver: local)

> **uix-9 (2026-12-15):** the resources page exists — `/resources` renders `remote:<host>` devices as machine cards (unified memory bucket, self-reported measured tick, wired-limit tick, slot counts, greyed "away since" when the node is quiet > 3 min), so nodes should be rendered there, not as the queue-page fallback card described below.

Files:
- `scripts/jarvis-stack-status` (Python): a new collector
  `nodes_state()` next to `known_engine_states`. It reads resourced
  `/state` via the existing `http_json`, returns the `remote:*` devices
  that have `node_state`, and adds them to `build_report`.
  - `print_human` gets a "Nodes" block. One line per node: id, arch/os
    (e.g. `arm64/darwin`), state, memory `wired_limit/mem_total`,
    slots `used/total`, power, heartbeat age.
  - `--json` gets `nodes: [...]`.
  - A node that is `away` is **not** an exit-1 failure (the laptop
    leaving is normal). A node `up` with its engine probe failing is.
- `internal/dashboard`: `GET /api/resources/nodes` (a pass-through of
  resourced `/state` devices + `brain_slots` + leases grouped by
  device). Show it on the resources page from dash-plan-1 if that page
  exists. Otherwise add a "Nodes" card to the queue page header: per
  machine, slots with the holder (user, job id, model), so Nathan sees
  who uses the Mac.
- Specs:
  - `specs/dashboard.md`;
  - the spec that claims `scripts/jarvis-stack-status`. None claims it
    today (`grep -l jarvis-stack-status specs/*.md` lists only
    mentions), so add it to `specs/jarvis-stack.md` `docs`/Interfaces.
- Tests:
  - a Python unit test or a `--json` fixture run with a fake `/state`
    (one up node, one away node);
  - a dashboard handler test.

Check: `python3 -m py_compile scripts/jarvis-stack-status`;
`go test ./internal/dashboard/`. After deploy:
`jarvis-stack-status | grep -A3 Nodes`, and fetch
`http://111.1.2.27:8080/api/resources/nodes`.

### mac-10 — multi-arch images and darwin/arm64 binaries (driver: local)

Files:
- `docker/review/Dockerfile`;
- `docker/jarvis-go/Dockerfile`, `docker/loopd/Dockerfile`;
- `docker/livekit-agent/Dockerfile`, `docker/jarvis-audio-worker/Dockerfile`;
- `docker-bake.hcl` (new);
- `scripts/mac-node` (the `build` subcommand);
- `scripts/build_multiarch_test.go` (new) or a Makefile target;
- `docs/mac-node.md`.

Changes:
- **`docker/review/Dockerfile:30-31`:** add `ARG TARGETARCH`, download
  `gh_<ver>_linux_${TARGETARCH}.tar.gz` (gh publishes `amd64` and
  `arm64`).
- **Go Dockerfiles:** `ARG TARGETOS TARGETARCH`, and
  `GOOS=$TARGETOS GOARCH=$TARGETARCH CGO_ENABLED=0 go build`.
  Builder stage `FROM --platform=$BUILDPLATFORM golang:1.26`, so it
  cross-compiles instead of emulating.
- **`docker-bake.hcl`:**
  - group `multiarch` (jarvis-go, loopd, livekit-agent, review,
    audio-worker), `platforms = ["linux/amd64","linux/arm64"]`;
  - group `box` (engine, engine-igpu, vlm-worker, moshi, voicechat,
    art, nvidia-exporter), `platforms = ["linux/amd64"]`, with a
    comment: CUDA/x86, box only.
- **`mac-node build`** (runs on the Mac):
  - `docker buildx bake --load multiarch` builds native `linux/arm64`
    images there;
  - `go build -o ~/.local/bin/ ./cmd/jarvis-node ./cmd/jarvis-mq`
    builds darwin/arm64 host binaries.
- **Test** (on the box, no QEMU needed):
  - `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./...`;
  - `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/jarvis-node ./cmd/jarvis-mq`;
  - `docker buildx bake --print multiarch` parses and lists both
    platforms;
  - a grep test that no Dockerfile in group `multiarch` hardcodes
    `amd64` or `x86_64`.

Check: the three commands above, plus `go test ./scripts/`. The
compose services are unchanged, so there is no redeploy on the box.

### mac-11 — comms: RabbitMQ on the LAN, mailbox grant, Redis behind an AUTH proxy (driver: local)

Files:
- `docker-compose.yml`;
- `rabbitmq/remote-user.sh`;
- `cmd/redis-lan/` (new);
- `redis/acl-gen.sh` (new);
- `specs/rabbitmq.md`, `specs/redis.md`, `specs/redis-lan.md` (new),
  `specs/capworker-remote.md`;
- `docs/remote-capworker.md`.

- **RabbitMQ:**
  - add the port `111.1.2.27:5672:5672` next to the existing
    `127.0.0.1:5672`;
  - first check the main broker user's password is at least 24 random
    chars (length only, never print it). If not, stop and ask Nathan.
- **`remote-user.sh <node> [--mailbox <name>]... <caps…>`:**
  - each `--mailbox` adds `^agent\.<name>\.inbox$` to the user's
    configure, write and read regexes;
  - a test runs the script with `RABBITMQCTL=echo` and checks the
    regexes.
- **`cmd/redis-lan`:**
  - a TCP proxy listening on `REDIS_LAN_ADDR` (`111.1.2.27:6380`) that
    forwards to `redis:6379`;
  - it reads the first RESP command. Only `AUTH <user> <pass>` or
    `HELLO 3 AUTH <user> <pass>` with `user != "default"` passes; it is
    forwarded and the reply relayed. Anything else gets
    `-NOAUTH proxy requires AUTH with a named user` and is closed;
  - after that it pipes bytes both ways;
  - limits: 64 conns, 10 s auth timeout.

  Redis does the real password check.
- **`redis/acl-gen.sh <node>`** (run on the box by hand, writes to
  `/var/lib/jarvis/redis/users.acl`, not the repo):
  - a user `node-<node>` with a random password, saved to
    `/var/lib/jarvis/nodes/<node>/redis-password` (0600);
  - keys `~node:<node>:* ~jarvis:stream:*`, commands
    `+@read +@write +@stream -@dangerous`;
  - `default` stays `on nopass ~* +@all`, so the box containers are
    unchanged.

  Compose mounts the ACL file and adds `--aclfile`. If the file is
  missing, Redis starts as today.
- **compose service `redis-lan`:**
  - built from `docker/jarvis-go`, `restart: unless-stopped`;
  - `depends_on: redis`.

  Its spec has a Verify-live block:
  - `redis-cli -h 111.1.2.27 -p 6380 PING` gets NOAUTH;
  - with `--user node-mac-m1 --pass …` (read from the file) it gets
    PONG.
- In `docs/remote-capworker.md`, fix the "LAN 5672 and resourced
  `<BOX-HOST>:9104`" assumption: resourced on the LAN is 9105 with a
  node token (mac-3).

Tests:
- redis-lan: a fake upstream; auth passes or fails; the default user
  is rejected;
- remote-user.sh regexes.

Check: `go test ./cmd/redis-lan/ ./rabbitmq/... ./specs/`;
`docker compose config -q`. Deploy after merge:

    docker compose build redis-lan && docker compose up -d rabbitmq redis redis-lan

Then from the box: `nc -z 111.1.2.27 5672` and the two redis-cli
checks.

### mac-12 — bots on the Mac with slot leases (driver: local)

Files:
- `mac/compose.yml` (new);
- `mac/.env.example` (names only);
- `internal/brainlease/` (a `Device` option and `Hold(ctx, fn)`
  helper);
- the Go bots it starts (capworker-remote first);
- `docs/mac-node.md`;
- `specs/capworker-remote.md`, `specs/mac-brain.md`.

- **`mac/compose.yml`:**
  - `platform: linux/arm64` on every service; images from mac-10's
    bake group, built locally;
  - `extra_hosts: ["host.docker.internal:host-gateway"]`;
  - env: `JARVIS_BRAIN_URL=http://host.docker.internal:11434`,
    `BRAIN_API_KEY_FILE=/run/secrets/brain-api-key` (a compose secret
    from `~/.config/jarvis/brain-api-key`),
    `AMQP_URL=amqp://remote-mac-m1:…@111.1.2.27:5672/` and
    `REDIS_URL=redis://node-mac-m1:…@111.1.2.27:6380` (from
    `mac/.env`, gitignored);
  - `RESOURCED_URL` is **not** given. Bots ask for slot leases through
    the Mac's `jarvis-node`, which gets a local
    `POST /lease` / `DELETE /lease/<id>` proxy on `127.0.0.1:9106` that
    forwards to the box `:9105/node/lease` with the node token.

    Add that route to mac-3's LAN listener in this card. It is
    restricted to device `remote:<node>` and brain-slot leases, with
    owner from the request but checked against `allow_owners`.
- **First bot:** `capworker-remote` serving an `llm.mac` capability on
  `cap.llm.mac` that runs a prompt on the Mac brain. It holds a slot
  lease per request.
- **brainlease:** `Hold(ctx, fn)` = Acquire → fn → Release, with
  release on panic or ctx cancel.
- Each further bot is a compose service with `JARVIS_OWNER` set. The
  first 4–5 are listed in `docs/mac-node.md` once Nathan names them
  (Hermes is his and stays outside compose; document how it takes a
  lease via `127.0.0.1:9106`).

Check:
- `docker compose -f mac/compose.yml config -q` (on the box);
- `go test ./internal/brainlease/ ./cmd/capworker-remote/ ./cmd/jarvis-node/ ./cmd/resourced/`.

### mac-13 — live: bots and queue jobs on 8 slots, leave mid-run (driver: sonnet — it loads the Mac brain to all 8 slots and drains it)

On the Mac, after mac-8 and mac-12 are deployed:
1. `docker compose -f mac/compose.yml up -d`.
2. Send 5 `jarvis-mq call llm.mac` requests from the box while 3 local
   queue jobs run on `remote:mac-m1`.
3. Confirm `/state` shows 8 leases with the right holders and owners,
   the dashboard Nodes card matches, and no lease goes over 8.
4. Record per-request latency and aggregate tok/s.
5. Then `mac-node leave` mid-run:
   - cap requests already taken finish or go back to their queue (no
     ack);
   - queue rounds finish or are requeued;
   - a mailbox message sent to a Mac bot while it is away is delivered
     after `join`.
6. Record everything in `docs/mac-node.md`. Write `NOT VERIFIED LIVE`
   for any step that could not run.

### mac-14 — research and bench MLX speech models on the Mac (driver: sonnet — it loads speech models into the memory the Mac brain uses and benchmarks them beside it)

Goal: find a voice model that runs well on the M1 Max next to the
brain, and settle which model Nathan remembers.

- **Write down first:** the model that ran badly on an M1 is almost
  certainly **Moshi MLX**. Its FAQ says M1 is not supported. Reports
  include very slow output at q4 (M1 16 GB) and talk stopping after
  about 5 minutes (M1 Max 64 GB, kyutai-labs/moshi#51). Ask Nathan on
  Discord whether that matches what he remembers.
- **Candidates:** run each with `mlx` / `mlx-audio` in a venv under
  `~/.local/share/jarvis/voice-bench`:
  - STT: Kyutai `stt-1b-en_fr` and `stt-2.6b-en` (MLX, streaming),
    `parakeet-mlx` (TDT v3), `mlx-whisper` large-v3-turbo;
  - TTS: Kyutai TTS (MLX, `--quantize 8`/`4`), Kokoro (mlx-audio),
    CSM-1B (MLX 8-bit);
  - speech-to-speech: Moshi MLX q8 and q4 (re-test, 10-minute session),
    Qwen2.5-Omni via `mlx-lm-omni`.
- **Measure** with the brain idle and with the brain serving 8 slots:
  - real-time factor (processing time ÷ audio length) on the same three
    clips (5 s, 30 s, 2 min);
  - first-output latency;
  - peak memory;
  - the brain's tok/s drop while the voice model runs.

  For STT, use the `mac-whisper-speedtest` harness and divide by the
  clip length.
- **Output:** `docs/mac-voice-bench.md`, one table, with go / no-go per
  model for "live voice on the Mac" (RTF < 0.5 and first output
  < 500 ms while the brain serves). Wiring a winner in as a `cap.*`
  capability is a follow-up plan, not this card.

Check: the doc exists with numbers for every candidate, or the reason a
candidate could not run.

## Watch-outs for the local implementer

- **amd64 vs arm64.** The box is amd64 Linux (CUDA). The Mac is arm64
  macOS (Metal). Mac containers are `linux/arm64` with **no GPU**. Mac
  host binaries are `darwin/arm64`.
- **The Mac never runs the brain in Docker.** It runs natively, as a
  LaunchAgent.
- **`scripts/mac-node` must run on bash 3.2.**
- **Keys and tokens are files** with 0600 permissions, named by path
  in `config/nodes.yaml` and the specs. Never put a value in the repo,
  a log line, a PR or a note.
- **Kill by PID** (the round's own process group), never by pattern.
- **The box brain is never stopped or restarted by these cards.**
- **lw-4 (PR #451) must be merged before mac-4.** Build on its types;
  do not fork them.
