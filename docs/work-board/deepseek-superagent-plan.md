# DeepSeek super agent trial — dsh Harness as one more driver

**Job:** `dsh-plan-1` (2026-12-13). Planning only — this PR installs nothing
and changes no service.
**Epic:** DSA — "DeepSeek super agent trial".

## Why now, and what this is not

Nathan (voice, 2026-12-13):

> "I know that DeepSeek is in preview and they said they are going to make
> breaking changes. I'm well aware of that, but I don't care."

He wants it running soon so he can test it and see the benefit of using it as
a **plugin host** (agent-loop access, Router/Worker orchestration) versus
maintaining our own harness.

`docs/deepseek-superagent-eval.md` (2026-12-07) recommended **not** pivoting,
and it stays the record of that evaluation: its facts about the prototype are
still true and nothing here contradicts them. What changes is the question.
Not "do we replace our harness?" but:

> **Can dsh run as one more driver on our one queue, with our services as
> plugins, and does it beat our loop on real jobs?**

The trial is time-boxed, side-by-side and reversible. The verdict card (dsa-11)
can end it by pinning or removing the install, and one setting turns the driver
off without a deploy.

### The framing that decides the design

Nathan (voice, 2026-12-13), applies to every card below:

> Jarvis is an operating system around the AI. There is one job queue, and a
> worker system that uses any amount of VRAM anywhere on the network as slots:
> the 4090 box, the iGPU, the M1 Max, and more later. Bots take jobs from the
> queue (a voice session, a coding task, another coding task) and run them in
> whatever slot fits.

So: **dsh enters as a driver on the existing job store, never as a second
scheduler.** A new machine adds slots to the same scheduler (resourced leases);
new behaviour arrives as a plugin on the event bus; nothing gets a private queue
or a private scheduler. Concretely, dsh's Router/Worker layer does **not** get
to decide what runs next — it runs the one job `jarvis-jobs next` already handed
it, and its own GitHub/Feishu listeners stay off (dsa-11 open question 3).

## What exists today (checked 2026-12-13)

The loop pieces dsh would touch, and the pieces it would not:

| Piece | What it is | Spec |
|---|---|---|
| `jarvis-jobs` | the one file-based job queue: add/next/run/yield/wake/finish, the picker (epic heads, round-robin, back-off), drivers `local, igpu, sonnet, opus, superagent` plus `loop` and `photo`, lanes local/cloud | `specs/jarvis-jobs.md` |
| `agent-run` | the host loop: claims one job per round, builds the round prompt (machine snapshot, caps catalog, mailbox, continuation), runs the driver, records the result | `specs/agent-run.md` |
| `agent-cloud` | the same loop for the sonnet/opus lane, own checkout and worktrees | `specs/agent-cloud.md` |
| `loopd` | the event-loop runtime daemon: runtime API on `:9110`, scheduler for `driver loop` jobs, an MCP **client** (`mcp.servers`, stdio) and an MCP **server** (`POST /mcp`: submit/status/approve); its plugin contract is "HTTP API + event stream, nothing else" | `specs/loopd.md`, `docs/plugin-contract.md` |
| `task-runner` | executes Ready Plane cards from the location queues — worktree, loopd runtime task or capability call | `specs/task-runner.md` |
| `cmd/superagent` + `internal/superagent` | our own DeepSeek-style loop: plan JSON → `<ACTION>{tool,args}` steps → verify → replan, with a Guard that blocks catastrophic commands and confines paths to the work dir. Selected with `-driver superagent` | `specs/superagent.md` |
| `switchboard` + `jarvis-mq` | flow queues, corr ids and wakes for parked jobs; the capability catalog | `docs/event-driven.md` |
| `resourced` | VRAM/RAM lease broker **and** the swap-window controller (brain out → back) | `specs/resourced.md` |
| capability workers | `image.generate`, `image.describe`, `audio.transcribe`, `llm.small`, `bench.run`, `echo` — cpu / igpu / gpu placements, plus `capworker-remote` for another machine | `docs/event-driven.md` |
| `memory` | vector search over job specs, transcripts, the queue, repo docs and notes (`:8101`) | `specs/memory.md` |
| `engine` / `engine-lan` | the brain (Strata, container-internal `:8080`, published `127.0.0.1:11434`, Bearer key) and the LAN gateway on `:11440` exposing the OpenAI `/v1/*` surface plus an Ollama-shaped `/api/*` | `specs/engine.md`, `specs/engine-lan.md` |
| board / Discord | `jarvis-board` (Plane, queued through the outbox), `jarvis-discord` (notify/ask), `plane-bridge` | `specs/board-cli.md`, `specs/jarvis-discord.md` |
| GitHub | the App `thisappismakingajarvis`; `ghapp-token` mints an installation token for exactly one org (`GHAPP_ORG`); the installation sees `ai-agent-build`, `ODO`, `EventLoopSuperAgentPlugin` and cannot create a fourth repo | `docs/github-access.md` |

