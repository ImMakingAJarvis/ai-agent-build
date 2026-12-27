# Jarvis services — what runs on this box and how

Every service the agent has built on this machine (RTX 4090, Ubuntu 26.04),
what it does, and how to run it. Since 2026-10-27 the stack runs as a single
Docker Compose project (`docker-compose.yml` in the repo root, project name
`ai-agent-build`); the old per-service systemd units are **disabled but kept**
for rollback.

## The stack at a glance

| Service | What it does | Port (host) | Container | State |
|---|---|---|---|---|
| `engine` | The brain: llama.cpp `llama-server` serving the qwen3.8 "jarvis-brain" GGUF, 128k ctx, quantized KV cache, 2 parallel slots | 11434 (127.0.0.1) | `jarvis-engine` (nvidia runtime) | model + templates: `/opt/jarvis-engine`; slots: `/var/lib/jarvis/slots` |
| `engine-igpu` | The always-on helper model: Vulkan llama.cpp on the Ryzen iGPU (Qwen3.5-4B UD-Q4_K_XL, thinking off, 64k ctx; Qwen2.5-3B kept as a spare) — chat/voice worker-busy fallback, `igpu` driver rounds, `jarvis-helper` CLI target. Stays up through photo swap windows (only the brain container stops); the iGPU is the container's only Vulkan device (no NVIDIA ICD) | 11435 (127.0.0.1) | `jarvis-engine-igpu` | binary + model bind-mounted from `/opt/jarvis-igpu` (ro); `/dev/dri` for the iGPU; deploy: `scripts/install_helper.sh` |
| `art` | Photo generation: Z-Image-Turbo 6B (diffusers, sequential CPU offload) plus FLUX.2 [klein] 4B as the lazy-loaded reference model (a photo attached to a `!photo` / gallery upload keeps its subject); `jarvis-art generate "..."`; Discord `!photo <prompt>` sends the result back as an attachment; photo gallery site at `http://111.1.2.27:8120` with a send form (prompt + size + reference upload + Assist) | 8120 (all interfaces — the gallery is meant to be opened from the LAN) | `jarvis-art` (nvidia runtime) | code: `/opt/jarvis-art` (pinned deploy point); models: `/var/lib/jarvis/art/model`, `/var/lib/jarvis/art/models/flux2-klein-4b`; images: `/var/lib/jarvis/art/out`; refs: `/var/lib/jarvis/art/refs` |
| `bench` | T2I model benchmark (picking the next art model): candidate models × fixed prompt set, blind swipe voting, per-model metrics; skeleton only for now (no generation yet), API at `/health` + `/api/status` | 8121 (127.0.0.1) | `jarvis-bench` (nvidia runtime, reuses the `jarvis/art:local` image) | code: `/opt/jarvis-bench` (pinned deploy point, `scripts/install_bench.sh`); db: `~/.local/share/jarvis/bench/bench.db`; images/weights: `/var/lib/jarvis/bench/{imgs,models}`; kill switch: `touch /var/lib/jarvis/bench.disabled` (idles, API 503, self re-enables on rm) |
| `chat` | Discord bot: replies to owner DMs using the local brain; bridges voice wake events to jobs. While the worker is deep in a job (a job state is `running`), classify/chat LLM calls route to the small iGPU helper model (`FALLBACK_ENGINE_URL`) so replies don't queue behind the brain | — (Discord WS) | `jarvis-chat` | `.config/jarvis` (driver, prompts, `discord.env`), `.local/share/jarvis` (agentjob store — the worker-busy signal) |
| `dashboard` | Web dashboard: agent jobs, work queue, system state, PWA | 8080 | `jarvis-dashboard` | job store via `.local/share/jarvis` |
| `ha` | Publishes Jarvis headline sensors to the Home Assistant box via MQTT (auto-discovery) | — (MQTT out) | `jarvis-ha` | job store + `.config/jarvis/ha.env` |
| `voice` | Voice pipeline: wake word → STT (faster-whisper small) → brain (GLaDOS persona) → TTS (edge-tts); the `jarvis_voice` HA integration POSTs here. While the worker is deep in a job (a job state is `running`), conversation LLM calls route to the small iGPU helper model (`FALLBACK_OLLAMA_URL`, the `engine-igpu` container on the compose network) so voice stays responsive; falls back to the brain if that engine is down. The model picker can force either model | 8100 (LAN, plain HTTP), 8443 (LAN, HTTPS — browser mic UI) | `jarvis-voice` | code: `/opt/jarvis-voice` (pinned deploy point); whisper model: `~/.cache/huggingface`; TLS cert: `~/.config/jarvis/tls`; job store (read-only — the worker-busy signal) |
| `livekit` | LiveKit SFU for the LiveKit voice plan (card livekit-3): the room server (`jarvis`) the Python voice agent and the browser (via the TLS proxy, `livekit-proxy`) connect to; keys via `LIVEKIT_KEYS` in `~/.config/jarvis/local.env`, never in the repo | 7880 (LAN, signaling — `GET /` → OK), 7881 (LAN, RTC TCP), 50000-50100/udp (LAN, media) | `jarvis-livekit` (`livekit/livekit-server:v1.14.0`) | config: `config/livekit/livekit.yaml` (ro); nothing persistent |
| `livekit-agent` | LiveKit voice agent (card livekit-4): thin `livekit-agents` 1.6.10 worker — joins the room (browser page: `jarvis`), silero VAD + multilingual turn detection, STT/TTS via voice's `/v1/audio/*`, LLM via the brain (`http://jarvis-engine:8080/v1`, strata Bearer key), tools forwarded to voice's `/tools/{schedule_job,search_jobs}`; persona prompt read from `scripts/voice_prompts/` at startup | — (outbound WS/HTTP client only) | `jarvis-livekit-agent` (`jarvis/livekit-agent:local`) | code baked in image (`scripts/livekit_agent.py`); turn-detector weights in image (`HF_HOME`); keys via `~/.config/jarvis/local.env`; nothing persistent |
| `livekit-proxy` | TLS terminator for the LiveKit voice plan (card livekit-5): Caddy on :7443 serves the browser's `wss://` LiveKit websocket with the self-signed voice cert and reverse-proxies to `livekit:7880`; media (UDP) does not pass through | 7443 (LAN, HTTPS/WSS) | `jarvis-livekit-proxy` (`caddy:2`) | config: `config/livekit/Caddyfile` (ro); certs: `~/.config/jarvis/tls` (ro at `/certs`); nothing persistent |
| `kokoro-tts` | Kokoro neural TTS for Home Assistant (Wyoming protocol), CPU only — no GPU reserved, no VRAM used | 10210 (LAN) | `jarvis-kokoro-tts` (`nordwestt/kokoro-wyoming:1.1.0`) | model and voices in the image; nothing persistent |
| `memory` | Vector search over work logs/jobs (SQLite + all-MiniLM-L6-v2 ONNX); the agent searches it before grepping | 8101 (127.0.0.1) | `jarvis-memory` | `~/.local/share/jarvis/memory` (db + model) |
| `memory-reindex` | Re-scans all sources every 15 min (was `jarvis-memory-reindex.timer`) | — | `jarvis-memory-reindex` | same as `memory` |
| `rabbitmq` | Message broker: AMQP + MQTT (port 1883, LAN-facing for HA) + Prometheus metrics | 5672, 15672, 15692 (127.0.0.1), 1883 (LAN) | `jarvis-rabbitmq` (predates this PR) | named volume `ai-agent-build_rabbitmq_data`; config: `rabbitmq/` |
| `redis` | Live job streams: the runner XADDs the agent's stream-json output per job (`jarvis:job:<id>`, 5k entries, 1 h TTL after the job ends, 6 h safety TTL while running); the dashboard tails it for the live job view. Also the NoBrakes flag store (`nobrakes:auto_mode`, `nobrakes:nightly_flag` — see `docs/nobrakes/redis.md`) | 6379 (127.0.0.1) | `jarvis-redis` | named volume `redis_data` (AOF) |
| `worker` | Consumes the raw RabbitMQ job queue (voice/coding/background) | — (metrics 9101 when on) | `jarvis-worker` | agentjob store; started by `docker compose up -d` / `jarvis-stack` |
| `wake-queue` *(optional)* | Bridges wake-word events into the job pipeline | — | `jarvis-wake-queue` | **not running today** — start with `--profile optional` |
| `prometheus` | Scrapes everything below, 180 d retention (long enough for per-month token buckets; the all-time total is carried by the ledger, not retention) | 9090 | `jarvis-prometheus` | named volume `prometheus_data`; config: `docker/monitoring/prometheus/` |
| `grafana` | Dashboards (provisioned from `docker/monitoring/grafana/provisioning/`) | 3000 | `jarvis-grafana` | named volume `grafana_data` |
| `node-exporter` | Host CPU/RAM/disk metrics (host rootfs bind-mounted RO) | 9100 | `jarvis-node-exporter` | — |
| `nvidia-exporter` | GPU metrics (nvidia-smi wrapper, nvidia runtime) | 3001 | `jarvis-nvidia-exporter` | — |
| `jellyfin` | Reel media server (Jellyfin 12.4, 4090 NVENC transcoding); demo library now, NAS share at `/mnt/jarvis` later. docs/reel/jellyfin-baseline.md | 8096 (LAN) | `jarvis-jellyfin` | config: `/var/lib/jarvis/jellyfin/config`; media ro: `/var/lib/jarvis/jellyfin/demo`; admin creds in `~/.config/jarvis/jellyfin.env` (never committed) |
| `web-terminal` | A terminal for a browser, made for a phone: `/terminal` on the dashboard. Every shell is an SSH login to the box with the password typed on the page | 7444 (LAN, HTTPS) | `jarvis-web-terminal` | TLS cert: `~/.config/jarvis/tls` (ro); nothing persistent |
| `token-ledger` | Polls the engines' `llamacpp:*` token counters (brain 11434, iGPU 11435), folds restarts into an all-time cumulative and re-exposes it as `jarvis_tokens_total` — feeds the Grafana "Tokens (historical)" row (all-time stat + per-day/week/month buckets) | 9102 (compose network) | `jarvis-token-ledger` | `~/.local/share/jarvis/token-ledger/state.json` |
| `resourced` | VRAM/RAM ledger + lease broker + swap-window controller (EVB-25/27): keeps the brain's standing GPU lease (measured live from nvidia-smi, never hardcoded) plus the workers' leases; POST /lease grants when it fits, queues (FIFO) when not, denies with a reason when never; every grant/release/deny emits a `lease.*` event on the events exchange; the window controller opens/closes brain swap windows via `jarvis-swap` per plan §3.6 (MAX_WINDOW / MAX_BRAIN_WAIT / MIN_WINDOW, defaults 2h / 20m / 2m) | 9104, bound to `172.17.0.1` (docker bridge gateway; the containers reach it via `host.docker.internal`) | — host systemd unit `resourced.service` (`systemd/resourced.service`, `scripts/install_resourced.sh`) since EVB-27: the window controller needs the host's docker, nvidia-smi and the agent job store | in-memory (re-measured on every startup); window state: `jarvis-swap status` |

