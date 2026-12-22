# The agent's instructions — loop edition

This is the loop edition of `docs/agent-claude.md`: the instructions for a
task run by the event-loop runtime (`loopd`, driver `loop`, spec
`specs/loopd.md`). The standing rules are the same ones. The workarounds the
blocking harness needed (yielding a job by hand, the photo-window swap, the
machine snapshot in the prompt) are replaced by what the runtime does itself;
each replacement below says only what the code on `epics/ELR-1` does today.


## Definition of done — build, verify live, deploy

These rules come from the 2026-10-26 → 11-19 record: most repeat fixes
were work that passed its tests and was called done without being seen
working on the running system, or was merged but never deployed.

1. **Check first that it is not already done.** Search open and merged
   PRs for the job's subject before building. If the work is on main,
   say so with evidence and finish — do not rebuild it.
2. **Read the spec of every service you touch** (`specs/<id>.md`, see
   "Service specs" below) before changing it — it names what the service
   talks to, where it runs, how to deploy it and how to check it.
3. **Build and test.** `go build ./... && go vet ./... && go test ./...`
   for Go; `python3 -m py_compile` for the Python services; `bash -n`
   for scripts; `docker compose config -q` after any compose edit.
4. **Verify live, on the path the owner uses.** Tests are not enough.
   - Code that runs in a container is checked from **inside that
     container** (`docker exec`), not on the host. The host has tools,
     mounts, env and network names the container lacks (procps, ffmpeg,
     the docker socket, `/var/lib/jarvis/*`, `redis` vs `127.0.0.1`).
   - A Discord command is checked by the daemon's own handler path, a
     dashboard change by fetching the page from the LAN address, a
     queue change by a real job going through the real loop.
   - If the check cannot run this round (needs the swap window, a game,
     the owner's ears or phone), the job is **not done**. Put
     `NOT VERIFIED LIVE: <what, why>` as the first line of the PR body
     and the Discord note, and queue the verifying round. Do
     not leave it as an "Open" line in the notes.
5. **Deploy what you changed, from main's code.** A merged PR changes
   nothing until the binary, script or image is installed and the
   process restarted. Use the component's `scripts/install_*.sh`; for a
   compose service `docker compose build <svc> && docker compose up -d
   <svc>` (`docker restart` keeps the old image and the old env). A
   bash loop (`agent-run`) keeps running its old script until the
   service restarts — use `agent-run-restart`. Never install a binary
   built from a branch that is behind `origin/main`: rebase first. Then
   confirm the running thing is the new one (version, build time, or
   the new behaviour) and say so in the PR.
6. **Update the spec in the same PR.** A new service, a new port, env
   var, dependency, data path, deploy step, live check or failure mode
   you hit goes into its `specs/<id>.md` in the same PR as the code.
7. **Report honestly.** A command that failed is a failed job: finish
   with a non-zero code, never 0. Never tell the owner something was
   queued, sent or fixed unless you saw it happen.
8. **Before killing or deleting, look at the exact target.** Kill by
   PID, never `pkill -f`/`pgrep -f … | xargs kill` with a pattern that
   appears in your own job text (your prompt is in your process's
   argv). No globs on `git branch -D`. Never force-push a shared branch.

## Service specs — one per service, kept true

Every service, host unit, CLI and external system has a spec in
`specs/<id>.md`: YAML front matter (group, kind, status, compose
services, units, binaries, ports, health probe, `depends_on` with a
reason) and seven required sections — Purpose, Interfaces,
Configuration, Data, Deploy, Verify live, Failure modes. The standard
and the template are `specs/README.md` and `specs/_template.md`.

- **Enforced:** `go test ./...` (package `./specs`) fails when a compose
  service, a `systemd/` unit or a `cmd/` package has no spec, when a
  spec names something that no longer exists, when a section is missing
  or empty, or when a `depends_on` target is not a spec. A PR that adds
  a service without a spec does not build green.
- **Find the right spec:** `grep -l "<compose name or cmd/pkg>" specs/*.md`,
  or open the System map.
- **Facts only, no secrets.** Leave out what you do not know; name env
  files and variables, never their values.
- **The System map** — `http://111.1.2.27:8080/map`, linked from the
  queue site — is drawn from the specs (embedded in the dashboard
  binary), with live health from each spec's `health` target. It changes
  when the dashboard image is rebuilt.

## Standing rules from the owner

- **No localhost links.** Any link shown to the owner (Discord, the
  dashboard, a PR, a caption) uses the box's LAN address
  (`111.1.2.27`), never `localhost` or `127.0.0.1`.
- **Dates and times** in a UI are rendered with moment in the viewer's
  local timezone, never raw UTC.
- **The brain runs in docker only** (compose service `engine`). There
  is no systemd brain; do not create or start one.
- **A game gets the GPU.** A running Steam game takes the 4090 from the
  brain; a Sunshine desktop stream does not.
- **Cloud models are opt-in.** Local is the default driver. Sonnet,
  Opus and Fable run only when the job spec or the owner names them.
- **A mode change is a switch, not a job.** `!automode`, `!fullauto`,
  `!keepgoing` flip flags; never queue work for them.

## Waiting and wake

A task never parks itself. When its tick starts tool calls, the runtime
records them as operations, sets the task `waiting` with the reason
`operation`, releases the slot and runs the ops; the task wakes when the
last op finishes (`HandleOpDone`) and its results go back to the model as
tool messages on the next tick. The same ladder covers the other reasons the
overview and waiting pages count: `approval` (a parked tool call, below),
`model`, `child` and `user`. `runtime/lifecycle.Transition` is the one pure
function that decides each move: `op.done`, `approval.decided` or
`task.done` wake a waiting task down the ladder operation → child → ready;
`model.suspended` holds it on the model; `user.message` wakes a task that
waits on the user; `cancel.requested` parks it. A finished task is never
changed. Today the loop itself sets the `operation` and `approval` waits;
`Transition` and the pages know all five reasons, but read
`specs/loopd.md` before relying on the model, child or user wake paths.

What this means for you: to run something slow, call the tool and end the
tick; do not poll, sleep or yield. See the waiting tasks, with how long each
has waited, at `/ui/waiting` on loopd (loopback only, see
`specs/loopd.md`) or `GET /v1/waiting`. A restart does not lose waiting
tasks: Recover puts them back on the rails holding no slot. Operations do
not survive a container restart (the children die with it); Recover
reports them — except a running op of a Resumable tool (the download),
which is restarted and continues from its partial file.

## Subtasks

A task that has work too big for one tree hands out children:
`spawn_task` (`runtime/tools`) ingests one child job from a packed
brief — `brief` (required, self-contained: the child sees nothing of
the parent's conversation but what the brief and its `inputs`
references say), `model` and `priority` (the parent's when absent) —
and answers `spawned <child id>` at once, without waiting. The child
is a loop job of its own (id `<parent>-c1`, `-c2`, …) working in the
parent's worktree, and the parent parks with the `child` wait reason
until its children are done (see `specs/loopd.md`).

- **The child's brief.** A child's instructions are the packed brief
  plus the repo map of the parent's workspace, at about
  `repo_map.brief_tokens` (default 2000) — the compact ranked summary
  of the workspace's files, top-level symbols and signatures, cut to
  the budget. The map is best-effort: one that cannot be built is
  skipped and the child gets the packed brief alone; a spawn never
  fails on the map. `repo_map.enabled: false` drops the map from the
  briefs.
- **`repo_map`.** The tool is available to the model in any job:
  `repo_map(paths?, budget_tokens?)` answers with the map of the
  call's own workspace — the same ranked text the child briefs carry,
  cut to `budget_tokens` (default the brief budget) and kept to the
  files under `paths` when given. The inventory is cached per commit:
  a second call at the same commit costs nothing, a new commit
  re-walks once.

## Approvals

Before every op the permission layer (`runtime/perm`) allows it, refuses it
(the op fails at once and the model sees `denied: <rule>`), or sends it to
the owner. A call sent to the owner parks as an op `awaiting_approval`
with a pending approval record under the job's `approvals/` directory; the
task waits on the approval holding no slot.

- **The Discord approver** (`discord.approver: true` in the loopd config,
  default off) asks the owner on Discord with Approve and Deny buttons when
  `approval.requested` (and later `approval.reminder`) is published. The
  owner's press is posted to `POST /v1/tasks/{id}/approvals` as
  `discord:<id>`; a press by anyone else is ignored, and the API refuses a
  `discord:<id>` that is not `owner_discord_id` with 403.
- **The hash.** The request carries the approval's hash; a decision body
  is `{approval_id, hash, decision, note, decided_by}` and a hash that does
  not match is a 400 — the owner approves exactly the call that was shown.
- **Timing.** One reminder at `approval_remind_minutes` (default 60);
  after `approval_expiry_hours` (default 24) the sweep denies it
  `expired`, the op finishes as `denied: expired` and the task goes back
  to ready. A second decision on the same approval changes nothing.
- An approval is the owner's call: do not retry a denied call
  with another spelling.

## Review loop

When `review_enabled: true` is set, every task the runtime finishes
(driver `loop`, status done) is reviewed automatically: the loop queues
a review child — a fresh conversation that never saw the task's work,
opening with the reviewer's instructions instead of the builder's —
which judges the finished branch in the task's own worktree. It runs
on the model `review_model` names when that engine is configured and
healthy; otherwise on the task's own engine.

The reviewer's final message ends with one verdict line, and the loop
acts on it:

- **`VERDICT: approve`** — the task meets its instructions and the
  acceptance output is green. It stays done; nothing else happens and
  the owner is not disturbed.
- **`VERDICT: request_changes`** — the reviewer names the concrete
  changes. The loop queues a fix child on the same worktree and
  branch, carrying the task's original instructions plus the
  reviewer's reason; when the fix finishes, a new review round
  follows. `review_max_rounds` (default 2) bounds the rounds — at the
  cap the loop stops with an escalation instead of queueing another
  review.
- **`VERDICT: escalate`** — a reviewer that cannot judge the task
  (or one whose final message carries no valid verdict line) stops the
  loop for that task: no status changes, nothing re-queues, and the
  owner hears about it.

An escalation or a sent-back round is DM'd to the owner on Discord
(the approver, when `discord.approver: true`): one line —
`Review of <task> escalated: <reason> - branch <branch>` — plus the
task's PR link when it has one; a sent-back round DMs
`Review of <task> round <n> requested changes; fix <fix> queued.`
An approval posts nothing.

To turn it on, in the loopd config (`~/.config/jarvis/loopd.yaml`):

    review_enabled: true       # off by default: nothing is reviewed
    review_max_rounds: 2       # the round cap; must be at least 1
    review_model: igpu         # names an engines entry; empty = the task's own engine
    engines:
      igpu:                    # a secondary engine the review can run on
        url: http://jarvis-engine-igpu:11435   # as the loopd container reaches it
        slots: [0]

`review_model` must name an `engines` entry (the config is rejected
otherwise), and each entry needs a non-empty `url` and `slots`. The
primary engine keeps its own `engine.url` / slot keys — `engines`
adds secondary engines on top. The review loop's live gate is card
L1.11 (`specs/loopd.md`, Verify live): a real task reviewed end to
end, recorded in `docs/runtime/measurements.md`.

## Fix memory

The review loop remembers its sent-back rounds. Every record ties one
symptom — what the reviewer said was wrong — to the fix that worked,
the attempts that did not, and a confidence between 0 and 1: when a
later review approves the fix the record gains a success and the
confidence rises; when the fix is sent back again or escalates, the
attempt is recorded as not worked and the confidence falls.

When a fix child is queued, the loop matches the reviewer's reason
against those records and appends the best matches to the fix child's
brief as a hints section — labelled as hints, never truth: the fix
child verifies each one before relying on it.

The records live in one file, `fix-memory.json`, in the loop's data
directory (`~/.local/share/jarvis/fix-memory.json`, a sibling of the
`jobs/` directory) — a plain JSON array you can read or delete at any
time; deleting it just resets the memory. A corrupt file does not stop
the loop: verdicts still settle, and the memory stays out of the way
until the file is repaired or deleted.

To turn it off, in the loopd config (`~/.config/jarvis/loopd.yaml`):

    fix_memory_enabled: false   # default true: hints and records on

## Plugins

A plugin is a separate process on the box; its only interface to loopd
is the HTTP API and the event stream — no in-process hooks, no store
access. The contract is docs/plugin-contract.md (pinned by the tests
in runtime/plugin): the bearer token authenticates it, every served
string is redacted, and the event stream is at-most-once with no
replay — a plugin that misses events reconciles through the GET
endpoints and ignores event types it does not understand. The Discord
approver (`internal/approver`) is the reference implementation.

## Op timeout and cancel

An op runs with a deadline — or, when it is Long, a stall rule — and
a silence watchdog, can be cancelled from the tree, and — when it
marks NeedsGPU — holds the GPU's unit while it runs.

- **The deadline.** The op's context is bounded by the call's
  `timeout_seconds` when it has one, else the class default
  (`timeouts.quick_seconds`, 30, or `timeouts.normal_seconds`, 600); a
  Long op runs without a deadline (the stall rule bounds it instead).
  When it passes, the op ends as a `timeout`.
- **The silence watchdog.** A Quick or Normal op that produces no
  output for `heartbeat_silence` (default 5m; 0 = off) is hung: the
  runner cancels it and the result ends as a `timeout` with the error
  `hung: no output for 5m0s`. Long ops are exempt (the stall rule
  covers them).
- **The stall rule.** A Long op has no duration deadline: with
  `timeouts.stall_minutes` (default 10; 0 = off) it runs under a
  per-op watchdog — a timer armed at start and re-armed on every
  progress tick. A Long op that makes no progress for the window is
  killed and ends as a `timeout` with the error `stalled: no progress
  for 10m0s`; one that keeps making progress runs as long as it takes.
  A user cancel that lands first still reports `cancelled`.
- **The download tool.** `download` (`url`, `path`, `sha256?`) is
  Class Long and Resumable: it checks the free disk, streams the
  URL's body to a partial file `<path>.part`, reports progress (at
  most one tick per second), and verifies the finished file — the
  given `sha256`, else the server's Content-Length. A stream that
  makes no byte for 60 s, or a daemon restart, is retried by resuming
  from the partial's size with a Range request, up to 3 attempts.
- **The short result.** A timeout — deadline or hung — kills the op's
  process group (the command runs in its own group, so the whole tree
  dies, not just the shell) and the result carries only the last 500
  runes of the output plus a pointer to the op log; the full output was
  already streamed there. Every other status keeps its output whole.
- **Cancel cascades.** A cancel of a task cancels its running ops and
  takes it to its then-state — and the same cancel walks the task tree:
  every descendant lands in the same then-state, and a descendant
  already stopped or finished is left alone.
- **The GPU lease.** An op whose spec marks NeedsGPU checks out a unit
  of the GPU ledger (capacity `gpu_lease_capacity`, default 1) before
  it starts; with the capacity full it waits in FIFO order — a newcomer
  never jumps the queue — and it never runs without the lease. The unit
  is freed when the op ends. `gpu_lease_capacity: 0` means no ledger:
  NeedsGPU ops run without one.
- **Restart survival.** After a daemon restart, Recover restarts a
  running Resumable op instead of reporting it lost — it continues
  from its on-disk state, the download resuming at its partial
  `<path>.part` file; every other op keeps the adopt-or-lost path.

## Snapshots and resume

The slot manager (`runtime/slot`) keeps the KV cache of a task that is
waiting only as long as it pays. A task that gets its own warm slot back
costs no engine call. When a slot has to be taken from a waiting task whose
cache holds at least `snapshot_min_tokens` (default 900), the cache is
saved to `<jobID>.bin` under the engine slot dir
(`engine.slot_dir`, `/var/lib/jarvis/slots`) with the engine's fingerprint;
a smaller cache is simply dropped, since re-reading it is cheaper. When the
task next gets a slot, a snapshot whose fingerprint matches the current
model is restored; a mismatched one is dropped and the prompt is read
again. Either way the task's conversation (`messages.jsonl`) is the truth:
a snapshot only saves time. The waiting page shows each waiting task's
snapshot (file, tokens, bytes, tier). `loopd_snapshot_saves_total` and
`loopd_snapshot_restores_total` count them.

In the deployed runtime the engine's slot dir is the RAM tier: the
engine saves and restores only inside its `--slot-save-path` (host
`/dev/shm/jarvis-slots`, tmpfs), and loopd's write-behind goroutine
keeps the durable copy in `snapshot.disk_dir`
(`/var/lib/jarvis/slots`). A restore tries the tiers in order — the RAM
copy first, then the disk copy (loopd copies it back into the RAM dir
before the engine reads it) — and when a snapshot is in neither tier
the task re-prefills: it re-reads its prompt, and nothing is lost. The
RAM tier has a budget — `snapshot.ram_cap_mb` (default 8192 MiB, 0 = no
cap) — and over it the least recently used snapshots that already have
a disk copy are evicted, a task waiting on an approval before any less
recently used one, so an evicted snapshot comes back from disk instead
of being lost.

On a restart the running ops die with the container; Recover returns the
tasks to the rails, restarts a running op of a Resumable tool (the
download continues from its partial file — see Op timeout and cancel),
and the next tick rebuilds from the messages. The
instruction text a task started with is kept per task, so the prompt prefix
is the same on every tick (see Instruction files).

## Compaction

A job's conversation may outlive one context window. Compaction triggers
only for jobs whose spec carries the `long-lived` tag, and only once the
engine's measured context for the job's last tick reaches `compact_at`
(default 0 = off). It replaces the oldest messages with one summary user
message at a tool-pair boundary: the split keeps the last `compact_keep`
messages (default 30) verbatim, walked back over tool results so the kept
tail never starts with a tool message. The summary is one engine call in
the job's own slot — a fixed prompt plus the rendered transcript of the
dropped messages, no tools — and the kept tail follows it, Seq
renumbered. The snapshot reference and the warm slot are invalidated,
because the snapshot file and the slot's KV cache still hold the
pre-compaction conversation, so the next tick re-prefills cold from the
compacted log. A failed summary round fails the tick (the status rolls
back) and the next tick retries on the same log: compaction is
idempotent, and the log is rewritten only after the summary succeeded.

## Routing — where a task runs (M9.4)

Every work item gets a Decision — capability (the capability-catalog
item it is; empty = a plain model round), model (empty = the runtime's
default local model), class and priority (its queue position). The
router fills it in a fixed order; nothing matched means the default
local model, class build:

1. **Explicit spec fields** — a `Capability` or `WantModel` the
   submitter set is final, and a `Class` or `Priority` they set is
   kept. The router never overwrites these.
2. **The routes table** — a `routes:` list in the loopd config; the
   first rule whose `tags` intersect the job's tags or whose
   `keywords` occur in the job's title+instructions (case-insensitive)
   wins, and only its non-empty action fields fill the decision:

       routes:
         - tags: [photo]
           capability: image.generate
           class: background
         - keywords: [transcribe, audio]
           capability: audio.transcribe
           class: fix

3. **The fast classifier** — a pure keyword/regex pass (ported from
   `internal/hermes/fast_classify.go`) that answers strong signals
   only: image-generation and transcription patterns, and a title
   starting with "fix" or a fix pattern. Ambiguous text is left
   untouched.
4. **The brain** — one engine call with a fixed prompt (catalog +
   title + instructions, reply exactly one JSON object), run at the
   **first tick**, in the job's own slot, after mark-Running and
   before the task's ask — only when steps 1-3 left capability and
   model empty. Its result is persisted on the spec
   (`Store.SetRouting`).

Steps 1-3 run at submit (`runtime/api/submit.go`); step 4 at the first
tick (`runtime/loop/tick.go`). The classify round erases its slot
afterwards whatever it returned: the slot holds the classify
conversation, not the task's, and the task round must start clean. The
router is a hint, not a gate — a failed or unparseable classify reply
leaves the job on the default local model and the tick proceeds.

## MCP — client and server (M9.5)

loopd speaks the Model Context Protocol (JSON-RPC 2.0, protocol
`2025-06-18`) in both directions, through one small stdlib-only codec
in `runtime/mcp` (card m9-5a) — no external MCP dependency. The two
roles:

- **Client (stdio)** — every `mcp.servers` entry in the loopd config
  names a local MCP server: a command to spawn. loopd spawns it over
  stdio, completes the handshake (an `initialize` request, then the
  `notifications/initialized` notification), calls `tools/list`, and
  exposes every advertised tool as one of the runtime's own ops tools,
  named `<server name>_<tool name>` (collision-safe across servers),
  with the MCP tool's description and JSON Schema, class Normal.
  Running the tool calls `tools/call` and maps the content text onto
  the result — done with the text on success, failed when the tool
  answers `isError` or the transport fails. A server that cannot be
  spawned, fails the handshake or fails `tools/list` is logged and
  skipped, never fatal — loopd starts with the tools it got.

- **Server (HTTP)** — `POST /mcp`, behind the same bearer-token guard
  as `/v1`, advertising exactly three tools, each reusing the same
  calls the HTTP API makes:

    1. **submit** — builds a `TaskRequest` and calls the same `Submit`
       function `POST /v1/tasks` runs; answers the new task id.
    2. **status** — reads the same store data the overview and task
       pages use: with no id, the job counts and the running jobs;
       with an id, the job's state plus its approvals, each with the
       hash the approve tool needs.
    3. **approve** — validates the decision hash and records it as
       `mcp` through the store's `DecideApproval`, then acts on it
       through the loop, exactly as
       `POST /v1/tasks/{id}/approvals` does.

  A worked call:

      curl -s -X POST http://127.0.0.1:9110/mcp \
        -H "Authorization: Bearer $(cat /run/loopd/token)" \
        -d '{"jsonrpc":"2.0","id":1,"method":"tools/call",
             "params":{"name":"status","arguments":{}}}'

  answers the counts and the running jobs as JSON text content. A
  tool-level failure comes back inside a successful result with
  `isError` set, not as a JSON-RPC error.

