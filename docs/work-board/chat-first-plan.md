# Chat first, real async, and a UI that shows the truth — plan and cards

Written 2026-12-12 from a live audit of `homeai` and the code on `origin/main`
(33e1ebf). Audience: the box's agent (Qwen4 brain) and the `sonnet` driver.
Owner: Nathan.

How to use this file:

- Each card is one small change. Do the cards in order inside an epic; the
  epics can run in parallel unless a card says `Depends`.
- `[local]` cards are for the brain. `[sonnet]` cards need judgement or a
  design call and go to the sonnet driver. `[Nathan]` cards need sudo or an
  owner decision.
- Every card lists the files it may touch and a command that proves it is
  done. If the command does not pass, the card is not done. If a card is
  unclear, post a kanban/Plane comment with the question and move on; do
  not guess.
- Read the service spec (`specs/<id>.md`) before changing a service, and
  update it in the same PR (`go test ./specs/` checks).

---

## 1. What the audit found

### The box (fixed tonight, by hand)

- `/` was 100% full. Cause: model folders (~580 GB) on the root disk.
  Moved 378 GB of them to `/mnt/ssd1t/models/<name>` with fstab bind
  mounts back at the old paths; `/` is now 55%.
- The 4090 was invisible after the reboot: unattended-upgrades put on kernel
  7.0.0-48 on 2026-12-10 but not `linux-modules-nvidia-595-open-7.0.0-48-generic`
  (the disk was full). Installed by hand.
- RabbitMQ booted on the full disk with its tables unloaded (no vhost, no
  users), so `jarvis-ha` got MQTT EOF. A restart fixed it.
- **Still down: `jarvis-loopd`.** Its compose project dir is a released job
  worktree (`/var/lib/jarvis/trees/ai-agent-build/elr-cutover-opus-1796931330`),
  so its `config/runtime.yaml` bind mount points at nothing. Card A1.
- RabbitMQ's `/etc/rabbitmq` is bind-mounted from
  `/home/agent/worktrees/kafka-cutover/rabbitmq` — the same mistake waiting
  to happen. Card A3.

### Chat priority

- loopd's chat path is built right for a **two-slot** engine: slot 0 builds,
  slot 1 is reserved for chat, and a chat preempts a build tick when no slot
  is free (`runtime/loop/chat.go`). The M5.5 gate passed on 2026-12-07
  (chat ttfb 0.3–1.5 s during a build).
- On 2026-12-08 the brain moved to **Strata**. The compose comment says it
  serves **one request at a time** (`--parallel` deliberately not set), but
  that is wrong: with `PARALLEL` empty Strata fits the count to the card, and
  its live metrics show `parallel 2`, `batch_slots 2`, two slots. Measured
  2026-12-12 01:00: chat ttfb **0.31–0.48 s** (6 tries) while an agent-run
  local round had a request running (`running=1`, nothing queued). So
  `config/runtime.yaml` (`slots: [0, 1]`, `chat_slot: 1`) is right, and chat
  does not wait for a single build request. Still open: chat beside **two**
  busy requests (a loopd tick and a local round at once) would queue; that
  is what B1 and B4 cover. Fix the compose comment (B0 step 5).
- `agent-run` local rounds (Claude Code against the engine) do not go
  through loopd at all, so nothing can preempt them. While one runs, loopd
  also claims no work (`Store.LocalRunning` gate).
- Live tonight loopd is down, so chat falls back to the engine directly with
  no priority at all.

### Async tool calls

- loopd does it right in code: a tick **releases its slot before its tool
  calls start** (`runtime/loop/tick.go:469`), ops run on the Runner, and the
  job waits (`waiting/operation`) holding no slot. The next ready job — or a
  chat — can take the model. Class Long ops (download, capability) have no
  duration limit; download stops on a stall, capability ops have a 2 h
  deadline.
- Not proven live since the Strata switch (loopd down). Card C7 proves it.

### Waiting on things