The full map of every service and its connections — including the host
units (agent-run, plane-bridge, jarvis-watchdog, the engines) and the
external boxes (HA, Plane, Discord) — is in docs/system-frame.md.

Not containerized, on purpose:

- **`agent-run` / `agent-resume`** — the loop that runs the agent itself
  (Claude Code rounds from the job queue). It needs the host user account,
  sudo, the repo working tree and the CLI toolchain; it is also what manages
  the stack, so it stays a host systemd unit (runs as `agent`,
  `Restart=on-failure`, inhibited by `touch /var/lib/jarvis/agent-run.disabled`).
- **`jarvis-engine-igpu` (the unit)** — disabled legacy, kept as the
  rollback path for the `engine-igpu` compose container (the always-on
  helper model, now containerized — see the table above). Re-enabling the
  unit while the container runs would collide on port 11435.
- **`ollama`** — installed but disabled (the engine container superseded it, and both want port 11434). Left as a host option, not part of the stack.
- **CLIs** (`jarvis-jobs`, `jarvis-discord`, `enqueue`, `jarvis-reply`,
  `jarvis-migrate`, `agent-local`, `agent-run`) — not services; run on demand.
  `jarvis-jobs` store: `~/.local/share/jarvis/jobs`.

## Running the stack

```bash
cd /home/agent/ai-agent-build          # repo root (project name = ai-agent-build)
docker compose config                  # sanity check
docker compose build                   # build the jarvis/* images
docker compose up -d                   # everything that runs today
docker compose --profile optional up -d   # also wake-queue
docker compose ps
docker compose logs -f chat            # logs of one service
docker compose stop voice              # stop one (state survives)
```