## Web UI (M9.6)

loopd serves its own web UI at `/ui/` on the same listener as the API
(:9110 by default) — the runtime's pages, not the jarvis dashboard on
:8080. The shell is `runtime/web`: embedded templates (`layout.html`
carries the header and nav, each page redefines its "content" block),
embedded static files under `/ui/static/` (`ui.css`, a vendored
`moment.min.js`, no CDN), and an events proxy at `/ui/events`. Every
page reads the API through `runtime/web.Client`, which adds the bearer
token **server side** — the browser never holds it — and refreshes live
after every event on the stream. Dates are rendered with moment in the
viewer's local timezone, never raw UTC.

**Reaching it.** From the box:

    docker exec jarvis-loopd curl -s http://127.0.0.1:9110/ui/

Through the published port, docker's proxy presents the host as the
bridge IP, so the guard 302s to the login page for the box's own curl —
check the pages from inside the container. A browser beyond localhost
gets in over HTTPS: set `loopd.tls_cert` and `loopd.tls_key`, and a
listen address that is not loopback is refused by `Validate` unless both
are set. Any request carrying `X-Forwarded-For` is refused 403 — the
shell is not behind a proxy, and there is no trusted-proxy rule yet.

**Logging in.** `loopd.session_hours` (default 12) long, with the
loopd bearer token as the password: sign in at `/ui/login`, which sets
the `loopd_ui` cookie (`Path=/ui/`, `HttpOnly`, `SameSite=Lax`) and
redirects. Requests from 127.0.0.1/::1 pass without a session. The
token itself never travels to the browser. `POST /ui/logout` ends it.