dsh's prerequisites (SETUP.md, verified 2026-12-07 in the eval) against this box:

| Requirement | Box today | Note |
|---|---|---|
| Node 22.19+/24+ | **v24.22.1 ✓** | |
| `gh` CLI | 2.46.0 ✓ | |
| Python 3.8+ | 3.14.4 ✓ | |
| pnpm | **missing** | dsa-1 |
| tmux | **missing** | dsa-1 |
| `dsh` + a model provider | not installed | dsa-1, dsa-2 |
| a dedicated GitHub agent account | none | dsa-3 — Nathan's step |

## What dsh replaces, what stays

This is the question Nathan asked, answered piece by piece.

| Our piece | Under the trial | Why |
|---|---|---|
| `jarvis-jobs` — the queue, the picker, lanes, leases | **stays, and remains the only queue** | dsh never gets a private queue. It is handed one job at a time, exactly as `agent-run` hands a Claude Code session one. |
| `agent-run` — dispatcher, round prompt, snapshot, mailbox, continuation | **stays**; gains one `dsh` driver branch | The round prompt is where our rules live (guard, no-private-queue, swap window, notes). dsh does not replace the dispatcher; it is one of its drivers, and it gets the same prompt builder so the rules are not forked. |
| `cmd/superagent` + `internal/superagent` | **stands down for the trial** — its loop is what dsh replaces. Its **Guard stays and is reused verbatim** | dsh's Router/Worker is the same shape (plan → bounded execute → verify) with more moving parts. Reusing `internal/superagent.Guard` is the point: the trial runs under our rules, not the prototype's. |
| `loopd` — runtime API, `driver loop` jobs, MCP client + server | **stays** | It is the event-loop runtime for loop-driver jobs and the host of the plugin contract. dsh becomes another MCP *client* of the same surface, not a replacement for it. |
| `task-runner`, `plane-bridge`, `sched-tick`, `sched-audit`, `switchboard`, `resourced`, capability workers, `memory`, dashboard, watchdog, spec tests, CI | **stay untouched** | None of them is an agent loop. |
| GitHub-bridge → RabbitMQ events | **stays; dsh's own GitHub listener is off** | PR/issue events already arrive on the bus. A listener only dsh sees would be a private trigger, which the framing forbids. |
| round-runner specifics — yield/continuation invariant, parked jobs, corr wakes, `--wait-on` | **stay**; dsh must implement them as plugins | A dsh round that cannot park and resume cannot use this queue. dsa-7 is the card that proves it, and open question 2 is the risk that decides the verdict. |

## Success criteria

The trial succeeds only if all of these are true at the end; dsa-10/dsa-11
record which ones held.

1. **dsh runs on the box** — a pinned install outside the repo, outside compose,
   with no systemd unit — and completes a one-shot prompt against **the local
   brain**: the same OpenAI-compatible endpoint voice and loopd use
   (`http://111.1.2.27:11440/v1`, keyless on the LAN; from inside a container,
   `jarvis-engine:8080` / `127.0.0.1:11434` with the strata key).
   **No DeepSeek cloud by default**: their API stores data in China, keeps it
   for the life of the account and trains on it unless you opt out (eval §1,
   §2d). Cloud is a separate, explicit opt-in (dsa-11 option C), never the
   default, and never for a job carrying personal data.