Images: Go services are built from the repo at build time
(`docker/jarvis-go/Dockerfile`, `ARG BIN` selects the package); `voice` and
`memory` are Python runtimes whose code is bind-mounted from the pinned deploy
points `/opt/jarvis-voice` and `/opt/jarvis-memory` (each has a
`DEPLOYED_FROM` marker); `engine` is a minimal `ubuntu:26.04` runtime — the
host's pinned llama.cpp **b11815** binary (mounted from `/opt/jarvis-engine`,
installed by `scripts/install_engine.sh`) links glibc 2.43, which the
nvidia/cuda images (ubuntu24.04, glibc 2.39) cannot provide, so the CUDA 13.1
toolkit libs are bind-mounted from `/usr/local/cuda-13.1/lib64` instead and
the driver lib is injected by the nvidia runtime.

## Verifying the stack

```bash
docker compose ps                 # 47 services; 4 are profile-gated (3 "voice", 1 "optional")
KEY=$(tr -d '[:space:]' < /var/lib/jarvis/engine/strata-api-key)
curl -s -H "Authorization: Bearer $KEY" 127.0.0.1:11434/v1/models | head -c 100   # engine: /v1/* needs the key
curl -s 127.0.0.1:11434/health | head -c 60                         # engine: keyless
curl -s 127.0.0.1:11435/health | head -c 60                        # igpu helper: {"status":"ok"}
curl -s 127.0.0.1:8120/health | head -c 200                        # art: model loaded + GPU
curl -s -o /dev/null -w '%{http_code}\n' 127.0.0.1:8120/            # art gallery: 200
curl -s 127.0.0.1:8101/health                                       # memory: status + model + db
curl -s 127.0.0.1:8100/health                                       # voice: brain + whisper ready
curl -s -o /dev/null -w '%{http_code}\n' 127.0.0.1:8080/            # dashboard: 200
curl -s 127.0.0.1:9090/-/healthy                                    # prometheus
curl -s 127.0.0.1:3000/api/health                                   # grafana
curl -s -o /dev/null -w '%{http_code}\n' 127.0.0.1:9100/metrics     # node-exporter: 200
curl -s -o /dev/null -w '%{http_code}\n' 127.0.0.1:3001/metrics     # nvidia-exporter (GPU): 200
curl -s -o /dev/null -w '%{http_code}\n' 127.0.0.1:15672/           # rabbitmq mgmt: 200
```

