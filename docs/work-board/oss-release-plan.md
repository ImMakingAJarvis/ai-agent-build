# Clean open-source release under a new name

Nathan (voice, 2026-12-13): *"this whole system is a prototype … at some
point take everything we have, write down a big spec, and release it as a
full open-source product"* — under a **new org and a new name** (not
"Jarvis"), taking the lessons learned and **leaving out the dead code and
stale references**.

**This is a plan, not a build.** Nothing here changes the running stack,
touches product code, or creates the public repository until the gate
(oss-1) is answered. The first wave of cards is research, inventory and
one reporting script.

**Framing (Nathan, voice, 2026-12-13 — applies to every card):**

> Jarvis is an operating system around the AI. There is one job queue, and a
> worker system that uses any amount of VRAM anywhere on the network as
> slots: the 4090 box, the iGPU, the M1 Max, and more later. Bots take jobs
> from the queue (a voice session, a coding task, another coding task) and
> run them in whatever slot fits. A new machine adds slots to the same
> scheduler (resourced leases); new behaviour arrives as a plugin on the
> event bus; nothing gets a private queue or a private scheduler.

Board: epic [OSS-1](http://111.1.2.222:8088/jarvis/browse/OSS-1)
(Plane project `OSS`).

---

## 0. What we have today (counted 2026-12-14 in this tree)

| thing | count | note |
|---|---|---|
| service specs (`specs/*.md`, minus README/_template) | **73** | enforced by `go test ./specs/` |
| compose services (`docker compose config --services`) | **44** | 42 containers up on the box |
| systemd units (`.service` + `.timer`) | **27** | host services |
| `cmd/` packages | **51** | one binary each |
| Go files / lines | **875 / 210,017** | tracked files only |
| `internal/` packages, `runtime/` packages | **66 / 28** | |
| `go.mod` files in the tree | **7** | `reel/` and friends are nested modules |
| `scripts/` entries | **132** | hand-rolled installers, probes, loops |
| tracked files under `notes/` | **60** | conversation + agent notes (personal) |
| licence | **MIT**, "Copyright (c) 2026 ImMakingAJarvis" | already open source, wrong name |

Personal references in tracked files (excluding `.git`, `notes/`, `build/`,
`bin/`):

| pattern | files |
|---|---|
| `111.1.2.27` (the box) | **57** |
| `111.1.2.222` (Plane/NAS) | **20** |
| `111.1.2.200` (Home Assistant) | **13** |
| `Nathan` / `nathan` | **198** |

That last number is the headline: **the personal data is not in one place,
it is in the prose.** A scrub is a repo-wide pass, not a config edit.

Two facts worth stating plainly before the plan:

- **There is no plugin system yet.** `runtime/plugin/` contains a single
  test file and nothing imports it. The only plugin contract that exists is
  `docs/plugin-contract.md`: loopd's loopback HTTP API + event stream on
  `127.0.0.1:9110`, process-isolated, bearer-token auth, no in-process
  hooks. That is a good *shape* and it is one daemon's private API. The
  framing wants plugins on the **event bus**, which is RabbitMQ + the
  switchboard, not loopd's port.
- **The DeepSeek trial did not win.** `docs/deepseek-superagent-eval.md`
  §5: *"do not do the full pivot"*; the recommendation is (iii) MCP-ify our
  services, borrow their router/worker and authorization discipline, keep
  `internal/superagent`. So in the target architecture the **harness is a
  driver, not the product** — and the product must be reachable by any
  harness, not just ours.

---

## 1. The gate — "I'm happy with the product"

These are the criteria that gate **starting**. oss-1 puts them to Nathan on
Discord (with `-choices` where a binary answer works), records his answers,
and writes `docs/work-board/oss-gate.md`. **No card in milestones 2–4 runs
until oss-1 is answered yes on every line.** Milestone 0 (inventory) runs
first, because you cannot ask "are you happy with this product" without
saying what is in it.

| # | criterion | how it is checked |
|---|---|---|
| G1 | **The kernel stands alone without my house.** HA, Discord, Plane, Jellyfin, the NAS and the kanban are all optional, and the product is *better* for having removed them — not merely "it still boots". | every personal service is a plugin or a profile; `install --profile core` never starts one; the quickstart never mentions the house |
| G2 | **A stranger can install it.** One machine, no help from me, under an hour, from a clean box with only docker. | a timed clean-VM run, recorded, with the commands a stranger would type |
| G3 | **There is one queue and one scheduler.** No service owns a private queue or a private scheduler; a new machine adds slots through resourced leases. | grep gate: no service dials a broker outside the bus contract; the node-join path is the only way to add capacity |
| G4 | **Behaviour is a plugin.** Adding a capability or a face does not require editing the kernel. | a third-party plugin installs, registers on the bus, and runs a job end to end, with no kernel diff |
| G5 | **No personal data, verified by a machine.** Not "we looked". | `scripts/oss-scrub-check` runs in CI and fails on names, LAN IPs, emails, house device ids, account ids |
| G6 | **The dead code is gone, with evidence.** Not "we think it is unused". | oss-3's audit: every deletion has a grep that proves no reference, or a stated reason it stays |
| G7 | **The name and org are clear of trademark risk.** "Jarvis" is Iron Man's AI; it cannot ship. | oss-9: collision check on GitHub/org, npm, PyPI, crates.io, and a trademark search; Nathan picks |
| G8 | **The one-sentence promise is written down.** What the product *is*, in a sentence a stranger gets. | oss-5 §1; Nathan approves the sentence |
| G9 | **Licence and governance are settled.** Who merges, who answers issues, what is promised (nothing), how a plugin is accepted. | oss-9 |
| G10 | **You still want to spend the time.** This is months, not a weekend, and the prototype keeps running while it happens. | Nathan, plainly |

Two criteria that are **not** in the gate, deliberately:

- **Not "it must be popular."** The product is judged by whether it does the
  job for a stranger, not by stars.
- **Not "it must run on my hardware."** The box (4090 + Ryzen iGPU + 128 GB)
  is one slot configuration. The product must degrade to CPU-only for
  evaluation and scale to the Mac and beyond for real use.

---

## 2. Inventory: core, personal, dead

The inventory is **generated, not written by hand** — oss-2 builds
`scripts/oss-inventory`, which walks `specs/`, `docker-compose.yml`,
`systemd/`, `cmd/` and `scripts/` and emits
`docs/work-board/oss-inventory.md`: one row per spec id with its group,
kind, status, compose services, units, binaries, ports, `depends_on`, and a
**class** (core / personal / dead / undecided). A hand-written table rots in
a week; a generated one is re-run whenever a spec changes, and `go test
./specs/` already forces specs to stay true.

### 2.1 The classification rule

- **core** — the operating system. Remove it and there is no product: the
  queue, the scheduler, the buses, the slots, the wait/wake, the capability
  catalog, the loop, the spec discipline, the facts, the deploy path.
- **personal** — *my* house and *my* life, not the product's: Home
  Assistant, Discord, Plane, Jellyfin, the NAS, the users, the secrets
  store, the memory of my work logs, my notes. **These are not deleted for
  the release.** They are re-classified as plugins and faces (see §3.1) —
  which is the whole point of the framing. A product where "turn off the
  house" is a config change is a better product than one where the house
  code was ripped out.
- **dead** — nothing references it, or it is explicitly superseded. Deleted,
  with the grep that proves it (oss-3).
- **undecided** — anything the rule cannot place. oss-3 resolves it or
  escalates it to Nathan. Never shipped as "undecided".

### 2.2 Core (the kernel) — from the specs

| layer | specs | what it is |
|---|---|---|
| **the queue** | `jarvis-jobs`, `agent-run`, `agent-cloud`, `loopd`, `worker` | one job store, classes, priorities, drivers, lanes; `yield --wait-on` with a filled continuation as a precondition; rounds with a context-window guard |
| **the scheduler** | `resourced` | leases on devices, self-reports, `ExpireRemotes`, per-node brain-slot pools; the swap-window controller; **the only way capacity is added** |
| **the slots** | `engine`, `engine-igpu`, `engine-lan`, `engine-voice`, `moshi`, `voicechat` | engines as devices: CUDA box, Vulkan iGPU, LAN proxy, voice tenants. VRAM anywhere = slots |
| **the buses** | `rabbitmq`, `redis`, `kafka`, `kafka-exporter` | `agent.*.inbox`, `flow.*`, `cap.*`, mailboxes; MQTT for the house |
| **wait / wake** | `switchboard`, `wake-queue` | durable listeners, corr ids, timeouts that scan the whole store, agent-to-agent mailboxes |
| **capabilities** | `audio-transcribe-worker`, `bench-worker`, `image-describe-worker`, `image-gen-worker`, `llm-small-worker`, `cap-echo`, `capworker-remote`, `jarvis-photo` | the `cap.*` catalog (`jarvis-mq caps`): where it runs, the cost, the depth, the typical runtime; artifacts come back to the caller |
| **the faces** | `dashboard`, `chat`, `voice`, `livekit`, `livekit-agent`, `livekit-proxy`, `sim-racetrack`, `jarvis-discord` | how a human reaches it. Discord is **a face, not the product** |
| **the self-description** | `facts`, `jarvis-impact`, `jarvis-deploy-apply`, `jarvis-repo-refresh`, `repo-refresh-listener`, `jarvis-worktree`, `jarvis-stack`, `jarvis-watchdog` | `config/facts.yaml` + repo-wide impact check; specs drawn as the System map at `/map`; `restart_on:` deploy; the watchdog |
| **the memory** | `memory`, `memory-reindex` | the vector graph over the work logs — **the index is core, the indexed corpus is personal** |
| **the ledger** | `token-ledger`, `prometheus`, `grafana`, `node-exporter`, `nvidia-exporter`, `sched-audit`, `sched-tick` | tokens, cost, load, slot accounting |
| **the review flow** | `review-queues`, `board-cli`, `plane-bridge`, `task-runner` | cross-model PR review, board mirroring |

**The most valuable thing in the repo is the self-description layer.** A
system whose specs are machine-readable, enforced by `go test ./specs/`, and
drawn as a live map is not something most open-source projects have. That is
the headline of the product, not the queue.

### 2.3 Personal (the house) — re-classified, not deleted

| spec | why personal | where it goes in the product |
|---|---|---|
| `ha`, `jarvis-homeai` (disabled) | my house: GE/SmartHQ, the OLED, the covers, the token at `/home/nathan/HAtoken.txt` | a **house plugin** on the bus; ships as an example, off by default |
| `discord` | my DMs, my bot id, my servers | a **face plugin**; the product's default face is the dashboard + CLI |
| `plane`, `plane-bridge`, `plane-sync`, `board-cli`, `task-runner` | my board at 111.1.2.222, my workspace, my bot emails | a **board plugin**; the product ships with the local kanban or nothing |
| `jellyfin`, `nas` | my media, my Synology | a **media plugin** / an example slot |
| `jarvis-users`, the secrets store | my people, my keys | core *mechanism* (`internal/secrets`, write-only, 0600), personal *contents* |
| `memory` corpus, `notes/`, `prompts/` | my work logs, my conversations, my prompts | the mechanism ships; the corpus never leaves the box. `notes/**` is already untracked-by-policy in job PRs |
| `config/facts.yaml` | `nathan.homes` emails, `[nathan]` users, my model choices | becomes `config/facts.example.yaml` + a generated local copy |
| `github`, `anthropic-api` | my org, my keys | drivers, configured by the installer, never by me |

### 2.4 Dead and stale — candidates, **oss-3 verifies every one**

Nothing below is deleted by this plan. oss-3 reads the inventory, proves or
disproves each claim with a grep, and writes
`docs/work-board/oss-dead-audit.md` with delete / keep / revive + evidence.

- **Services marked optional or disabled:** `jarvis-homeai` (disabled),
  `wake-queue`, `engine-voice`, `moshi`, `voicechat`, `capworker-remote`
  (optional). Optional is not dead — `moshi` and `voicechat` are live voice
  tenants — but each needs a verdict.
- **Explicitly superseded docs:** `docs/system-frame.md` carries a
  "Superseded (2026-12-09)" banner and still describes the pre-cutover
  llama.cpp brain and the old topology. `docs/legacy-worktrees-2026-12-12.md`.
  **27** docs under `docs/` carry a *superseded / deprecated / legacy / do
  not use* marker (`grep -rIl -iE 'superseded|deprecated|legacy|do not use'
  docs/ | wc -l`).
- **One-off capture docs** that are incident records, not product docs:
  `docs/runner-log-capture-2026-10-26.md`, `runner-log-tail-2026-10-27.md`,
  `runner-spinup-die-diagnosis.md`, `wakeword-pulse-then-stop-diagnosis.md`,
  `phase4-voice-ha-log-capture.md`, `phase4-wake-test-error-light-capture.md`,
  `openwakeword-test-results.md`, `openwakeword-vpe-confirmation.md`,
  `voice-test-results.md`, `wake-latency-measurements.md`. These belong in
  an archive with a date, not in the public docs tree.
- **`TASKS.md`** — history, large enough that the round prompt tells the
  agent not to read it. That is a smell: it is a log masquerading as a
  document.
- **Built artifacts in the tree:** `build/` (21 MB) and `bin/` (14 MB) exist
  on disk with only 3 tracked files. `.gitignore` covers some binaries but
  not the directories.
- **Nested modules:** 7 `go.mod` files. `reel/` has its own `LICENSE` and
  `go.mod` — a separate product living inside this repo. It must be split
  out, vendored, or dropped; it cannot stay ambiguous.
- **Unverified extras:** `sim/racetrack`, `bench/`, `test/` (5 MB),
  `jarvis-mobile/`, `web/`, `integrations/{jarvis_homeai,jarvis_voice}`,
  `ha/`, `docs/nobrakes/`, `docs/reel/`, `docs/proposals/`.

---

## 3. Target architecture

### 3.1 Five layers, and the rule that keeps them apart

```
  faces      dashboard · CLI · voice · mobile · (discord)      ← plugins
  behaviour  capabilities · plugins on the bus                 ← plugins
  ───────────────────────────────────────────────────────────  kernel line
  kernel     one queue · one scheduler (leases) · buses ·
             wait/wake · capability catalog · spec discipline
  slots      engines as devices: cuda · vulkan/igpu · metal ·
             remote nodes · cpu                            ← drivers
```

Everything above the line is a plugin. Everything below is the kernel and
changes rarely. **The test for any new feature: which side of the line is
it on?** If the answer is "the kernel", that is a bug in the design, not in
the feature.

This is the direct answer to G1 and G4: my house, my board and my Discord
are *above the line*, which is why removing them costs nothing.

### 3.2 What survives (unchanged, and why)

1. **One job queue** — `jarvis-jobs` + the agentjob store. Classes,
   priorities, drivers, lanes, and the yield discipline: a continuation is a
   precondition, the CLI reads it back and refuses an empty one. This is the
   single best idea in the repo and it survives verbatim.
2. **One scheduler** — `resourced`, with leases, self-reports and
   expiring remotes. Capacity is *leased*, never assumed.
3. **Slots, not servers** — an engine is a device. The box, the iGPU, the
   Mac, a remote `capworker` node are all slots on one ledger.
4. **The buses** — RabbitMQ for jobs and mailboxes, Redis for state, MQTT
   for the house. Three buses is more than a stranger wants; see §3.3.
5. **Wait/wake** — the switchboard. A parked job is woken by its result, not
   polled. This is what lets a small model do long work.
6. **The capability catalog** — `jarvis-mq caps`: where it runs, the cost,
   the depth, the typical runtime. Submit vs do-it-yourself is a documented
   decision, not a judgement call.
7. **The spec discipline** — `specs/<id>.md`, enforced by `go test ./specs/`,
   drawn as the System map. **Promoted from internal practice to product
   feature.**
8. **Facts + impact** — `config/facts.yaml` and `jarvis-impact`: changing a
   shared value is checked repo-wide before a PR opens.
9. **The loop** — agent-run rounds, the context-window guard, handoffs.
10. **Observability** — token ledger, exporters, sched-audit.

### 3.3 What is replaced

| today | target | why |
|---|---|---|
| loopd's private HTTP plugin contract (`runtime/plugin/` is a test stub) | **a plugin bus**: a manifest, event topics, capability registration, out-of-process, authenticated, works across nodes | the framing says plugins on the event bus; loopd's port is one daemon's private API (oss-6) |
| `111.1.2.27` in 57 files | config indirection: `facts.yaml` extended to cover hosts, nodes, users; `*.example` files; a scrub gate | the box is a deployment, not a fact (oss-4, oss-8) |
| one box, hand-installed (`jarvis-stack`, 132 scripts) | **node join**: a machine adds slots through resourced leases; the MAC plan's model, productised | G3 |
| Discord-first faces | a **face interface**; dashboard + CLI are the defaults, Discord/voice/mobile are plugins | G1 |
| the agent identity split (brain / igpu / sonnet / opus / planner / local) | **drivers** with a catalog; cloud is opt-in, local is the default | the prototype's identities are a personal cost model |
| 44 compose services, all-or-nothing | **compose profiles**: `core`, `slots`, `faces`, `plugins`, `house` | G2, §7 |
| 7 `go.mod` files, `reel/` inside the repo | one module for the kernel; everything else split out or dropped | packaging |
| hand-written installers | one `install.sh` + documented profiles + versioned images | G2 |

### 3.4 The harness question

The DeepSeek eval (§5) already answered this: **do not pivot.** The product
keeps `internal/superagent`'s shape (plan → bounded execute → verify) and
borrows the router/worker split and the "acts only when asked or when a
written rule allows" authorization model. What changes is the boundary: the
harness is **a driver**, and the product exposes its services over MCP so
any harness can use them (eval recommendation (iii)). oss-7 turns that
recommendation into a concrete list — vector memory, the capability workers,
the queue, the dashboard — and decides what is *not* exposed.

A product whose value is "you must run our harness" is a prototype. A
product whose value is "any harness can drive my queue and my slots" is a
platform.

### 3.5 The node and slot model

The MAC plan (mac-1…mac-13) is the first instance; the product generalises
it:

- a node is a machine that reports itself to `resourced` and leases slots;
- a slot is a unit of an engine (VRAM, context, a CPU core pool);
- a job declares its slot need (`driver:`, resource class, tags);
- the scheduler places it; the lease watchdog requeues a stranded job;
- **a node that leaves takes no jobs with it.**

This is what makes "any amount of VRAM anywhere" true rather than aspirational,
and it is the answer to G3.

### 3.6 What the product is not

Written down so it does not creep in:

- not a cloud service, not SaaS, no telemetry home;
- not a framework — it runs a system, it does not ship an SDK for you to
  build one;
- not model-agnostic in the marketing sense: it is **local-first**, cloud is
  opt-in;
- not supported: no SLA, no promise, MIT, no warranty (§6).

---

## 4. Lessons the prototype taught

The plan is only worth doing if these survive into the product.

1. **The spec discipline is the product.** 73 specs, enforced by a test,
   drawn as a live map. Every other open-source project has docs that lie.
   Ours are checked in CI. Lead with this.
2. **"Done" must mean seen working.** The recurring failure recorded across
   months: work passed its tests and was called done without being run on
   the live system, or was merged and never deployed. The product bakes the
   fix in — a job's acceptance criteria include a *live check*, and the
   dashboard shows what was verified. (This is why `verify live` is a rule
   in the agent's own instructions, and it should be a field in the job
   store.)
3. **Personal data leaks through prose, not config.** 198 files mention me.
   A scrub that only cleans `config/` and `.env` would miss 95% of it. The
   gate is a grep, in CI (oss-8).
4. **Dead code accumulates because nothing deletes it.** Optional statuses
   accumulate, superseded docs keep their old topology, `TASKS.md` becomes
   unreadable. The product needs a deletion discipline: an inventory with a
   verdict per row, and `status: disabled` that means something.
5. **Context is a scheduled resource.** The prototype's rounds are bounded
   by a 128K window and a guard hook. loopd already treats slots as a
   resource; the product should treat *context* the same way, and the
   yield/wait-on discipline is the proof it works.
6. **One box, one queue, hand-deployed, is a prototype's shape.** The
   node/slot model (§3.5) is the product's shape, and the MAC work is
   already proving it.
7. **Small models can do long work if the work is event-driven.** The
   submit → yield → wake → resume pattern is the reason a 27B local model
   runs this repo. It is the product's core interaction and it should be
   documented as such, not as an internal trick.
8. **Notes are a lifeline and a liability.** The continuation/handoff notes
   are what make rounds resumable; the conversation notes are personal.
   Keep the mechanism, never ship the corpus.

---

## 5. Secrets and personal data

### 5.1 What is in the repo today

- **Names and emails:** `Nathan` in 198 files; `nathan219@gmail.com`,
  `jarvis-bot2@nathan.homes`, `opus-bot@nathan.homes`,
  `fable-bot@`/`haiku-bot@`/`sonnet-bot@nathan.homes` in `config/facts.yaml`
  and the board wiring; the `nathan.homes` domain.
- **Network:** `111.1.2.27` (57 files), `111.1.2.222` (20), `111.1.2.200`
  (13), the NAS name `TempleOfTime`, `192.168.1.50` in the board members.
- **House:** HA entity ids, GE/SmartHQ appliances, the LG OLED, Chromecast,
  the Jellyfin library, `ha/dashboard-snippet.yaml`.
- **Accounts:** the GitHub org, Discord bot ids, the Plane workspace and
  its API key path (`/home/agent/planekey.txt`, referenced in
  `docs/work-board/NOTES.md`), Anthropic/OpenAI/DeepSeek key *paths*.
- **Corpus:** `notes/` (60 tracked files), `prompts/`, the memory db and the
  jobs store (outside the repo, but indexed and searchable).

Keys themselves are **not** in the repo — the secrets store is write-only,
0600, outside the tree, and `jarvis-secrets get` is local-only. That design
survives into the product unchanged; it is the one part of the prototype's
security story that is already right.

### 5.2 Rules for the public tree

1. **No personal names, no emails, no LAN IPs, no house device ids, no
   account ids.** Placeholders: `<owner>`, `<box-ip>`, `<ha-host>`,
   `<plane-url>`, `<org>`.
2. **`config/facts.yaml` becomes `config/facts.example.yaml`** with
   placeholder values; the live copy is generated by the installer and
   gitignored. The `retired:` list and the `allow:` globs survive — they are
   good mechanism.
3. **`notes/**` never enters the public repo.** Not archived, not
   "anonymised" — absent. The mechanism (notes as continuations) ships; the
   corpus does not.
4. **Docs are rewritten, not redacted.** A doc that says "Nathan's house at
   111.1.2.200" becomes a doc that says "your home automation, if you have
   one". Redaction leaves a story with holes; rewriting leaves a product.
5. **History is a decision, not an accident.** The repo's git history
   contains every one of these strings. Options: a fresh repo with a single
   "initial import" commit (clean, loses blame), or a filtered history
   (`git filter-repo`, keeps blame, needs a force-push and a re-clone for
   everyone). **oss-9 puts this to Nathan with the trade-offs.** The default
   recommendation is a fresh repo: the prototype's blame is not worth the
   leak surface.
6. **Every secret is a path, never a value** — already true, keep it.

### 5.3 The gate

`scripts/oss-scrub-check` (oss-8) greps the tree for the patterns from
oss-4's map and fails on any hit outside an allowlist. It lands in two
steps: **report-only** first (so the backlog is visible without blocking
anyone), then a hard CI gate once the tree is clean. It is the machine
enforcement of G5, and it runs on every PR forever after.

---

## 6. Licence, org and the name

- **Licence:** MIT is already in the tree and is the right choice for a
  kernel — permissive, no copyleft fights over plugins. Decide in oss-9:
  MIT for the kernel, and whether plugins/examples carry a different term.
  Add `NOTICE`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, and a one-paragraph
  "no warranty, no support" in the README.
- **Contribution:** pick **DCO** (`Signed-off-by`) over a CLA — no
  assignment, no lawyer, matches the repo's size. oss-9 confirms.
- **Governance:** who merges, who triages, how a plugin is accepted, where
  issues live. One maintainer (Nathan) is fine at first; write it down so it
  is not a surprise later.
- **The name.** "Jarvis" cannot ship — it is Iron Man's AI, a live
  trademark. oss-9 runs a collision check (GitHub org/repo name, npm, PyPI,
  crates.io, a trademark search) and presents a shortlist with evidence;
  **Nathan picks**. Candidate directions, not decisions:

  | direction | why it fits | example shape |
  |---|---|---|
  | the hearth / the house | an OS around the AI, for a home, that runs in the background | one word, concrete, room-shaped |
  | the queue / the slots | the actual mechanism: one queue, slots anywhere | plain, descriptive, less brandable |
  | the workshop / the forge | bots take jobs and do work in slots | workshop-shaped |
  | a steward | it takes jobs from the queue and runs them | service-shaped |

  Whatever is picked: no "Jar", no "Jarvis", no Iron Man references, no
  `jarvis-*` binary names in the public tree (the rename is a real card,
  later — 51 `cmd/` packages and ~673 files mention the word).
- **The org:** a new GitHub org under Nathan's control, not
  `ImMakingAJarvis`. oss-9 proposes; Nathan creates it.

---

## 7. Packaging and install

### 7.1 Today

44 compose services, 27 systemd units, 51 binaries, 132 scripts, 7 modules,
hand installers (`scripts/install_*.sh`), a deploy tree at
`/home/agent/deploy/ai-agent-build`, and a config that only those services
read. A stranger cannot install this. That is expected of a prototype and
unacceptable of a product.

### 7.2 The target: four profiles

| profile | what it starts | who needs it |
|---|---|---|
| **`core`** | the queue, resourced, the buses (redis + rabbitmq), the CLI, the dashboard, one CPU engine | anyone evaluating; runs on a laptop with no GPU |
| **`slots`** | engine drivers: cuda, vulkan/igpu, metal/remote nodes; the swap-window controller; exporters | anyone with real hardware |
| **`faces`** | voice (livekit), chat, mobile | people who want to talk to it |
| **`plugins`** | house (HA), board (Plane), media (Jellyfin), review bots, memory | people whose life looks like mine |

Rules:

- `core` alone passes the quickstart: clone → `./install.sh --profile core`
  → one job through the queue → see it on the dashboard. **Under an hour on
  a clean box** (G2).
- No profile starts a personal service. `plugins` ships examples that are
  off by default and documented as "this is how you wire your own house".
- One `install.sh`: detects docker, detects GPU, writes
  `config/facts.local.yaml` from the example, generates the secrets, starts
  the profile. Idempotent, re-runnable, with a `--status` that is
  `jarvis-stack-status` renamed.
- **Versioned releases:** semver tags, container images per tag, a
  `CHANGELOG.md`, and a documented upgrade path. The prototype's
  "detached checkout refreshed every 5 minutes" is a dev loop, not a
  release mechanism.
- **One module for the kernel.** `reel/` and any other nested module are
  split out or dropped (oss-3 decides).
- **The specs are the docs.** The System map at `/map` is generated from
  them; in the product it is the public architecture page, and
  `go test ./specs/` is the CI job that keeps it honest. This is the
  packaging story nobody else has.

### 7.3 What must be true before a public repo exists

- G1–G10 answered (oss-1);
- the scrub gate green (oss-8, oss-10);
- the name and org picked (oss-9);
- the inventory complete with a verdict per row (oss-2, oss-3);
- a quickstart rehearsed on a clean VM by someone who is not me (oss-11
  designs it; the rehearsal is a later implementation card).

---

## 8. Cards

Drivers: **local** unless the card writes a spec, needs judgement, or has to
ask Nathan (Nathan, 2026-12-12: sonnet/opus are fine for spec writing).
Every card that touches a service names its spec in `specs/` and updates it
in the same PR. **No card in this plan changes a running service.**

Milestones:

- **M0 — know what we have:** oss-2, oss-3, oss-4 (parallel).
- **M1 — the gate:** oss-1 (needs M0's outputs).
- **M2 — the target:** oss-5, then oss-6, oss-7.
- **M3 — the release mechanics:** oss-8, oss-9, oss-10, oss-11.
- **M4 — implementation:** later, a separate plan (§9).

| id | driver | depends | title |
|---|---|---|---|
| oss-2 | local | - | `scripts/oss-inventory` + `docs/work-board/oss-inventory.md` |
| oss-3 | sonnet | oss-2 | dead-code and stale-reference audit |
| oss-4 | sonnet | oss-2 | personal-data map with replacement tokens |
| oss-1 | sonnet | oss-2, oss-3, oss-4 | the gate: put G1–G10 to Nathan, record the answers |
| oss-5 | opus | oss-1 | the product spec: the OS around the AI |
| oss-6 | sonnet | oss-5 | plugin contract v2 on the event bus |
| oss-7 | sonnet | oss-5 | the harness boundary: what the product exposes (MCP) |
| oss-8 | local | oss-4 | `scripts/oss-scrub-check`, report-only first |
| oss-9 | opus | oss-1 | licence, org and the new name |
| oss-10 | local | oss-4, oss-8 | the scrub procedure + a dry-run report |
| oss-11 | sonnet | oss-5 | packaging, install and the minimum viable product |

### oss-2 — inventory script + generated inventory (driver: local)

**Goal.** A machine-generated, re-runnable inventory of every service,
binary and doc, classified core / personal / dead / undecided. This is the
input to everything else; a hand-written table would be wrong by Friday.

**Files.**
- new `scripts/oss-inventory` (bash or Go — pick Go under `cmd/oss-inventory`
  only if bash cannot parse the YAML front matter cleanly; bash + `yq`-free
  parsing is preferred so it runs anywhere).
- new `docs/work-board/oss-inventory.md` (generated; committed).
- no spec change: it is a reporting script, not a service. If it lands as
  `cmd/oss-inventory`, **add `specs/oss-inventory.md`** (the specs test
  requires one per `cmd/` package) with `restart: manual`.

**Do.**
1. Walk `specs/*.md` (skip `README.md`, `_template.md`); parse the YAML
   front matter: `id`, `name`, `group`, `kind`, `status`, `compose`, `units`,
   `binaries`, `ports`, `health`, `depends_on`, `restart_on`, `assumes`.
2. Walk `docker-compose.yml` (`docker compose config --services`),
   `systemd/*.service`, `systemd/*.timer`, `cmd/*`, `scripts/*`.
3. Emit one row per spec id: `id | group | kind | status | class | compose |
   units | binaries | ports | depends_on | verdict-source`.
4. Emit an **orphan section**: compose services, units, `cmd/` packages and
   scripts that no spec claims. (`go test ./specs/` already fails on a
   missing spec for a compose service / unit / cmd package, so orphans should
   be rare — if any appear, that is a finding.)
5. Emit a **counts section**: per class, per group, per status.
6. Classify with a starting rule table committed alongside the script
   (`config/oss-classes.yaml` or a table at the top of the script):
   group `house`/`external`/`board` → personal; group `plumbing`/`resources`/
   `agent`/`memory`/`monitoring` → core; group `face` → core mechanism,
   personal by instance; `status: disabled` → dead-candidate;
   `status: optional` → undecided. **The rule table is a starting point;
   oss-3 owns the verdicts.**
7. Write `docs/work-board/oss-inventory.md` with a generated-by header, the
   date, the counts, the table, the orphans, and the rule table.

**Check.**
```
scripts/oss-inventory > /tmp/inv.md && diff -q /tmp/inv.md docs/work-board/oss-inventory.md
```
exits 0 (the committed file is what the script produces), and:
```
grep -c '^| ' docs/work-board/oss-inventory.md
```
is ≥ 73 (one row per spec, or more), and the orphan section is empty or
lists only known exceptions. `go test ./specs/` still passes.

### oss-3 — dead-code and stale-reference audit (driver: sonnet)

**Goal.** A verdict per candidate, with evidence. "We think it is unused" is
not a verdict; a grep that returns nothing is.

**Files.** new `docs/work-board/oss-dead-audit.md`. No code changes.

**Do.**
1. Read `docs/work-board/oss-inventory.md` (oss-2).
2. For every `status: disabled` / `status: optional` spec, every doc with a
   *superseded / deprecated / legacy* marker (27 under `docs/`), and every
   item in §2.4 of the plan: prove or disprove it is dead.
   - For a service: is it in `docker-compose.yml`? is its unit enabled?
     (`systemctl is-enabled`, read-only) is its binary referenced by any
     script, spec or unit? is it in the running stack?
   - For a doc: is it referenced by another doc, a spec, or a CLAUDE.md?
     does it contradict a current spec?
   - For `reel/`, `sim/`, `bench/`, `test/`, `jarvis-mobile/`, `web/`,
     `integrations/`: is it built, tested, deployed, or referenced?
3. Record for each: **delete / keep / revive / archive**, the evidence (the
   exact grep or command and its result), and the blast radius (which specs,
   scripts, compose services mention it).
4. Propose an archive layout for the incident/one-off docs
   (`docs/archive/<date>-<slug>.md`) rather than deleting them — they are
   the lessons-learned record (§4) and §4 of this plan cites several.
5. Flag anything that is dead **but load-bearing for the prototype** (e.g.
   `wake-queue` is optional yet the switchboard depends on the pattern) —
   those are "keep, with a reason".
6. End with a numbered deletion list, ordered so each deletion is safe on
   its own (no card depends on a later one).

**Check.** `docs/work-board/oss-dead-audit.md` exists; every row in §2.4 of
the plan and every disabled/optional spec appears in it with a verdict and a
quoted command result; `grep -c 'verdict' docs/work-board/oss-dead-audit.md`
is ≥ the number of candidates. No file is deleted by this card.

### oss-4 — personal-data map (driver: sonnet)

**Goal.** Every personal reference in the tree, with the replacement token
for each, so the scrub (oss-8, oss-10) is mechanical and complete.

**Files.** new `docs/work-board/oss-personal-map.md`. No code changes.

**Do.**
1. Generate the hit list mechanically first (do not read 198 files by
   hand): grep the tracked tree for, at minimum —
   `Nathan`, `nathan`, `111.1.2.27`, `111.1.2.200`, `111.1.2.222`,
   `192.168.`, `nathan.homes`, `TempleOfTime`, `ImMakingAJarvis`,
   `HAtoken`, `planekey`, `@gmail.com`, `jarvis-bot`, `opus-bot`,
   `sonnet-bot`, `fable-bot`, `haiku-bot`, `big-brain`, and any entity id
   pattern from `ha/`.
2. Group by **kind**: person, email, network, house device, account/org,
   corpus (notes/prompts), path (`/home/nathan/...`, `/home/agent/...`).
3. For each kind, define the **replacement**: a placeholder token
   (`<owner>`, `<box-ip>`, `<ha-host>`, `<plane-url>`, `<org>`), a config
   key, or "rewrite the sentence". Be specific per kind, not per hit.
4. Mark the **allowlist**: files that legitimately keep a value
   (`config/facts.yaml` → becomes the example with placeholders;
   `docs/work-board/**` → internal plans, not shipped; `notes/**` → never
   shipped). The allowlist is the input to oss-8's gate.
5. Count hits per top-level directory so the scrub effort is visible
   (`docs/` and `specs/` will dominate; `internal/` and `cmd/` should be
   near zero — if they are not, that is a finding).
6. Note the **git-history** question explicitly (fresh repo vs
   `filter-repo`) and hand the trade-offs to oss-9. Do not decide it here.

**Check.** `docs/work-board/oss-personal-map.md` exists with one section per
kind, a replacement token per kind, an explicit allowlist, and a per-directory
hit count that sums to the grep total. Spot-check: `grep -rIl '111\.1\.2\.27'
--exclude-dir=.git --exclude-dir=notes . | wc -l` equals the map's count for
that pattern (57 today).

### oss-1 — the gate (driver: sonnet)

**Goal.** Put G1–G10 to Nathan, get an answer on each, and record it. This
is the card that gates milestones 2–4.

**Files.** new `docs/work-board/oss-gate.md`. No code changes.

**Do.**
1. Read §1 of this plan and the three M0 outputs.
2. Ask Nathan on Discord — **one message per criterion group, not ten**,
   using `jarvis-discord ask` with `-choices` where a binary answer works
   (G1 yes/no, G5 yes/no, G10 yes/no) and a free-form question for the ones
   that need words (G7 the name, G8 the one-sentence promise, G9 governance).
   Longest Bash timeout. Do not batch G7/G8/G9 into a multiple choice.
3. Record each answer **as given**, with the date and the Discord log
   reference. Where an answer is "no" or "not yet", record what would make
   it yes — that becomes a precondition, not a discard.
4. Write `docs/work-board/oss-gate.md`: the ten criteria, the answer, the
   evidence or the precondition, and a final **GO / NO-GO** line with the
   date. NO-GO is a valid outcome and the plan stops there.
5. If GO: post the GO line as a comment on OSS-1
   (`jarvis-board comment --model <model> OSS-1 "gate: GO, <date>"`) and
   Discord-notify with the link.
6. If NO-GO: record what is missing, and do not open any M2/M3 card.

**Check.** `docs/work-board/oss-gate.md` exists with all ten criteria, an
answer per criterion attributed to Nathan, a GO or NO-GO line, and — if GO —
a Plane comment on OSS-1 and a Discord notification carrying the OSS-1 link.

### oss-5 — the product spec (driver: opus)

**Goal.** The "big spec" Nathan asked for: what the product is, in one
document a stranger could read and build against.

**Files.** new `docs/oss-product-spec.md` (this one ships in the public
tree, so it is written clean from the first line — no personal names, no
LAN IPs, no "Jarvis"). Update `specs/` only if it names a service; it
should not.

**Do.**
1. §1 **The promise** — one sentence, approved by Nathan (G8). Then a
   paragraph and a five-minute demo script.
2. §2 **The model** — the five layers (§3.1 of the plan) with the kernel
   line drawn, and the rule: *if a new feature belongs in the kernel, the
   design is wrong*.
3. §3 **The kernel** — the queue, the scheduler, the slots, the buses,
   wait/wake, the capability catalog, the spec discipline, the facts, the
   loop, the ledger. For each: what it does, the contract a plugin sees,
   and what a stranger must configure.
4. §4 **Slots and nodes** — the lease model, node join, stranded-job
   requeue, CPU-only degradation. Concrete enough to implement.
5. §5 **Plugins** — the manifest, the topics, the registration, the auth,
   the lifecycle. Reference oss-6's contract; do not restate it.
6. §6 **Faces** — the face interface; dashboard and CLI as defaults;
   voice/mobile/Discord as plugins.
7. §7 **The harness boundary** — what the product exposes to any harness
   (reference oss-7), and the authorization model borrowed from the
   DeepSeek eval ("acts only when asked or when a written rule allows").
8. §8 **Configuration** — `facts.example.yaml`, profiles, secrets, nodes.
   Every value a stranger must set, named, with its placeholder.
9. §9 **Deployment** — the four profiles, the installer, the upgrade path.
10. §10 **What it is not** (§3.6) and the non-goals.
11. §11 **Glossary** — queue, slot, lease, node, driver, lane, face,
    plugin, capability, flow, corr. A stranger's first confusion is
    vocabulary.
12. Write it so it passes the scrub gate on day one: run
    `scripts/oss-scrub-check` (oss-8) against it before opening the PR.

**Check.** `docs/oss-product-spec.md` exists with §1–§11; §1's sentence is
quoted back by Nathan on Discord (posted as a comment on OSS-1);
`scripts/oss-scrub-check docs/oss-product-spec.md` exits 0; the doc contains
no occurrence of `jarvis`, `Nathan`, `111.1.2.` or `nathan.homes`
(`grep -icE 'jarvis|nathan|111\.1\.2\.|nathan\.homes' docs/oss-product-spec.md`
→ 0).

### oss-6 — plugin contract v2 (driver: sonnet)

**Goal.** Replace loopd's private HTTP contract with a plugin contract on
the event bus, matching the framing. Design only — no implementation.

**Files.** new `docs/oss-plugin-contract.md`. Keep
`docs/plugin-contract.md` as the loopd-specific document and say so at its
top (a one-line pointer, which is a docs change, not a service change).

**Do.**
1. Read `docs/plugin-contract.md`, `docs/event-driven.md`,
   `specs/switchboard.md`, `specs/worker.md`, `internal/catalog/catalog.go`
   (the `cap.<name>` routing), `config/capabilities.yaml`, and
   `runtime/plugin/plugin_test.go` (the only plugin code that exists).
2. Define the **plugin manifest**: name, version, kind (capability | face |
   behaviour | house), the queues/topics it consumes, the `cap.*` names it
   provides, the resources it leases, the config keys it reads, the health
   probe, the spec it must ship.
3. Define the **event surface**: which exchanges a plugin may bind
   (`cap.<name>`, `flow.<job>`, `agent.<identity>.inbox`, a new `plugin.*`
   topic), who owns each, and the auth (per-plugin broker credentials,
   least privilege — extend `rabbitmq/remote-user.sh`'s pattern).
4. Define the **lifecycle**: install, enable, start, health, disable,
   remove; what happens to in-flight jobs; how a plugin is supervised
   (compose profile, not a private daemon).
5. Define the **registration**: how a plugin appears in `jarvis-mq caps`
   and in the System map, so a plugin is visible without editing the
   kernel.
6. Define the **isolation rules**: out-of-process only, no in-process
   hooks, no direct store access, no private queues, no private scheduler
   (G3/G4 stated as contract clauses).
7. Say explicitly what loopd's contract keeps: the bearer-token file rules
   (`mode&0o077 != 0` refusal), `/healthz` unauthenticated, the event
   stream. Those are good; generalise them, do not throw them away.
8. List the **kernel changes it implies** (as a numbered list for the M4
   implementation plan) — do not implement any of them.

**Check.** `docs/oss-plugin-contract.md` exists with the manifest schema,
the topic table, the lifecycle, the registration path, the isolation
clauses, and the implied-kernel-changes list. A reviewer can answer "how do
I add a plugin without touching the kernel" from the doc alone.

### oss-7 — the harness boundary / MCP (driver: sonnet)

**Goal.** Turn `docs/deepseek-superagent-eval.md` §5 recommendation (iii)
into a concrete list: what the product exposes so any harness can drive it.

**Files.** new `docs/oss-harness-boundary.md`. No code changes.

**Do.**
1. Read the eval (§4 options, §5 recommendation), `docs/superagent.md`,
   `specs/superagent.md`, `internal/superagent/model.go`, and the specs for
   the services the eval names (vector memory, the capability workers,
   Discord).
2. List every service that is **not** already reachable by a generic
   harness, and for each: the MCP surface it would expose (tools, read vs
   write, auth), the risk, and whether it is core or plugin.
3. Decide the **exclusion list**: what is never exposed (the secrets store,
   the house plugins, the board, the owner's notes) and why. This is the
   privacy filter the eval asked for (option ii's gate).
4. Define the **authorization model** to borrow: "acts only when asked or
   when a written rule allows" — how a harness's tool call is scoped, who
   approves, what is logged (the token ledger).
5. State the **harness-as-driver** decision: `internal/superagent` stays,
   the pivot does not happen, and the falsifiable conditions for revisiting
   (the eval's own list) are carried into the product spec.
6. Note the cost: which services need MCP work, in rough order, as input to
   the M4 plan.

**Check.** `docs/oss-harness-boundary.md` exists with an expose table, an
exclude table with reasons, the authorization model, and the revisit
conditions. `grep -ci 'full pivot' docs/oss-harness-boundary.md` ≥ 1 (the
decision is stated, not implied).

### oss-8 — scrub check, report-only (driver: local)

**Goal.** The machine enforcement of G5. Lands **report-only** so the
backlog is visible without blocking anyone; becomes a hard gate in oss-10.

**Files.**
- new `scripts/oss-scrub-check` (reads the pattern list from
  `config/oss-scrub.yaml`, which oss-4's map supplies).
- new `config/oss-scrub.yaml` — patterns, kinds, allowlist globs.
- new `docs/work-board/oss-scrub-report.md` (generated).
- If it lands as a `cmd/`, add its spec (`restart: manual`). As
  `scripts/` only, no spec is required.

**Do.**
1. Implement: walk the tracked tree (`git ls-files`, excluding `.git`),
   apply the patterns from `config/oss-scrub.yaml`, honour the allowlist,
   and emit `path:line  <kind>  <match>` grouped by kind and directory.
2. **Never print the matched secret values** — print the kind and the
   pattern name only. A scrub tool that leaks is worse than no scrub tool.
3. Exit 0 in report-only mode; print the totals. Add a `--strict` flag that
   exits 1 on any non-allowlisted hit (used by oss-10 and by CI later).
4. Wire it as a **non-blocking** step: a `make`/script target and a note in
   `docs/work-board/`, not yet in `go test ./...` (a failing test would
   block every PR while the tree is dirty).
5. Verify it finds what oss-4 found: its report's per-pattern counts must
   match `docs/work-board/oss-personal-map.md`.

**Check.**
```
scripts/oss-scrub-check --strict > /tmp/scrub.txt; echo $?
```
exits 1 today (the tree is dirty — that is correct), and
```
scripts/oss-scrub-check | tail -20
```
lists every kind from oss-4's map with counts matching the map, and prints
no matched value. A fixture test: `scripts/oss-scrub-check --root
test/fixtures/clean` exits 0 and `--root test/fixtures/dirty` exits 1.

### oss-9 — licence, org and the new name (driver: opus)

**Goal.** Settle §6: the licence text, the contribution model, the
governance, the org, and a **shortlist of names with collision evidence**
for Nathan to pick.

**Files.** new `docs/oss-licence-name.md`. No code changes, no repo created.

**Do.**
1. Read the current `LICENSE` (MIT, "Copyright (c) 2026
   ImMakingAJarvis") and `reel/LICENSE` (the nested module's — note the
   conflict risk).
2. Recommend the licence for the kernel and for plugins/examples; draft the
   `NOTICE`, `CODE_OF_CONDUCT.md`, `SECURITY.md` and the README's
   no-warranty paragraph as text in the doc (not as files — they land with
   the public repo).
3. Recommend DCO over CLA, with the reason, and draft the `Signed-off-by`
   convention.
4. Draft the governance: who merges, who triages, how a plugin is accepted,
   where issues live, what "maintained" means.
5. **The name.** Run a collision check for each candidate: GitHub org and
   repo name availability, npm, PyPI, crates.io, and a web/trademark
   search. Record the evidence per candidate. Hard exclusions: anything
   containing "jarvis", "jar", or an Iron-Man/Marvel reference.
6. Present **5–8 candidates** in a table with the collision evidence and a
   one-line fit rationale, grouped by the directions in §6 of the plan.
   Do not pick one.
7. Put the **git-history question** to Nathan with the trade-offs: fresh
   repo with one initial commit (clean, loses blame) vs `git filter-repo`
   (keeps blame, force-push, everyone re-clones). Recommend the fresh repo
   and say why.
8. Ask Nathan on Discord (`jarvis-discord ask`, longest timeout) for: the
   name, the org name, the history decision, and the licence confirmation.
   Record the answers in the doc.
9. Note the rename cost for later: 51 `cmd/` packages, ~673 files mention
   "jarvis", 73 specs, the binary names, the compose service names, the
   systemd units. Do not plan the rename here — size it.

**Check.** `docs/oss-licence-name.md` exists with the licence recommendation,
the contribution model, the governance draft, ≥5 name candidates each with
collision evidence, the history recommendation, and Nathan's recorded
answers. No candidate contains "jarvis" or "jar"
(`grep -iE '^\| *[a-z]*jar' docs/oss-licence-name.md` → no match).

### oss-10 — scrub procedure + dry run (driver: local)

**Goal.** The written procedure that takes the tree from dirty to clean, and
a **dry run** that proves it works — without committing the result.

**Files.**
- new `docs/oss-scrub-procedure.md`.
- extended `scripts/oss-scrub-check` (the `--strict` path becomes the
  procedure's verification step).
- a dry-run report at `docs/work-board/oss-scrub-dryrun.md`.
- **no scrubbed tree is committed.** The dry run runs on a branch or in a
  temp clone and is discarded.

**Do.**
1. Write the procedure from oss-4's map and oss-8's patterns, in order:
   config → specs → docs → scripts → code → compose/systemd → notes →
   history. Each step: what changes, which spec owns it, how it is verified.
2. Define the **placeholder convention** (`<owner>`, `<box-ip>`,
   `<ha-host>`, `<plane-url>`, `<org>`) and the
   `facts.example.yaml` generation step.
3. Define the **rewrite-vs-redact rule**: docs are rewritten (§5.2 rule 4),
   config is parameterised, code reads config.
4. Define the **verification**: `scripts/oss-scrub-check --strict` exits 0;
   `go build ./... && go vet ./... && go test ./...` green;
   `docker compose config -q` green; the quickstart still runs.
5. Run the dry run in a temp clone on a branch: apply the procedure, run
   the verification, record what broke and how long each step took.
6. Report the real numbers: hits fixed per kind, files touched, tests that
   failed, time taken. **This is the input to sizing the M4 implementation
   cards.**
7. Discard the dry run. Do not open a PR with a scrubbed tree — that is M4.

**Check.** `docs/oss-scrub-procedure.md` exists with ordered steps, the
placeholder convention, and the verification commands;
`docs/work-board/oss-scrub-dryrun.md` exists with the dry-run numbers and at
least one recorded breakage-and-fix; the working tree has no scrubbed files
(`git status --porcelain` shows only the two new docs and any script change).

### oss-11 — packaging and install design (driver: sonnet)

**Goal.** Design §7.2 into something an implementer can build: the four
profiles, the installer, the quickstart, the release mechanism.

**Files.** new `docs/oss-packaging.md`. No code changes, no compose edit.

**Do.**
1. Read `docker-compose.yml` (44 services), `systemd/` (27 units),
   `scripts/install_*.sh`, `specs/jarvis-stack.md`,
   `specs/jarvis-deploy-apply.md`, `bootstrap.sh`, `bootstrap.env.example`,
   and the MAC plan's node-join cards (mac-3, mac-5, mac-10).
2. Assign **every** compose service and every systemd unit to a profile
   (`core`, `slots`, `faces`, `plugins`, or `dev-only` which is not
   shipped). A service with no profile is a gap — list it, do not guess.
3. Design `install.sh`: detect docker, detect GPU, detect RAM, write
   `config/facts.local.yaml` from the example, generate the secrets store,
   start the chosen profile, print the dashboard URL. Idempotent,
   re-runnable, `--status`, `--profile`, `--uninstall`.
4. Design the **quickstart** and write it as a stranger would type it:
   clone → install → one job through the queue → see it on the dashboard →
   add a second slot. Time it mentally against the one-hour budget (G2);
   if it does not fit, cut steps, do not add caveats.
5. Design the **release mechanism**: semver tags, images per tag,
   `CHANGELOG.md`, the upgrade path, and what replaces the
   "detached checkout refreshed every 5 minutes" dev loop.
6. Design the **single-module** target: what `reel/` and any other nested
   module become (split out / vendored / dropped — coordinate with oss-3's
   verdict).
7. Design the **docs story**: the specs as the public architecture doc, the
   System map at `/map` as the public page, `go test ./specs/` as the CI
   job that keeps them honest.
8. List the M4 implementation cards this implies, with dependencies, as a
   numbered list at the end (do not write them as cards).

**Check.** `docs/oss-packaging.md` exists with a profile assignment table
covering all 44 compose services and all 27 units (no gaps, `dev-only`
explicitly marked), the installer design, the quickstart as typed commands,
the release mechanism, and the M4 card list. The profile table's row count
equals `docker compose config --services | wc -l` plus the unit count.

---

## 9. Later: implementation cards (not in this plan)

Written down so the shape is visible, **not** carded here. Each becomes a
plan of its own once the gate is GO and the specs above exist:

1. **The rename** — 51 `cmd/` packages, ~673 files, 73 specs, compose
   service names, systemd units, binary names, the deploy tree. Mechanical
   but large; needs a codemod and a `jarvis-impact` pass.
2. **The scrub application** — oss-10's dry run, for real, on a branch,
   with the CI gate flipped to `--strict`.
3. **The public repo** — create the org, the initial import, the licence
   files, the README, the issues templates.
4. **The plugin bus** — oss-6's contract, implemented: the manifest loader,
   the `plugin.*` topics, per-plugin broker credentials, the registration
   into `jarvis-mq caps` and the System map.
5. **The compose profiles** — `config/profiles.yaml`, the compose
   `profiles:` keys, the installer's `--profile`.
6. **Node join, productised** — the MAC plan's mac-3/mac-5/mac-10 as
   product features rather than one Mac.
7. **MCP surfaces** — oss-7's expose list, service by service.
8. **The quickstart rehearsal** — a clean VM, a stranger, timed, recorded.
9. **The deletion pass** — oss-3's list, executed in its safe order.
10. **`TASKS.md` and the doc archive** — the log becomes a log, the
    one-offs move to `docs/archive/<date>-<slug>.md`.

---

## 10. Watch-outs for the local implementer

- **This plan changes no running service.** If a card seems to require a
  compose edit, a unit restart or a binary install, it is an M4 card — stop
  and say so on Discord.
- **The brain is never stopped, restarted or swapped by these cards**
  (invariant 1). Nothing in this plan needs the 4090 free.
- **Do not commit `notes/**`.** Conversation notes go to the working tree
  and are persisted by the notes-only commit, never in a job PR.
- **Do not create the public repo, the org, or any branch outside
  `ImMakingAJarvis`** until oss-9's answers are recorded and Nathan says go.
- **The scrub tools must never print a secret value.** Print the kind and
  the pattern name. A tool that leaks is worse than no tool.
- **Kill by PID**, never by pattern. No `pkill -f` whose pattern could match
  this round's own argv.
- **Specs first.** Any card that adds a `cmd/` package or a compose service
  adds its `specs/<id>.md` in the same PR; `go test ./specs/` fails
  otherwise.
- **Report honestly.** A card whose check did not run is not done: put
  `NOT VERIFIED LIVE: <what, why>` as the first line of the PR body.
- **Links use the LAN address** (`111.1.2.222:8088` for Plane), never
  localhost — in Discord, in PRs, in board comments. (Inside the *public*
  product docs, of course, there are no LAN addresses at all.)
- **Do not read `TASKS.md`.** It is history and too large for the context
  window; oss-3 decides its fate from the inventory, not from a read.