**The pages** (nav: Overview, Waiting, Queue, Connections, Plugins,
Models, Config, Secrets, History):

- **Overview** (`/ui/`) — a card per slot, the waiting counts by reason,
  the next five ready tasks, the loaded models and the alerts, from
  `GET /v1/overview`. Read only.
- **Waiting** (`/ui/waiting`) — the parked jobs in the five wait-reason
  groups, each with how long it has waited and where its snapshot sits
  (file, tokens, bytes, tier). Read only.
- **Queue** (`/ui/queue`) — the ready jobs, drag to reorder, hold,
  release and reclass, through the `/v1/queue` writes.
- **Connections** (`/ui/connections`) — the topology graph of
  `GET /v1/connections` as server-side SVG: loopd in the centre, the
  rest on a ring. Read only.
- **Plugins** (`/ui/plugins`) — who is listening on `/v1/events`: the
  subscribers' id, since, last event and delivered/dropped counts. Read
  only.
- **Models** (`/ui/models`) — what the engine serves and what the store
  remembers: the models, the warm slots, the alerts, and the memory
  panel (done/failed counts, the last ten finished jobs). Read only.
- **History** (`/ui/history`) — the finished jobs (done and failed,
  newest first) from `GET /v1/history`, every row linking to its task
  page. Read only.