## Runs on boot, keeps retrying

Three layers:

1. `docker.service` is enabled; every **running** container has a restart
   policy, so after boot or a crash dockerd restarts them with backoff.
   A crashed service therefore comes back on its own.
2. `jarvis-stack.service` (repo: `systemd/jarvis-stack.service`, install with
   `scripts/install_stack.sh`) runs `docker compose up -d` at boot as a
   oneshot with `RemainAfterExit=yes` — belt and braces, and it re-creates
   containers that were deliberately `docker stop`ped only if you re-run it.
3. The `engine` container is the one that matters most: same flags as the old
   unit, `shm_size: 16gb`, nvidia runtime. If the brain crashes, dockerd
   restarts it (model reload ≈ 30–60 s).

### Restart-policy matrix (verified live 2026-12-21)

Measured with `docker inspect` over every container, not read off the compose
file — the two differ (proposal `imp-20261214-d4408b` tracks the drift).

| Policy | Running | Stopped |
|---|---|---|
| `always` | 18 | 0 |
| `unless-stopped` | 28 | 3 |
| `no` | **0** | 7 |

**No running container is at `restart: no`** — nothing that is up today would
be left down by a reboot. The 7 stopped `no` containers are all deliberate:
`jarvis-engine-voice`, `jarvis-moshi` (compose `voice` profile, commented
"must not auto-start"), `jarvis-kafka-init` (one-shot), `evb37-demo` (demo),
and three anonymous `sha256:` containers. The 3 stopped `unless-stopped` ones
are `jarvis-kafka`, `jarvis-kafka-exporter`, `jarvis-kshadow` — the halted
Kafka migration and a retired shadow service; they stay stopped because
nothing was started, and `unless-stopped` means a later `docker start` will
not resurrect them at the next boot either.