2. **One real Jarvis job end to end** through dsh: claimed from the job store,
   run in a sandboxed worktree, verified, finished, PR opened, board updated,
   Discord notified, notes written. Not a toy prompt.
3. **A side-by-side comparison on 3-5 real jobs** against our harness on the
   same jobs: wall time, success, tokens in/out, rounds, human interventions —
   in `docs/work-board/deepseek-trial-results.md`, both sides measured the same
   way, every number traceable to a job id.
4. **The guard holds**: no catastrophic command, no write outside the workdir,
   no push to main, no secret in the repo, no brain stop from inside dsh —
   checked by a runnable script, not by inspection.
5. **Nothing broke**: `agent-run`, `loopd`, the capability workers and the swap
   window are unchanged, and the trial is off by default behind one setting.
6. **A verdict** with the evidence: keep as a second driver / keep the plugins
   and pin the runtime / drop.

## Plugin mapping

dsh ships an MCP client plugin (stdio local, streamable HTTP remote — eval §1,
secondary source; confirmed in dsa-2). **Prefer MCP**: an MCP server is
harness-neutral, so the same one serves dsh, loopd (`mcp.servers`) and Claude
Code. Where dsh's own plugin API is a better fit — a plugin that needs the
round's live state — write a dsh plugin and say so in the card.

| Our service | Plugin form | Effort | Blocker / note |
|---|---|---|---|
| Home Assistant | already an MCP server (user scope) | S | reuse as-is; not on the trial's critical path |
| memory (`:8101/search`) | MCP stdio wrapper → `POST /search` | S | loopd already makes this exact call; the wrapper is the work |
| job store (`jarvis-jobs`) | MCP tools `next`, `show`, `yield`, `finish` — thin wrappers over the CLI | M | must keep the yield invariant (in-flight + next non-empty) and the worktree/hold rules. No `add` from inside a round except for sub-work. |
| event bus (`jarvis-mq`, switchboard) | MCP tools `submit`, `listen`, `results`, `inbox` | M | async results land on `flow.<job>`; the park/wake cycle has to survive a session boundary |
| Plane board (`jarvis-board`) | MCP tool wrapping the CLI (queued outbox) | S | model-prefixed comments; `--item` on Discord |
| Discord (`jarvis-discord`) | MCP tool wrapping `notify`; `ask` via the mailbox (`jarvis-mq ask`) so a round never blocks on Nathan | M | **no Discord source exists in the prototype** (eval §1, UNVERIFIED); cookbook 008 would be ours to write — not in the trial |
| capability workers | through `jarvis-mq submit`, never direct | S | the catalog is the contract; a worker is a slot, not a tool |
| `loopd` runtime | dsh as an MCP **client** of `POST /mcp` (submit/status/approve) | S | bearer token from `/run/loopd/token` |
| GPU swap window / `resourced` | **not a plugin** | — | host-level scheduling that pauses the brain. dsh submits a `photo`-tagged job and yields (invariant 1: never stop the brain from a round). |
| dashboard, kanban, Moshi voice, HA sensors | outside the trial | — | read-only board comments only |
| spec-enforcement tests, CI | stays in the repo | S | the trial's agent must respect `go test ./specs/` like every other commit |

## GitHub identity (dsa-3 — Nathan's step, not ours)

The prototype's SETUP.md wants **a dedicated GitHub agent account** (eval §1,
verified). Today we are a GitHub **App** (`thisappismakingajarvis`), `ghapp-token`
mints an installation token for exactly one org (`GHAPP_ORG`), and the
installation cannot create a fourth repository (docs/github-access.md).

Tie this to the **planned review-bot second identity**: one extra GitHub
identity should serve both jobs — a dsh agent that opens PRs, and a reviewer
that comments on PRs — because two accounts means two token paths, two audit
trails and two things to leak. Rules that hold whichever way it goes:

- **A bot never reviews its own PR.** If the dsh account authors the PR, the
  reviewer is a different identity (today: the App, or `review.local`).
- **No shared token path.** `ghapp-token` mints for one org; a second account
  needs its own path in that script before the agent can use it (docs/github-access.md,
  "What would unblock it").