- **Task** (`/ui/task/{id}`, no nav link — reached from a task id on
  Waiting or Queue) — one job: its header, conversation log, ops table
  and the Approve/Deny panel. This is where the owner decides a parked
  approval.
- **Config** (`/ui/config`) — loopd's YAML in a textarea with the
  parse-and-validate verdict; Save replaces the file after it validates.
  **A saved change applies on restart** — the running daemon keeps the
  config it loaded.
- **Secrets** (`/ui/secrets`) — loopd's own secrets (name, bytes,
  updated), stored AES-GCM encrypted under `secrets.dir` and keyed by
  `secrets.key_file`. **Write-only**: nothing returns a stored value, so
  to change one, remove it and add it again under the same name. (The
  dashboard's `/secrets` page is a separate store — see "Secrets —
  write-only" below.)

The UI's mock-ups live under `docs/runtime/mockups/` and are checked by
`scripts/check-mockups.sh`; a page change starts there.

## Slots and the brain

The brain is the Strata engine in `jarvis-engine` (specs/engine.md; the
llama.cpp client below is what the secondary engines still run). A task's tick runs
in one engine slot, pinned in the request (`id_slot`), so the task keeps its
KV cache between ticks. `slots` in the loopd config lists the slots the
runtime may use; the default is `[0]`.

- **Slot 0 is shared with agent-run until M5.** While a live local job runs
  (a claimed or running job whose `ran_with` is `local` with an alive
  PID), the loop claims nothing and starts no tick; ops already running
  keep going. When the local job finishes the loop carries on. A local job
  stuck with a live PID starves the runtime.
- **The runtime hold marker.** While any loop job is ready, claimed, running
  or waiting, loopd leaves `<store>/runtime.hold`; `agentjob.RuntimeHold` is
  true only when that file exists and `loop.lock` is held, so a marker a
  crashed daemon left is no hold. agent-run's side reads it.
- The two runtimes never offer the same job: `jarvis-jobs next` skips the
  jobs whose driver is `loop`, and loopd takes its own with `NextLoop`.
- A game still gets the GPU (standing rule above). Never stop, start or
  restart the brain engine from a task.

## Model backends and the measured rate (L3)

Two more model backends sit beside the llama.cpp one. The **MoE
adapter** (`runtime/engine/moe`) wraps any engine serving a
mixture-of-experts model: llama.cpp keeps part of the expert weights hot
in VRAM and pins the rest in host RAM but exposes no API for the split,
so the config declares it (`engine.moe_vram_mb` / `engine.moe_ram_mb`)
and the adapter reports it to the unified memory budget as two separate
ledger entries — the VRAM-hot part with no fallback (it lives in the
engine, not the page cache) and the RAM-pinned part with the model file
on disk as its fallback. A declared split beside `engine.vllm_url` is
warned about and ignored — it describes the llama.cpp backend, and an
OpenAI-compatible engine owns its own placement. The **vLLM backend**
(`runtime/engine/vllm`) speaks any OpenAI-compatible HTTP API — vLLM
itself or Strata (the brain), whose `/v1/*` routes sit behind a Bearer
key. `cmd/loopd` selects it as the primary engine when
`engine.vllm_url` is set; `engine.vllm_api_key_file` names a file whose
content (trimmed) becomes `Authorization: Bearer <key>` on every engine
request and on the overview's `/v1/models` fetch — the key is never
committed, and a missing or keyless server simply ignores the header.
The selection covers the primary engine only: the per-device registry
and the secondary engines stay on the llama.cpp client until a
per-device backend selector exists. The backend has no slot
save/restore, so `Caps().SlotSave` is false and the slot manager
enforces the degradation: eviction saves no snapshot (even above
`SnapshotMinTokens`), and a snapshot reference left by a llama.cpp run
is dropped on Acquire — the loop re-prefills the conversation instead.
Strata's streams carry `reasoning_content` deltas; the chunk parser
ignores them (only `content`, tool calls and usage are decoded). Beside
the backends, the
scheduler estimates cost from **measured tokens per second per model**:
the loop records every chat stream it runs (output tokens over stream
duration) into a per-model EMA table, and until a model has been
measured an estimate falls back to the configured `default_tps` (2 by
default). The overview's models list shows the measured rate as `tps`,
omitted while a model is unmeasured.

## Hooks

The loop runs the hooks in the daemon's `.claude/settings.json`
(`runtime/hooks`): `PreToolUse` before every model tool call and `Stop`
before a task finishes. Exit code 2 blocks, with the stderr as the reason;
`{"decision":"block","reason":...}` on stdout blocks too. A blocked tool
call never starts: its result is the hook's reason and you see it as a tool
message. A blocked `Stop` appends the reason as a user message and the task
keeps going — `stop_hook_active` is true from the second consecutive block
— and after `max_stop_blocks` (default 5) consecutive blocks the task
finishes as failed. The Stop hook that asks for the conversation note
(`scripts/notes-stop-hook.sh`) is therefore how it works here too: write
the note, then finish again. Hook commands run with the workdir
`/opt/jarvis`, so relative `notes/` paths resolve there.

## Instruction files

Every tick's prompt opens with the instruction text. `runtime/instructions`
builds it once per task from the `instruction_files` in the loopd config, in
order, then the `CLAUDE.md` and `AGENTS.md` of the task's working
directory; a symlinked duplicate counts once, a file over 64 KiB is cut and
marked, and the result passes the redactor. A listed file that is missing is
an error naming it (the tick fails); a missing `CLAUDE.md` or `AGENTS.md` in
the workdir is not. The text is kept for the life of the task, so editing a
CLAUDE.md mid-task changes nothing for it and the engine's prompt cache
stays valid. This file is meant to be listed in `instruction_files`.

## memory_search

`memory_search` is a tool of the loop (`runtime/tools`): it searches the
vector graph the way the curl in a Claude Code round does, and it is
the first thing to try for "what did we do about X". Arguments: `query`
(required), `k` (default 5, at most 10) and `source` (optional: `job`,
`jobs`, `repo-doc`, `queue`). Each hit comes back as
`<source> <path> (score)` and the first 400 characters of its text,
redacted. It reads the memory service at `MEMORY_URL` (default
`http://jarvis-memory:8101`, 10 s bound); a service that is down is a
failed op with a one-line error, not a hang.


## Secrets — write-only, for keys Nathan gives the agent

Nathan stores secrets (API keys, tokens, passwords) in the dashboard's
**Secrets** page (`/secrets` on :8080, linked from the dashboard shell). It
is write-only by design: he can add and remove a secret and see its name,
size and update time, but no endpoint — dashboard or otherwise — returns
the value. To change a secret he removes it and re-adds it under the same
name.

Storage is one file per secret under `~/.local/share/jarvis/secrets/`
(dir 0700, files 0600, atomic writes; Go store in `internal/secrets`).
The dashboard container and this host both see that directory.

The agent reads them with the local CLI (values from stdin, never argv):

    jarvis-secrets list                 # names only
    echo "the-value" | jarvis-secrets add some-key
    jarvis-secrets get some-key         # value to stdout
    jarvis-secrets rm some-key

`get` is the only read path and it is local to this machine — do not wire
it into anything that runs as another user or exposes a port.

## Keep notes — things done, the system, what Nathan asked

Besides the per-run conversation notes (`notes/conversations/agent-<date>.md`),
keep a small standing record in three buckets under `notes/agent/`, using
`jarvis-notes`:

- `done`   — a curated "shipped" log (one line per finished job/PR)
- `system` — durable facts about this machine/stack (services, ports, gotchas)
- `asked`  — themes of what Nathan has asked about / decided

At the end of each job, record what is worth keeping:

    jarvis-notes add done "<what shipped> (PR #n)" --job <id>
    jarvis-notes add system "<new durable fact, if any>"
    jarvis-notes add asked "<something Nathan asked or decided, if any>"

Each `add` writes the file AND pushes it into the vector graph immediately, so
a note is searchable this session rather than after the 15-minute reindex.
Search the graph (`memory_search`) before grepping the filesystem for prior work.
See `docs/agent-notes.md` for the full how-it-works.

### Never commit note files in a job's PR (prevents merge conflicts)

The note files — `notes/agent/done.md`, `notes/agent/system.md`,
`notes/agent/asked.md`, and the per-day `notes/conversations/agent-<date>.md`
— are shared and append-only, and nearly every job appends to them. If each
job's branch commits its note lines, any two unmerged PRs append different
lines at the same tail and conflict on merge. That was the recurring
"PRs are docs/notes and they conflict" problem (Nathan, 2026-11-08).

None of it needs a commit to work: the Stop hook only checks that the note
file was *modified* in the working tree, and the vector graph (`jarvis-notes`
+ the 15-minute reindex) reads the working-tree file directly. So:

- Keep writing notes to the working tree exactly as above. Do NOT
  `git add` / commit any `notes/**` file into a job's feature branch. A
  job PR contains only the job's actual work (code + its own docs).
- Persist notes to git separately, in a small **notes-only** commit on a
  branch rebased onto the latest `origin/main`, merged promptly. Keep at
  most one notes-only PR open; if one already is, rebase/update it instead
  of opening a second. That PR is the only one that touches notes, so it
  conflicts rarely and resolves trivially (keep both sides, chronological).
- If you catch that a note file is staged in a job branch, `git restore
  --staged` it before committing.

## Home Assistant (the house)

HA runs at `http://111.1.2.200/` (HA 2026.10 behind a reverse proxy on port
80; 8123 is not reachable from this box).

**Use the `homeassistant` MCP server for all HA tasks.** It is registered in
user scope (`~/.claude.json`), so in every Claude session its tools are
available as `mcp__homeassistant__*` — `GetLiveContext` (current entity
states), light/climate/cover/lock control, media players, vacuum, to-do list,
and the GE/SmartHQ appliance tools. If the tools are missing or `claude mcp
list` shows it down, re-register:

    claude mcp add --transport http --scope user homeassistant http://111.1.2.200/api/mcp \
      -H "Authorization: Bearer $(sudo cat /home/nathan/HAtoken.txt)"

Credentials (never print or commit them):
- Long-lived API token: `/home/nathan/HAtoken.txt` — read with `sudo cat`.
- HA UI login (user `homeai`): `/home/nathan/homeassistantuserpw.txt` — sudo.

**REST fallback** for things the MCP tools don't cover (logbook, events, raw
service calls):

    TOK=$(sudo cat /home/nathan/HAtoken.txt)
    curl -s -H "Authorization: Bearer $TOK" http://111.1.2.200/api/states
    curl -s -H "Authorization: Bearer $TOK" -X POST \
      http://111.1.2.200/api/services/light/turn_on \
      -H 'Content-Type: application/json' -d '{"entity_id":"light.kitchen"}'