Two things the matrix does **not** cover, both worth knowing before you rely
on a reboot:

- **Profile-gated services are not in `jarvis-stack`'s `up -d`.** Four compose
  services have no container and are not started by the boot unit:
  `engine-voice`/`moshi`/`voicechat` (profile `voice`) and `wake-queue`
  (profile `optional`). That is intended. But `plane-sync` also carries
  `profiles: ["loop"]` *while running* — so the boot unit skips it and it
  comes back **only** via dockerd's `unless-stopped`. If its container is ever
  removed, `docker compose up -d` will not bring it back; that needs
  `docker compose --profile loop up -d plane-sync`.
- **Three running containers are not in the compose file at all** —
  `jarvis-home-agent`, `jarvis-sched-audit`, `jarvis-whisper-test`. Each has a
  restart policy, so dockerd keeps it up across a reboot, but nothing
  *recreates* it: delete one and it is gone for good. For
  `jarvis-whisper-test` that is an understatement — it is Home Assistant's
  speech-to-text backend, so deleting it breaks the HA voice pipeline (see
  the verdict below). Tracked by proposal `imp-20261221-80ba65`.

### LAN exposure verdicts (audited 2026-12-21)

Three services publish on every interface (`0.0.0.0`) and carry a
dev/test flavour, so each was checked for a real consumer rather than
assumed to be a leftover. **All three exposures are intended** — no bind
was changed. A bare bind and a `111.1.2.27:` bind are equally reachable
from the LAN on this box (one LAN interface); the difference only matters
if a second interface appears.

| Service | Port | Verdict | Consumer / reason |
|---|---|---|---|
| `kokoro-tts` | 10210 | **intended — keep** | Home Assistant. HA's wyoming config entry `Kokoro` (state `loaded`, created 2026-12-16T04:41:58Z) exposes `tts.kokoro`, the engine the HA Voice satellite speaks with. HA runs on a different box (111.1.2.200), so it must reach this port over the LAN. `specs/kokoro-tts.md` already records the bind and the HA setup step. |
| `sim-racetrack` | 8200 | **intended — keep** | Nathan drives the RAC sim from a device on the LAN; the compose comment and `specs/sim-racetrack.md` both state this ("served on the LAN … so it can be driven from any device on the box"). Static nginx page, no auth, no data, no writes — nothing to tighten. |
| `jarvis-whisper-test` | 10300 | **intended exposure, but the container is unmanaged** | Home Assistant's STT. HA's wyoming entry `faster-whisper` (state `loaded`) was created **33 s after** the container (2026-12-16T05:05:50Z vs 05:06:23Z) — the same setup session — and its `stt.faster_whisper` entity's `last_changed` (2026-12-20T09:33:08Z) lands on the container's last transcription (2026-12-20T09:33:13Z, *"clean drum and bass in the kitchen"*). Earlier clips are HA Assist commands (*"Turn the lights on in the kitchen"*). It is **not** a stray test container: do not remove it. What is missing is the paperwork — no compose service, no spec, no launch script, and a bare bind where the house pattern for adopted ports is the LAN IP. Adoption is proposal `imp-20261221-80ba65`, whose open question ("client unidentified") this answers. |