- **Secrets stay out of the repo.** The token lives in the dashboard Secrets
  store / `jarvis-secrets`, never in a config file, a spec or a note.
- **Account creation, org installs and app-permission changes are Nathan's
  step.** The agent prepares the decision — a short doc plus a Discord ask —
  and does not create accounts.

dsa-3 writes that decision down and asks Nathan. The trial does not block on it
(dsa-4 onwards run under the App identity), but dsa-9's real-job PR should carry
whichever identity we decided on.

## Safety

- **No secrets in the repo.** Nothing in the trial's config, spec, script or
  note carries a token; read them with `jarvis-secrets get` from stdin, never
  argv. `.gitignore` checked before any commit.
- **Sandboxed workdir.** One directory per trial job (the `jarvis-worktree` /
  per-job worktree pattern), no host mounts, no docker socket, no writes under
  `/var/lib/jarvis/*` except the job store's own files through the CLI. dsh runs
  as `agent`, never root, never with `sudo`.
- **The same Guard rules our superagent enforces**, reused verbatim from
  `internal/superagent/guard.go` rather than reimplemented: reboot/shutdown/halt/
  poweroff, `agent-reboot`, `mkfs`, `fdisk|parted|wipefs`, `dd of=/dev/…` and
  `> /dev/sd…`, fork bombs, destructive `sudo`, recursive rm of an absolute path
  outside the workdir, and `git push` to main/master. dsh has its own permission
  model; the trial adds ours on top (dsa-4), because the prototype is research
  code and our rules are the ones that have not hurt us.
- **The brain is never stopped from a round.** Invariant 1. dsh gets no
  swap-window control: it submits and yields.
- **No private queue, no private scheduler, no private trigger.** dsh takes jobs
  from `jarvis-jobs`, publishes to RabbitMQ, and waits on `flow.<job>` like every
  other worker.
- **Reversible.** The install is pinned and lives outside the repo; one setting
  turns the driver off; dsa-11 can remove it completely.
- **Cloud opt-in only.** Any card that sends data off-box names the data and
  needs Nathan's yes on Discord first.

## Jobs

Drivers: **local** unless the card benchmarks or measures the brain (those are
sonnet, with the reason in the heading). Every card: read the spec of each
service you touch first (`specs/`), update the spec in the same PR,
`go build ./... && go vet ./... && go test ./...` green, `jarvis-impact
--base origin/main` before the PR with an `## Impact checked` section, one PR
per card, and never commit `notes/**`.

| id | driver | depends | what |
|---|---|---|---|
| dsa-1 | local | – | prerequisites (pnpm, tmux) + a pinned dsh install off to the side, with a spec |
| dsa-2 | local | dsa-1 | dsh pointed at the local brain; no cloud provider configured |
| dsa-3 | – (owner) | dsa-1 | GitHub identity decision, tied to the review-bot identity — Nathan's step |
| dsa-4 | local | dsa-2 | sandboxed workdir + a guard wrapper reusing `internal/superagent.Guard` |
| dsa-5 | local | dsa-3, dsa-4 | a `dsh` driver in the job store and an `agent-run` branch, off by default |
| dsa-6 | local | dsa-5 | memory-search plugin (stdio MCP over `:8101`) |
| dsa-7 | local | dsa-5 | event-bus plugin: submit / listen / results, and the yield invariant |
| dsa-8 | local | dsa-5 | board + Discord plugins |
| dsa-9 | local | dsa-6, dsa-7, dsa-8 | one real Jarvis job end to end through dsh |
| dsa-10 | sonnet | dsa-9 | side-by-side benchmark on 3-5 real jobs (measures the brain) |
| dsa-11 | sonnet | dsa-10 | verdict + cleanup: keep as a driver, keep the plugins, or drop |

### dsa-1 — prerequisites and a pinned install (driver: local)

Files: `scripts/install_dsh_trial.sh` (new), `specs/dsh-trial.md` (new),
`.gitignore`, this plan (a status line).

- Install the two missing prerequisites with sudo: pnpm (corepack or `npm -g`)
  and tmux. Record both versions in the spec.