| Wait | Wakes on | Timeout | Status |
|---|---|---|---|
| operation (shell, download, capability) | op.done | per op class; capability 2 h | works |
| approval | Discord Approve/Deny or API | reminder, then expiry | works (Discord approver is off by default) |
| child (spawn_task) | child done | **none** | gap — C5 |
| user (Nathan's reply) | user.message | **none** | **broken** — nothing sets `WaitUser`, and the loop never applies `user.message` (the API only publishes it). C1–C4 |
| agent-run yield | corr results, switchboard | `--wait-until`, default 2 h | works |

Waiting jobs hold no slot; their KV cache is snapshotted to disk by tier
(warm/cold/archived), so a two-day wait costs no RAM.

### Queue site and leases

- Two sites: the dashboard (:8080, queue bands, drag reorder exists at
  `POST /api/queue/reorder`) and loopd's own UI (`/ui/`, has a Waiting page)
  which is **bound to 127.0.0.1 only** — Nathan cannot open it from the Mac.
- Jobs carry no Plane ref. `planetask.Event` has only the item UUID, so no
  `PREFIX-n` link can be drawn.
- **Leases lie.** resourced computes the brain's lease as GPU used minus the
  co-tenants' *declared* leases. The image-gen worker holds a standing 12 GB
  declared lease while idle, so the brain shows 10.8 GB while Strata really
  uses 22.4 of 24.5 GB — and the ledger thinks 12 GB is free. Devices report
  `last_report: 0001-01-01` (never refreshed).

### Parallel workers

- `agent-cloud` (the cloud lane) exists but is **inactive** live
  (`AGENT_LANES=split` not set), and it runs one job at a time. So no
  "Sonnet + a few Opus + local" today. The resource-based dispatcher
  (docs/agent-lanes.md step 3) is not built.

### MoE live view

- Strata exports only summary metrics (`strata:gpu_mem_used_bytes`,
  `strata:live_tok_s`, `strata:live_prefill_tok_s_mean`, `strata:live_slots`,
  …). Nothing per layer, expert, pack or swap. The `strata monitor` TUI may
  have more; unknown. Card G1 finds out.

---

## 2. Cards

### Epic A — keep the box healthy

#### A1 · bring loopd back from the main checkout `[Nathan]`
On homeai:

    sudo -iu agent bash -c 'cd ~/ai-agent-build && git status -sb | head -2 && ls -l config/runtime.yaml && docker compose up -d --no-deps loopd'
    docker logs --tail 20 jarvis-loopd

Done when `docker inspect jarvis-loopd -f '{{index .Config.Labels "com.docker.compose.project.working_dir"}}'`
prints `/home/agent/ai-agent-build` and `curl -s localhost:9110/healthz` answers.

#### A2 · guard: no service runs from a job tree `[local]`
Why: a job's `docker compose up` inside its worktree pinned loopd to a tree
that was later deleted.
Files: `scripts/check-mount-sources.sh` (new), `scripts/check_mount_sources_test.sh` (new).
Do:
1. The script lists every running container (`docker ps -q`), and for each
   prints a line and fails (exit 1) when its compose working dir
   (`com.docker.compose.project.working_dir` label) or any bind mount
   `Source` starts with `/var/lib/jarvis/trees/`, `/home/agent/worktrees/`
   or `/var/lib/jarvis/review-worktrees/`.
2. Exit 0 and print `ok: N containers` when none match.
3. The test feeds the script a fake `docker` on PATH (a shell function file)
   that returns one good and one bad container, and checks the exit codes.
Check: `bash scripts/check_mount_sources_test.sh`
Then add one line to `CLAUDE.md` under "Service specs": "Never run
`docker compose` from a job worktree; run it only in `/home/agent/ai-agent-build`."

#### A3 · move RabbitMQ's config out of the worktree `[sonnet]`
Why: `/etc/rabbitmq` comes from `/home/agent/worktrees/kafka-cutover/rabbitmq`.
Do: copy that folder's files into the repo (`docker/rabbitmq/`), point the
compose `rabbitmq` volume at `./docker/rabbitmq`, check nothing secret is in
it (no passwords in git — use the env file if there is one), update
`specs/rabbitmq.md`. Restart only rabbitmq; check
`rabbitmqctl list_users` and that `jarvis-ha` stays connected.
Check: `bash scripts/check-mount-sources.sh` passes for rabbitmq.

#### A4 · jarvis-ha points at the wrong engine port `[sonnet]`
Why: ha logs `no loaded model at http://engine:11434`; Strata listens on
8080 inside the network and needs the Bearer key.
Do: find the ha env var for the engine URL in `docker-compose.yml`, set it
to `http://jarvis-engine:8080`, and give ha the key the same way other
callers get it (`ENGINE_AUTH_FILE` + the `/var/lib/jarvis/engine` mount).
Check: `docker logs --tail 5 jarvis-ha` shows the loaded model name.

#### A5 · never again boot a kernel without its NVIDIA module `[Nathan]` + `[local]`
Nathan (sudo): in `/etc/apt/apt.conf.d/50unattended-upgrades` add
`"linux-";` to `Unattended-Upgrade::Package-Blacklist`, so kernels only
change when he upgrades by hand.
Local card — files: `scripts/gpu-boot-check.sh` (new), `systemd/gpu-boot-check.service` (new), `specs/gpu-boot-check.md` (new).
The script runs `nvidia-smi -L`; on failure it runs
`jarvis-discord notify "GPU not visible after boot: kernel $(uname -r) has no nvidia module"`
and exits 1. The unit is `Type=oneshot`, `After=network-online.target`,
`WantedBy=multi-user.target`.
Check: `bash -n scripts/gpu-boot-check.sh && go test ./specs/`

#### A6 · alert before the disk fills `[sonnet]`
Do: find how alerts reach Discord today (grep `jarvis-discord notify` in
`cmd/` and `scripts/`, and the Prometheus rules). Add an alert when
`node_filesystem_avail_bytes{mountpoint="/"}` or `{mountpoint="/mnt/ssd1t"}`
drops under 50 GB, once per hour at most.
Check: a test or a dry-run that shows the alert firing at a fake 40 GB.

#### A7 · OpenSSH upgrade on homeai `[Nathan]`
The Mac warns the connection has no post-quantum key exchange.
`sudo apt update && sudo apt install --only-upgrade openssh-server`, then
`ssh -v homeai true 2>&1 | grep kex` should show `mlkem768x25519-sha256`.

#### A8 · name the disks `[Nathan]`
Labels change no paths:

    sudo e2label /dev/nvme2n1p2 system
    sudo e2label /dev/nvme1n1 models

The 2 TB 990 PRO gets `fast` when it is reformatted (its image is verified
on the NAS at `/volume3/Backups/windows-2tb-image`). Then move
`/mnt/ssd1t/strata-brain` (the live Qwen4 data) to it.

### Epic B — chat always answers first

#### B0 · benchmark Strata `--parallel` and context sizes `[sonnet]` — run first
Driver: **sonnet only**, tag `needs-brain` (each point restarts the engine,
which stops the brain, so the brain cannot run this; if it is offered this
job it must hand it back as a sonnet job, not run it). Depends: A1, and the
box healthy (`docker ps` shows no restarting containers).
Why: Strata can answer several requests at once (`strata launch --parallel N`,
up to 16 for the Qwen engine on this card). The 2026-12-08 cutover left it
unset, which turned out to mean "fit to the card": it runs **2** today
(measured 2026-12-12, see section 1). The benchmark is now about whether 3,
or 256k, fits and what each costs.
Do:
1. Points, one engine restart each (compose env `CONTEXT`; find how the
   entrypoint maps a parallel count — `docker exec jarvis-engine cat` the
   entrypoint — and add a `PARALLEL` env if it has none):
   `--parallel 2 --context 128k` (today, the baseline: `PARALLEL` unset),
   `--parallel 1 --context 128k`, `--parallel 2 --context 256k`,
   `--parallel 1 --context 256k`, `--parallel 3 --context 128k`.
2. At each point record: whether it starts at all; GPU memory
   (`nvidia-smi`); decode tok/s with one request and with two at once;
   prefill tok/s on a 50k-token prompt; and chat time to first token while
   a long build request (>2k tokens of output) runs.
3. Find out how `--context` splits across `--parallel`: is it one pool the
   requests share (a build can use 120k while a chat uses 4k), or a fixed
   share per request? Test by sending a 100k prompt on one request while a
   short chat runs on the other. This answers whether one job can have a
   bigger context than another.
4. Put the engine back to the best point that fits (or the baseline) and
   check `docker ps`, `/health`, and that a Discord chat answers.
5. Set `PARALLEL` explicitly in the `engine` service of
   `docker-compose.yml` and in `scripts/engine_cutover`, and replace the
   wrong "ONE request at a time" comment; update `specs/engine.md`.
   The engine was started by `scripts/engine_cutover` with `docker run`, not
   compose; recreate it the same way or move it to compose, not both.
Write it all into `docs/benchmarks/strata-parallel-context.md` with a
table per point and a recommendation (which point, and whether B2 is still
needed).
Done when the doc exists with real numbers and the engine runs the
recommended point (or the baseline, if nothing better fits).

#### B1 · measure chat latency during a build, on Strata `[sonnet]`
Depends: A1.
Do: run `scripts/gate-chat-check.sh` as in `docs/runtime/gate-chat.md`. Then
run it once more with a long build (a task whose tick generates >2k tokens).
Record ttfb, total, preempted, and whether Strata answered the chat only
after the build's request ended. Also check: when the loop preempts a tick,
is the HTTP request to Strata actually cancelled (look for the cancel in
`runtime/engine`), and does Strata stop generating?
Write the numbers and the answers into `docs/runtime/gate-chat.md` under a
new heading "Strata, 2026-12".
Done when the doc has the numbers and a yes/no for each question.

#### B2 · tell loopd the engine has one slot `[local]`
Likely not needed: the engine already runs 2 slots (section 1). Only if
B0 ends on `--parallel 1`.
Files: `config/runtime.yaml`, `specs/loopd.md`.
Do: set `slots: [0]` and `chat_slot: 0`, and fix the comment above them
("Strata serves one request at a time; chat preempts the build tick").
Restart loopd: `docker compose up -d --no-deps loopd` (from
`/home/agent/ai-agent-build` only).
Check: `scripts/gate-chat-check.sh` passes with `preempted 1` and chat
ttfb under 3 s; `jarvis_loop_chat_preempt_total` went up.

#### B3 · chat-wait panel and alert `[local]`
Depends: A6 (it creates the Prometheus rules file; there is none yet).
Files: `docker/monitoring/grafana/provisioning/dashboards/dashboards/grafana-dashboard.json`
(the Home AI dashboard), the Prometheus rules file A6 created.
Do: add a panel "Chat wait p95" from the loop's chat metrics
(`grep -n chatDone runtime/loop/metrics.go` for the metric name) and an
alert when p95 > 5 s for 10 minutes.
Check: `curl -s localhost:9090/api/v1/rules | grep -i chat` lists the rule.

#### B4 · local rounds must be preemptible too `[sonnet]` — design call
Why: agent-run's local Claude Code rounds talk to the engine directly; a
chat cannot cut them, and loopd claims nothing while one runs.
Decide one, write the decision into `docs/agent-lanes.md`, then card it:
(a) move local jobs to `driver: loop` (the ELR plan after Gate B), or
(b) route agent-local's engine calls through loopd as class `build`, so the
chat preemption applies to them.
Done when the doc names the choice, why, and the follow-up cards.

### Epic C — waits that wake, and time out

#### C1 · the loop acts on a user message `[local]` — tests first
Files: `runtime/loop/usermsg.go` (new), `runtime/loop/usermsg_test.go` (new),
`runtime/api/server.go`, `runtime/api/write.go`, `cmd/loopd/main.go`.
Do:
1. Test first: a job in `waiting` with `WaitReason == agentjob.WaitUser`;
   call `l.HandleUserMessage(jobID)`; expect status `ready` and the job
   submitted. A job waiting on an operation is unchanged.
2. `func (l *Loop) HandleUserMessage(jobID string) error` — load the job,
   run `lifecycle.Transition` with `Event: queue.EvUserMessage`, write the
   new state with `Store.SetStatus` when `Changed`, and `l.Submit(jobID)`
   when the new status is ready. Copy the shape of `HandleApprovalDecided`.
3. `runtime/api/server.go` Deps: add
   `OnUserMessage func(jobID string) error` next to `OnApprovalDecided`.
4. `runtime/api/write.go`: after `PublishEvent("user.message", …)`, call
   `s.deps.OnUserMessage(id)` when it is not nil; log, do not fail, on error.
5. `cmd/loopd/main.go`: wire `OnUserMessage: loop.HandleUserMessage`.
Check: `go test ./runtime/loop/ ./runtime/api/ ./cmd/loopd/`

#### C2 · `ask_user` tool: the job waits for Nathan `[sonnet]`
Depends: C1.
Do: add a tool `ask_user {question}` in `runtime/tools/`. When a tick's ops
include it, the op finishes at once with result "asked", and the settle
puts the job in `waiting` / `WaitUser` (next to the `WaitChild` branch in
`runtime/loop/loop.go`) instead of `ready`. Publish a `user.asked` event
with the question. Tests for: asks then waits; a user message wakes it; a
cancel parks it.
Check: `go test ./runtime/...`

#### C3 · Discord: ask Nathan and take his reply `[local]`
Depends: C2.
Files: `internal/approver/` (read it first — this card copies its pattern),
new file `internal/approver/askuser.go`, its test.
Do: on a `user.asked` event, post the question to Discord with a link to
the task, and remember the Discord message id. When the owner replies to
that message (reply/thread), POST the text to
`/v1/tasks/{job}/messages` (same token the approver uses). Anyone else's
reply is ignored. Default on when `discord.approver` is on.
Check: `go test ./internal/approver/`

#### C4 · a Plane comment wakes the job too `[local]`
Depends: C1.
Files: `internal/planein/consumer.go`, its test.
Do: in the `update` handler, after the comments are appended to the job's
messages, call the same path the API uses (publish `user.message` and the
loop's `HandleUserMessage`) — pass it in as a `func(jobID string) error`
on the consumer config, wired in `cmd/loopd`.
Check: `go test ./internal/planein/`

#### C5 · every wait gets a deadline `[local]` — tests first
Files: `runtime/config/` (the loop config struct), `config/runtime.yaml`,
`runtime/loop/` (next to the approval sweep — `grep -n approval_expiry runtime/`),
tests.
Do: two new settings, `child_wait_hours` (default 24) and `user_wait_hours`
(default 48). In the sweep that runs before every step: a job waiting on a
child past `child_wait_hours` gets a note ("child <id> still running after
24h") and goes ready; a job waiting on the user gets one Discord reminder
at half the time and is parked at the limit with a note. Waiting jobs keep
holding no slot.
Check: `go test ./runtime/...` with tests using a fake clock (`l.deps.Now`).

#### C6 · long waits leave RAM `[local]` — verify only
Do: read `runtime/snaptier/` and the tier settings in `config/runtime.yaml`.
Write in `docs/runtime/suspend.md` (new short section "Long waits") how long
a waiting job stays warm, when it goes cold (disk) and archived. If a
waiting job can stay warm for more than 1 hour, open a card with the
setting to change.
Done when the section exists.

#### C7 · prove async end to end `[local]`
Depends: A1, C1–C5.
Files: `scripts/check-async-flows.sh` (new), `docs/runtime/async-check.md` (new).
Do: submit four loop tasks through `POST /v1/tasks`: one that runs a
`shell` command `sleep 60`, one `download` of a large file, one
`capability image.generate`, one `spawn_task`. While they wait, check
`GET /v1/overview`: the slot must be free (no job holding it) and a chat
`POST /v1/chat` must answer under 3 s. Each task must end `done`.
Check: the script prints PASS for all four; paste the output in the doc.

### Epic D — several workers at once

#### D1 · turn on the cloud lane `[Nathan]`
Follow "Turning it on" in `docs/agent-lanes.md` (tag `needs-brain` jobs
first). Check: `systemctl is-active agent-cloud` says active and a sonnet
job runs while a local job runs.

#### D2 · cloud lane runs N jobs at once `[sonnet]`
Depends: D1.
Now that every job gets its own worktree (`jarvis-worktree`), the cloud
lane no longer needs one checkout. Add `AGENT_CLOUD_CONCURRENCY` (default
2): that many `agent-cloud` loops, each with its own signal dir and
NoBrakes marker. Update `docs/agent-lanes.md` and the spec.
Check: two opus jobs run at the same time (both `running` in `jarvis-jobs list`).

#### D3 · the resource dispatcher `[sonnet]` — design
docs/agent-lanes.md step 3. Write its cards after B4 is decided (it
decides where local jobs run).

### Epic E — leases that tell the truth

#### E1 · brain lease from real usage `[local]` — tests first
Files: `cmd/resourced/main.go` (the brain-lease computation, see the
comment near line 40), its test.
Do: compute the brain's GPU lease as the engine process's own memory from
`nvidia-smi --query-compute-apps=pid,used_memory` (match the Strata/llama
process), not "total used minus declared co-tenants". A worker's declared
lease counts against free space only while that worker's process is on the
GPU.
Check: `go test ./cmd/resourced/`; live, `GET /state` shows the brain near
22 GB while Strata runs.

#### E2 · devices report every refresh `[local]`
Files: `cmd/resourced/main.go` (the refresh ticker near line 703), test.
Do: set each device's `last_report` on every refresh; add `age_s` to
`GET /state`.
Check: `go test ./cmd/resourced/`; live `last_report` is within 60 s.

#### E3 · GPU processes in /state `[local]`
Files: `cmd/resourced/`, test.
Do: add `gpu_processes: [{pid, container, mb}]` to `GET /state`; container
name from `/proc/<pid>/cgroup` (docker id) → `docker ps` name, or "host".
Check: `go test ./cmd/resourced/`

### Epic F — one ops page that shows everything

#### F1 · design the Ops page `[sonnet]`
Write `docs/ui/ops-mockup.html` (static, sample data) and
`docs/ui/ops-contract.md` (the JSON of `GET /api/ops`). The page shows:
- lanes: chat, local brain, cloud, iGPU — what runs in each now;
- the queue as cards you can drag (reuses `POST /api/queue/reorder`), each
  with its Plane link (`PREFIX-n`);
- waiting jobs with what they wait on and a deadline countdown;
- VRAM as a stacked bar: weights, KV cache/context, each worker, free —
  from E1/E3;
- leases, live, updated every 2 s;
- chat wait (B3) as a small number in the corner.
Make it look good: clear hierarchy, colour by lane, motion only for
change (a card sliding in/out).

#### F2 · `GET /api/ops` `[local]`
Depends: F1, E1–E3.
Files: `internal/dashboard/ops.go` (new), its test, the route in
`internal/dashboard` (where `/api/queue` is registered).
Do: build the contract from F1 out of: the agentjob store (queue),
loopd `GET /v1/overview` (bearer token file as other callers use), resourced
`GET /state`, Prometheus `strata:*` series.
Check: `go test ./internal/dashboard/ -run Ops`

#### F3–F5 · the page itself `[local]`, one card each
F3 VRAM bar (SVG, refresh 2 s); F4 queue cards with drag (native HTML5
drag and drop, POST to `/api/queue/reorder`); F5 waiting panel with
countdowns. Files: `internal/dashboard/templates/ops.html` (new),
`internal/dashboard/static/` as needed. Each card: copy the layout from
`docs/ui/ops-mockup.html`; check by loading `/ops` and seeing live data.

#### F6 · jobs carry their Plane ref `[local]` — tests first
Files: `internal/planetask/planetask.go`, `cmd/plane-bridge/` (where it
builds the event), `internal/planein/consumer.go`, `internal/agentjob/store.go`, tests.
Do: add `Ref string json:"ref,omitempty"` (e.g. `T2I-3`) to
`planetask.Event`; plane-bridge fills it from the item's project identifier
and sequence id; add `BoardRef string json:"board_ref,omitempty"` to
`agentjob.Spec`; planein sets it. The Ops page links
`$PLANE_URL/jarvis/browse/<ref>`.
Check: `go test ./internal/planetask/ ./internal/planein/ ./internal/agentjob/ ./cmd/plane-bridge/`

#### F7 · loopd's UI from the Mac `[Nathan]` — decision
loopd's `/ui/` listens on 127.0.0.1 only. Either publish it on the LAN
(it has its own login) or show its pages through the dashboard's `/ops`.
Nathan picks; then a card.

### Epic G — watch the MoE work

#### G1 · what can Strata tell us `[sonnet]` — investigation
Do: find every way to read Strata's live state: `strata monitor` (how does
it get its data — an endpoint? a socket?), the `/v1/*` routes, `/metrics`
with the key, logs, files under `/mnt/ssd1t/strata-brain/Strata-data`.
We want: per layer, which experts are on GPU / in RAM / on disk; expert
swap rate; prepared packs on disk (the "engram"); prefill vs decode.
Write `docs/strata-telemetry.md`: each source, a sample payload, and which
of the wanted fields it gives.
Done when the doc exists with real samples.

#### G2 · collect it `[local]`
Depends: G1. Card written from G1's findings (an exporter or a poller that
feeds `/api/ops`).

#### G3 · the MoE view `[local]`
Depends: G2, F1.
A panel on `/ops`: a layer × expert grid coloured by where each expert
lives (GPU / RAM / disk), a sparkline of swaps per second, and the packs on
disk with sizes. Blocks animate when they move between tiers.

---

## 3. Order

1. A1 (done 2026-12-12) → B1 → B0 (sonnet benchmark) → B4. The engine
   already runs 2 slots, so chat beside one build is fine today; B2 only if
   B0 ends on parallel 1.
2. C1 → C2 → C3/C4 → C5 → C7. That is "wait for Nathan".
3. E1–E3, then F1 → F2 → F3–F6. That is the UI.
4. A2–A8 alongside; D after B4; G1 any time.