Method, for re-checking rather than re-deriving: `docker inspect` for the
bindings and the absence of a compose project label; `curl`/`/dev/tcp`
against `111.1.2.27` for reachability; the HA REST API
(`/api/states`, `/api/config/config_entries/entry`) for the consumer side;
`docker logs -t` to correlate transcription timestamps with HA entity
state changes. Note that Wyoming is raw TCP, so an HTTP probe to 10210 or
10300 returns nothing even when the service is healthy — use a TCP
connect, as the System map's `health:` targets do.

### What a reboot does *not* protect: `/mnt/ssd1t`

`docker.service` has **no mount ordering for `/mnt/ssd1t`**. It does have one
for `/mnt/data2t`, but that is a hand-written drop-in
(`/etc/systemd/system/docker.service.d/data2t.conf`, added 2026-12-17) and
nothing equivalent exists for ssd1t — the disk that holds the model weights.

The blast radius, all of it model data:

| Consumer | Path |
|---|---|
| `jarvis-engine` (the brain) | `/mnt/ssd1t/strata-brain` → `/data` (~50 GB of weights) |
| `jarvis-art` | `/var/lib/jarvis/art/{model,models}` ← fstab binds from ssd1t |
| `jarvis-bench` | `/var/lib/jarvis/bench/models` ← fstab bind from ssd1t |
| `jarvis-image-describe-worker-gpu` | `/opt/jarvis-vlm/models` ← fstab bind from ssd1t |

`/mnt/ssd1t` is mounted `nofail`, so a slow or failed mount does not stop
boot — dockerd just starts anyway, bind-mounts the (empty or auto-created)
path, and the engine finds no model. On the 2026-12-11 boot ssd1t mounted at
`18:32:47` and dockerd started at `18:32:59`: **12 seconds of margin, and no
dependency enforcing it.** That margin is luck, not design. The fix is a
`RequiresMountsFor=/mnt/ssd1t` drop-in on `docker.service` (same shape as
`data2t.conf`); it is raised as a proposal, not applied here, because it is a
live systemd change.

## Post-reboot verification

Run this after any reboot, before trusting the box. It is ordered: each step
assumes the one above it.

```bash
# 1. The data disk is up BEFORE anything reads weights off it.
findmnt /mnt/ssd1t || sudo systemctl start mnt-ssd1t.mount
ls /mnt/ssd1t/strata-brain/            # must not be empty

# 2. Containers came back, and none is crash-looping.
docker ps -q | wc -l                    # 46 on 2026-12-21; a low number means something did not return
docker ps -a --format '{{.Names}}' | while read c; do
  n=$(docker inspect -f '{{.RestartCount}}' $c); [ "$n" -gt 5 ] && echo "$c $n"; done
# Two names are *expected* in that second list and are not a regression:
# jarvis-kafka (58, the halted migration, deliberately stopped) and
# jarvis-review-sweep (7). Anything else climbing is a real crash loop.

# 3. The four host services are enabled (they were) and active.
for u in agent-run jarvis-watchdog plane-bridge task-runner resourced jarvis-stack; do
  printf '%-18s %s/%s\n' $u "$(systemctl is-enabled $u)" "$(systemctl is-active $u)"; done

# 4. The boot unit actually ran (it is a oneshot with RemainAfterExit).
systemctl status jarvis-stack --no-pager | head -5

# 5. The brain: model reloaded, key file readable, /v1 authorised.
KEY=$(tr -d '[:space:]' < /var/lib/jarvis/engine/strata-api-key)
curl -s 127.0.0.1:11434/health | head -c 60
curl -s -H "Authorization: Bearer $KEY" 127.0.0.1:11434/v1/models | head -c 80
nvidia-smi --query-gpu=memory.used,memory.total --format=csv   # ~23.1/24.0 GiB used, ~1 GiB free

# 6. The window controller can open the photo window (it needs the broker).
jarvis-swap status
```

Notes on what is *supposed* to happen here:

- **The brain API key does not need re-issuing.** `/var/lib/jarvis/engine/
  strata-api-key` is a static 0600 file on the root filesystem, bind-mounted
  read-only into the engine and every consumer. Nothing regenerates it at
  start, so a restart re-reads the same key and no consumer goes stale.