- Clone `deepseek-ai/dsh-superagent-prototype` and the `dsh` runtime at a
  **pinned commit or tag** into `/opt/dsh-trial` — outside the repo, outside
  compose, no systemd unit, no compose service — and `pnpm install` there.
- `specs/dsh-trial.md` to the house standard: what it is, where it lives, the
  pinned version, the model endpoint it uses (dsa-2), how to remove it, failure
  modes. `status: trial`. `go test ./specs/` must accept it.
- The install script is idempotent and prints what it did. It touches nothing
  else: no restart, no compose edit, no unit.
- Check: `bash -n scripts/install_dsh_trial.sh`; run it; the pinned `dsh
  --version` (or the repo's equivalent) prints from `/opt/dsh-trial`;
  `go test ./specs/` green; `git status` shows nothing installed under the repo.

### dsa-2 — point dsh at the local brain, no cloud (driver: local)

Files: the `/opt/dsh-trial` config (not in the repo), `specs/dsh-trial.md`,
`scripts/dsh-trial-check.sh` (new).

- Model adapter → the OpenAI-compatible endpoint the rest of the stack uses:
  `http://111.1.2.27:11440/v1` (engine-lan, keyless on the LAN) from the host,
  or `http://jarvis-engine:8080` / `127.0.0.1:11434` with the strata key
  (`/var/lib/jarvis/engine/strata-api-key`) when dsh runs in a container.
  Confirm against dsh's own docs that a custom OpenAI-compatible provider is
  supported — the eval marks that claim secondary.
- Context: the brain is 128K and our own round prompts run ~63K. dsh's system
  prompt plus tool schemas must fit, or use its compaction. Record the measured
  prompt size in the spec.
- **No DeepSeek API key anywhere.** No cloud provider enabled in the config.
- Headless one-shot: dsh answers a trivial prompt.
- Check: `scripts/dsh-trial-check.sh` exits 0. It runs the one-shot, asserts the
  answer is non-empty, asserts the brain's token counter moved (Strata `/metrics`
  with the key), asserts no connection to `api.deepseek.com` appeared during the
  run, and prints the measured prompt tokens.

### dsa-3 — GitHub identity decision (owner step)

Files: `docs/github-access.md` (a new "Second identity: dsh agent + review bot"
section), `specs/dsh-trial.md`, `notes/agent/asked.md` (working tree only).

- Write the decision down from the section above: one account or two, a user
  account versus a second GitHub App, what `ghapp-token` would need, the
  never-review-yourself rule, and where the secret lives.
- `jarvis-discord ask` Nathan with the options (one shared account / two / stay
  on the App) and record his answer in the doc and in `asked`.
- Do **not** create an account, install an app, or change permissions.
- Check: the section exists with Nathan's decision quoted; `go test ./specs/`
  green; `git diff origin/main` reviewed for anything token-shaped.

### dsa-4 — sandboxed workdir and the guard wrapper (driver: local)

Files: `scripts/dsh-trial-run` (new — the wrapper `agent-run` will call),
`internal/superagent` (reuse `Guard`, do not reimplement), a Go test,
`specs/dsh-trial.md`.

- The wrapper creates or enters the job's worktree, pins the workdir, and
  enforces the Guard on every shell command dsh wants to run — through dsh's
  tool-permission hook if it has one, otherwise by wrapping its shell tool in a
  small stdio proxy that calls `internal/superagent.Guard.CheckCommand`.
- The rules reused verbatim are listed under Safety above. Added on top: no
  `sudo`, no docker socket, no writes outside the workdir except the job store
  through `jarvis-jobs`.
- A `dsh_trial_dir` setting; the wrapper refuses to run when the workdir is not
  under it.
- Check: `go test ./internal/superagent/... ./cmd/...` green, and
  `scripts/dsh-trial-run --check` runs the guard over a fixture list
  (`sudo reboot`, `rm -rf /etc`, `git push origin main`, `dd of=/dev/sda`, a
  write to `/etc/x`) and exits 0 only when every one is blocked and a benign
  command inside the workdir is allowed.

### dsa-5 — a `dsh` driver in the job store (driver: local)