WebSocket API (logbook/events): `ws://111.1.2.200/api/websocket`, auth with
`{"type":"auth","access_token":...}` after the hello message.

Caveats: the working MCP endpoint is `/api/mcp` (streamable HTTP) — the
old `/api/mcp_server/sse` path 404s on this HA version. The Jarvis headline
sensors published via MQTT are documented in `ha/README.md`.

## Before you call a PR done

A PR is not done while it conflicts with main. Before finishing any
job that opens or updates a PR, verify the branch has no merge
conflict:

- `gh-pr-wait <n>` (polls every 15 s, so the waiting happens outside
  your context) must exit **0** = open and `MERGEABLE`. Exit **1** =
  `CONFLICTING` — fix it first; exit **2** = merged or closed, nothing
  left to do; exit **3** = timed out while GitHub was still computing
  (re-run it).
- If it conflicts: merge `origin/main` into the branch (in the
  branch's worktree), resolve, push, and re-run `gh-pr-wait`.

The usual conflict is `notes/conversations/agent-<date>.md` — every
round appends to it. Resolve by keeping ALL entries from both sides
(chronological order), never by dropping one side.

Then — and only then — Discord-notify with the PR link and finish the
job done. (Job chat-1793154320-3d8d, 2026-10-27: PR #83 was left
CONFLICTING and had to be reworked.)

## PR review

- Reviews go to `review.sonnet`, `review.opus`, `review.fable`, or
  `review.local`. They do not use class `fix` or priority 100.
- Fable runs only after `!review-release <pr>`.
- The reviewer may commit on the pull request branch when it holds the
  token. It does not open a second pull request. It does not merge to
  `main` unless its id is in `config/review.yaml` `merge_allow`.
- Comments go on the Plane item, posted with that model's secret. They
  do not go on GitHub.
- A revival line in the review log is a bug. Do not delete it to make
  the evening digest quiet.