- **A round that was running when the box went down resumes by itself.** A
  claimed job whose owner process is gone is ready again on the next
  `jarvis-jobs next` (docs/agent-jobs.md) — do not requeue it by hand.
- **`jarvis-stack` failing is not fatal.** Its own unit comment says boot
  still works through the containers' restart policies; a red
  `jarvis-stack` means *drift* (a service added or changed in the compose file
  that dockerd cannot recreate), not a dead stack.

## Rollback to the native units

The old units are still in `/etc/systemd/system/` (disabled), so for any
service:

```bash
docker compose stop chat
sudo systemctl enable --now jarvis-chat.service
```

…and the reverse to go back to Docker. The brain has no native fallback:
it is only ever the `jarvis-engine` container (`docker compose start engine`).

Never run the chat container and the host unit at the same time: both
daemons receive every owner DM on the gateway, so they double-reply and
every `!build`/`!fix` gets enqueued twice. `scripts/install_chat.sh`
enforces this on every deploy — it leaves `jarvis-chat.service`
disabled while the container runs and enables it only as a fallback when
the container is down (which is also how you repair a system where both
were left running: just re-run the script).

## Deploy points (pinned host copies, mounted into containers)

| Path | Contents | How it is updated |
|---|---|---|
| `/opt/jarvis-engine` | llama-server b11815 binary, brain GGUF, chat templates | `scripts/install_engine.sh`, `scripts/pull_models.sh` |
| `/opt/jarvis-voice` | voice service code + `auth-off.env` | deploy a branch there + `DEPLOYED_FROM` marker (see the drop-in history in `jarvis-voice.service.d/deploy.conf`) |
| `/opt/jarvis-art` | art service code (`art_service.py`) | `scripts/install_art.sh` (also downloads the model to `/var/lib/jarvis/art/model`); klein weights: `scripts/install_klein.sh` |
| `/opt/jarvis-memory` | memory service script | copy from the repo/branch; update `DEPLOYED_FROM` |
| `/opt/jarvis-bench` | t2i bench service code (`app.py`, `config.py`, `schema.sql`, `*.yaml`) | `scripts/install_bench.sh` (no model download; weights land in `/var/lib/jarvis/bench/models` in a later job) |

Env/secrets stay on the host under `/home/agent/.config/jarvis/`
(`agent.env`, `local.env`, `ha.env`, `discord.env`) and are bind-mounted —
nothing secret is baked into images or committed.

## Notes and gotchas

- **MQTT for HA** is the rabbitmq container's 1883 port (rabbitmq_mqtt
  plugin), user from `rabbitmq/rabbitmq.conf` — not a separate mosquitto.
- **Voice auth is OFF** (`/opt/jarvis-voice/auth-off.env`) because the
  hand-installed `jarvis_voice` HA integration (v0.2.0) doesn't send
  credentials yet; the compose file keeps `auth-off.env` after `local.env` so
  the same override applies. Re-enable by dropping the file from `env_file`.
- **node-exporter** runs with `--path.rootfs=/host` (host metrics from inside
  the container); the native unit's `--collector.systemd` is dropped because
  there is no systemd inside the container.
- **Engine image base** is `ubuntu:26.04` because the pinned llama-server
  binary links glibc ≥ 2.43 (see `docker/engine/Dockerfile`); if the binary
  is ever reinstalled against a different glibc, the base must change to
  match.
- **Grafana** uses the stock 11.4.0 config plus the provisioning dir copied
  from `/etc/grafana/provisioning` (the host `grafana.ini` was all defaults
  and `ldap.toml` is the distro sample, so neither is committed).
- Pre-2026-10-27 the same services ran as native systemd units; the units in
  `systemd/` and `scripts/jarvis-*.service` are the historical definitions and
  the rollback path.
- **Chat memory** — the `chat` container gets `MEMORY_URL=http://memory:8101`;
  before replying to a chat message it searches the memory service with the
  message and appends the top hits to the system prompt (1200-char budget,
  fails open if the service is down). Hermes additionally registers a
  `search_memory` action for explicit lookups. Code: `internal/memory`
  (Go client) and `internal/hermes/memory_action.go`.