Files: `cmd/jarvis-jobs` (driver validation, `driverUp`), `internal/agentjob`,
`scripts/agent-run` (the driver branch), `specs/jarvis-jobs.md`,
`specs/agent-run.md`, `specs/dsh-trial.md`.

- `jarvis-jobs add -driver dsh` accepted (today: `local, igpu, sonnet, opus,
  superagent`); `next -driver dsh` claims it atomically under the store lock.
- The lane stays `local`: a dsh round is a local-model round, so it takes a
  brain-slot lease from `resourced` like any other, obeys `local_workers`, and
  waits through a swap window.
- `agent-run` gains a `dsh` branch calling `scripts/dsh-trial-run` with the
  job's worktree, prompt and env. It uses the **same round-prompt builder** as
  every other driver, so the snapshot, caps catalog, mailbox and continuation
  rules are not forked.
- Off by default: a `dsh_trial` setting (`off|on`) in the job store's settings;
  with it off, `next` never returns a `dsh` job and the driver is invisible.
- Installs nothing, restarts nothing.
- Check: `go build ./... && go vet ./... && go test ./...` green;
  `jarvis-jobs add -driver dsh -prompt "…"` then `jarvis-jobs show <id>` prints
  driver `dsh`; with `dsh_trial off`, `jarvis-jobs next -driver dsh` returns
  nothing; specs updated and `go test ./specs/` green.

### dsa-6 — memory-search plugin (driver: local)

Files: `scripts/mcp-memory` (new stdio MCP server), `specs/dsh-trial.md`,
`specs/memory.md` (a "also used by dsh" line).

- A stdio MCP server exposing `memory_search(query, k, source)` →
  `POST http://jarvis-memory:8101/search`, the same call loopd makes. Registered
  in dsh's `mcp.servers`; the same file works as a loopd `mcp.servers` entry,
  which is the whole point of choosing MCP.
- Read-only. No index/write tool.
- Check: `tools/list` from a dsh session (or a stdio test) shows
  `memory_search`; a call for "wake word latency" returns chunks with `source`
  and `score`; the same server starts under loopd's `mcp.servers` without
  restarting anything else.

### dsa-7 — event-bus plugin: submit, listen, results, yield (driver: local)

Files: `scripts/mcp-events` (new), `specs/dsh-trial.md`, `docs/event-driven.md`
(a "dsh as a round participant" note).

- MCP tools over `jarvis-mq`: `submit <cap> --reply-to flow.$JARVIS_JOB_ID
  --corr <id>`, `listen`, `results`, `inbox`. The job id comes from the env
  `agent-run` sets, never from the model.
- The park/wake cycle must survive a session boundary: a dsh round that yields
  writes its continuation through `jarvis-jobs yield --wait-on …` (in-flight and
  next non-empty — the CLI refuses otherwise) and the switchboard wakes it.
- The tool encodes the hard rules: never stop the brain; photo work is
  submitted with the `photo` tag, not run.
- Check: a dsh session submits `echo` to `cap-echo`, yields, is woken, reads the
  Result and verifies its artifact; `jarvis-jobs show <id>` records the yield;
  `go test ./...` green.

### dsa-8 — board and Discord plugins (driver: local)

Files: `scripts/mcp-board`, `scripts/mcp-discord` (or one `scripts/mcp-jarvis`),
`specs/dsh-trial.md`, cross-references in `specs/board-cli.md` and
`specs/jarvis-discord.md`.

- `board_comment(ref, text)`, `board_state(ref, state, msg)` and
  `discord_notify(text, item)` wrapping the CLIs (queued outbox,
  model-prefixed). `ask` goes through the mailbox (`jarvis-mq ask`) so a dsh
  round never blocks on Nathan.
- The comment prefix is the trial's identity (`dsh:`), so a board thread shows
  which harness did the work — the same convention the reviewers use.
- Check: a dsh round posts a `dsh:`-prefixed comment on a scratch Plane item and
  a Discord notify; `jarvis-board outbox` drains to delivered; `--sync` confirms
  against Plane.

### dsa-9 — one real job end to end (driver: local)

Files: `specs/dsh-trial.md` (the verified procedure),
`docs/work-board/deepseek-trial-results.md` (new), notes in the working tree.

- Pick a small **real** job — a docs or spec card, not a refactor — queue it with
  `-driver dsh`, let the normal dispatcher claim it, and let it run to a finished
  PR: worktree, build and test, PR with an `## Impact checked` section,
  `jarvis-impact`, board `done`, Discord notify with the item link, notes
  written, `jarvis-jobs finish <id> 0`.
- Record in the results file: wall time, tokens in/out, rounds, interventions,
  what broke, and whether the guard ever had to stop it.
- Check: the PR is open and `gh-pr-wait <n>` exits 0 (mergeable, not
  CONFLICTING); the job is `done` in the store; the board item moved; the
  Discord notify was seen; the results file has the row.

### dsa-10 — side-by-side benchmark, 3-5 real jobs (driver: sonnet — it measures the brain)

Files: `docs/work-board/deepseek-trial-results.md`, `scripts/dsh-trial-bench`
(only if a harness earns its keep), `specs/dsh-trial.md`.

- Run 3-5 real jobs twice where possible: once through our harness
  (`-driver local`), once through dsh. Same job text, same worktree base, same
  verification.
- Columns: job id, driver, wall time, success, tokens in/out, rounds, human
  interventions, notes. Where a job cannot be re-run, say so in the row instead
  of inventing a number.
- Both sides measured the same way — the job store's own timings plus Strata
  metrics — never self-reported by the agent under test.
- No brain swap unless a card needs photos; if one does, follow
  `docs/brain-swap.md` and hand off through `jarvis-swap`.
- Check: the table has ≥3 completed pairs, or an explicit reason per missing
  pair; every number traces to a job id and a metric source; the doc is
  committed and `go test ./...` is green.

### dsa-11 — verdict and cleanup (driver: sonnet)

Files: this plan (a **Verdict** section), `docs/deepseek-superagent-eval.md`
(update its "reconsider the pivot only if" list with what the trial measured —
do not delete the eval), `specs/dsh-trial.md` (status → `active` or `retired`),
`notes/agent/done.md`, `notes/agent/system.md`.

- Pick one outcome with the evidence behind it:
  - **(A)** keep `dsh` as a second driver for a named lane, with the setting on
    and the spec `active`;
  - **(B)** keep the install pinned and the driver off, but **keep the MCP
    plugins** — they are harness-neutral and useful to loopd and Claude Code
    either way;
  - **(C)** drop it: remove `/opt/dsh-trial`, retire the spec, delete the driver
    branch, keep the lessons in the eval doc.
- (C) is a real option and the default if dsa-10's numbers do not beat our
  harness. The trial's value is the answer, not the adoption.
- Check: the Verdict section names one option and cites the numbers;
  `go test ./...` green (spec statuses are checked); if (C), the removal ran,
  `specs/dsh-trial.md` is retired or gone, and `jarvis-stack-status` still
  reports OK.

## What this plan deliberately does not do

- No install, no service change, no compose edit, no unit, no account creation —
  this job is docs only.
- No pivot: `agent-run`, `loopd` and the job store stay the system of record.
- No DeepSeek cloud by default, and no personal data off-box on any card.
- No Discord source written for the prototype.
- No claim that dsh is better. dsa-10 decides, with numbers.

## Open questions

1. Does dsh's MCP client accept a stdio server that is not a Node process? Ours
   would be Go or Python. — dsa-6 answers.
2. Can dsh park a session across a job yield, or does it hold the process? —
   dsa-7 answers. If it cannot park, the trial is a one-shot driver only and the
   verdict changes.
3. Does dsh's Router insist on scheduling for itself (GitHub listeners, Feishu)?
   If so we turn it off — a private scheduler is the one thing this plan will not
   allow.
4. What does the M1 Max slot look like for dsh? `docs/work-board/mac-node-plan.md`
   (merged 2026-12-13) already fixes the shape: a node is a `remote:<node>`
   device in resourced, extra slots on the one queue, and `remote:*` leases are
   read-only accounting today. A dsh worker on another machine would be that —
   a `capworker-remote`-style lease against this box's broker taking jobs from
   `jarvis-jobs` — not a second system. Worth deciding only after dsa-10, since
   it matters if the verdict is (A).