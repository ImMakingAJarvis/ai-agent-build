---
id: dashboard
name: Dashboard (queue site)
summary: The JARVIS UI on :8080 — queue, jobs and live logs, machine panel, kanban, plans, plan-flow settings, secrets, benchmarks, job stats, the system map.
group: face
kind: container
status: active
compose: [dashboard]
units: [jarvis-dashboard.service]
binaries: [cmd/dashboard, scripts/install_dashboard.sh, scripts/jarvis-infra-restart]
ports: ["8080 (LAN)"]
health: http://dashboard:8080/healthz  # its own compose name; localhost is banned (see specs/README.md)
docs: [docs/dashboard.md, docs/jobs-mcp.md, docs/settings-sections.md]
assumes: [planner.default, planner.default_email, executor.local, executor.local_email, brain.model]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: jarvis-jobs
    why: "reads and edits the agentjob store"
  - to: redis
    why: "live job streams (JARVIS_REDIS)"
  - to: rabbitmq
    why: "queue depths, pending peek, dead letters"
  - to: engine
    why: "machine panel model probe"
  - to: engine-igpu
    why: "machine panel model probe"
  - to: art
    why: "gallery link and photo assist/jobs API"
  - to: nvidia-exporter
    why: "VRAM numbers on the machine panel"
  - to: resourced
    why: "lease and window state on the machine panel"
  - to: postgres
    why: "reads job state and user data from the shared Postgres DB"
---

## Purpose

The queue site Nathan uses. Static shell + async sections: queue (plan
panel — Running / Runnable now / Waiting with reasons, pq-3 — above the
bands: drag to reorder, edit, photo band; the Gallery button mirrors the
art service's live state from `/api/map/health` — dimmed "Gallery
(offline)" while the swap window is shut and the art container is stopped,
so a stopped gallery no longer reads as a crash, 2026-12-21), **Workers** (per-driver: what each model
worker is running now, has yielded, has queued, and holds parked — always
shows local/igpu/sonnet/opus, tagging sonnet+opus as the cloud lane),
**Cloud workers** (pq-1 setting switch, 1..6 parallel cloud-lane rounds),
Talk box and Stop, machine panel (loaded models **and the voice-call
card**, host RAM/load/disk, swap
window, VRAM, leases incl. the resourced FIFO queue — waiters marked with
their wait age, waiting jobs; instants rendered viewer-localised from `data-at`;
the `last change` stamp is localised from `data-at` when the swap log carries
an offset, while legacy naive stamps remain labelled host-local), the
kanban board + comments, plan upload, dead
letters, secrets (write-only), **MCP tokens** (`/mcp-tokens`,
dash-mcp-token-button: mint/list/revoke the bearer tokens `POST /mcp`
authenticates against, from the browser instead of the CLI), the
improve-loop approval page
(`/improvements`), MoE benchmarks (the static doc report plus a live
"Recent bench.run results" section scanned from the bench-worker
artifact index, a Mistral 5 Nano section at `#mistral` — transcribed from
`docs/benchmarks/mistral-5-nano-24gb-eval.md` and the jarvis-benchrun #9
numbers, every row labelled vendor or measured-here — and at the top the
section that runs 4090 benchmarks
through jarvis-benchrun and shows their results), and the **System map**
(`/map`), drawn from `specs/` (with a lane of shared facts from
`config/facts.yaml` and an edge from each spec that `assumes` one). The agent-jobs panel with live
human-readable logs is retired (card m9-6f): loopd's `/ui/` and
`/ui/task/{id}` serve the runtime's jobs now.

The `/settings` cards are declared data, not hand-written HTML:
`internal/settingsui` lists the sections (a plugin's manifest `Settings`,
a core feature's `settings.json` keys, or a widget card for a value that
lives behind another API), and the dashboard renders and saves them from
that declaration. `docs/settings-sections.md` is how a feature adds one.
Model dropdowns offer the enabled registry models. An entry with `alias_of`
is an old name: it is not offered, and a saved setting that uses it shows as
its target. The plan-flow card also lists the language-model files that
jarvis-modelfetch found (`library.json`), so a finished download appears on
the next page load; it becomes selectable once `config/models.yaml` has it.

## Interfaces

- **Login and roles (mu-9)**: `/auth/login`, `/auth/callback`,
  `/auth/logout` (Discord OAuth2 authorization-code flow, scope
  `identify`; state checked against a short-lived cookie; unknown or
  disabled Discord ids are refused — ask Nathan, no self-registration)
  and `/api/me` (the nav chip: `{auth_on, logged_in, user_id,
  display_name, role}`). Session: HttpOnly `jarvis_session` cookie,
  HMAC-SHA256 over `{user_id, issued_at, expires_at}`, 7-day expiry,
  key in the secrets store `dashboard-session-key` (generated on first
  start). `DASHBOARD_AUTH=off` (default) is the LAN bypass: every
  request runs as `nathan` with the owner role. With it on, members see
  only their own jobs/plans/queue entries (`users.CanSee`,
  docs/multi-user.md §6 — another user's job detail answers 404, not
  403); `/users`, `/settings`, `/secrets` and the whole-queue reorder /
  band-order endpoints are owner-only (403 otherwise). `/healthz`,
  `/auth/*` and `/api/me` stay open.

- **Status header** (`/html/lightweight`, the `lightweight-content`
  fragment refreshed every 5 s): the engine dot is swap-aware — healthy
  probe → "Engine healthy"; failed probe but the swap window is open
  (`readSwapWindow` on `swap-window.json`, the same source the machine
  panel reads) → warn dot, "Engine paused — swap window open
  (<detail>)"; failed probe with no window → "Engine unreachable". A
  legitimate brain-swap window no longer renders as a dead engine
  (imp-20261214-744218).

- Pages: `/`, `/jobs/{id}`, `/logs`, `/kanban`, `/secrets`,
  `/users` (mu-6, the "Add user" flow: the user list plus a four-step
  wizard — name/kind, a Discord Developer Portal checklist (bot scope,
  MESSAGE CONTENT INTENT), the bot token in a password field that goes
  straight to the secrets store as `discord-bot-<id>` (never logged,
  never echoed), and the generated invite URL with a Test button that
  probes the token against the Discord API and shows online/offline),
  `/benchmarks`, `/stats` (pgq-24, jobs-database statistics: runs per
  model and per driver per day over 30 days with wall time, tokens, cost,
  kWh and power cost; failures per day; top 10 error first lines over 7
  days — every panel carries the SQL that produced it, read from the
  jobs database through the read-only role), `/map`, `/settings` (pf-2, the plan-flow
  defaults form — dropdowns for planner / executor / cloud executor
  built from the enabled registry models with that role, a comma box
  for the cloud tags, an effort select, the GPU priority list (pf-7: one draggable row per
  tenant — game, voice, photo, capability, round, chat — with a "locked"
  checkbox; game is pinned first), and the per-user table (mu-8: one row
  per users.json record — role, a priority-override number input whose
  placeholder is the user's effective value, and a can-preempt-GPU
  checkbox at the effective right); plus an **Errors** section
  (eq-2) with an `error_fixer` dropdown — enabled executor-role models
  plus the cloud drivers — the starting rung of the fixer ladder (a fixer may be planner-only, e.g.
  `claude-opus-5-5`) — a bounded `error_wait_minutes` box (5–1440) and
  the `error_queue_enabled` on/off checkbox; Save PUTs `/api/settings`
  and shows "Saved" or the error; an unreadable registry, settings file
  or users.json renders a banner instead of failing), plus a read-only
  **Job changes** card (jmc-7) below the form — the last 100 attempted job
  operations from `GET /api/jobops/audit`, refusals included — and an **Infrastructure**
  section (pgq-3: the twelve `infra` fields — host, port, database, user,
  password *secret name* and TLS for postgres, and host, port, vhost,
  user, password secret name and TLS for rabbitmq — plus "Takes effect
  after a restart of", drawn from the embedded specs: every spec whose
  `depends_on` names `postgres` (resp. `rabbitmq`), with its compose
  services and units, the same list `scripts/jarvis-infra-restart`
  prints), and — above the rabbitmq fields — a read-only line naming the
  endpoint remote/LAN clients connect to (`111.1.2.27:5671, tls on`,
  JDB t10; the same string `GET /api/infra` answers as
  `advertised_rabbitmq`), `/errors` (the error queue: open
  reports — fingerprint, source job, first seen, count, fix job + status,
  waiters, deadline — and the last 50 resolved with each waiter's outcome
  resumed / failed / timed out; read-only, from the job store and
  `<store>/errq/*.json` via `errq.List`; times rendered in the viewer's
  timezone; eq-4). In both tables the Error cell shows the fix job's title
  with its summary (`agentjob.Summary`, the tail of the fixer's output) in
  a collapsed `<details class="fixnotes">` block — rendered inline it made
  every row a multi-paragraph blob (improve job errors-page-verify,
  2026-12-20). Fix titles and summaries normalise an old loopback engine
  endpoint on port 11434 for display as `historical loopback engine endpoint
  (port 11434)`; the stored text is unchanged and HTML escaping stays with
  `html/template` — `/failed` (the failed band on the Queue page is a
  count with no way through it — this is where it goes: every job in the
  agent store with status `failed`, newest `finished_at` first, capped at
  50 rows, each with its id linked to `/jobs/{id}`, model, driver,
  finished/duration, the recorded error, and a bounded tail of that
  round's own output — the last 6 lines of ≤600 bytes of the job's
  `output.txt`, falling back to `state.json`'s summary for jobs recorded
  before that file existed. The recorded error, title and tail use the same
  display-only loopback-endpoint normalisation as `/errors`; the header tallies how many failed jobs carry
  only an exit status (`^exit status \d+$`), which is the triage question
  this page answers, plus **a recency line** over every failed job (not
  only the 50 rows) — how many finished in the last
  24 h and the last 7 days, so "117 failed" can be read as a loop that is
  failing now or as a pile of corpses. Every failure is also **categorised**
  (`internal/dashboard/failed_cause.go`): the recorded error when it says
  more than a bare exit status, otherwise the output tail, matched against
  an ordered rule list into one of 16 causes (`cloud-quota`, `budget`,
  `model-registry`, `harness-noop`, `context-thrash`, `prompt-too-long`,
  `output-token-max`, `vision-unsupported`, `engine-server-error`,
  `engine-unreachable`, `auth`, `broker-config`, `swap-window`, `timeout`,
  `interrupted`, `no-error`, `other`). Each cause carries the action it
  implies and is shown as a per-row pill plus a summary bar of counts over
  the whole store (not just the shown rows) with each bucket's oldest age;
  a bucket links to `?cause=<id>`, which filters the table and reports how
  many matched. The header also counts how many failures are older than
  `failedStaleDays` (30) — the age at which a failure is worth a retry-or-
  retire decision. A cause is a label: the page still requeues and retires
  nothing. Read-only: it renders what the loop already wrote,
  it does not change what a round records — see the improve proposal for
  storing a stderr tail in `state.json`),
  `/parked` (the Queue page's held chip used to be one merged
  "parked or paused" number with no way through it, so the largest
  non-done bucket in the store was invisible without the CLI — this is
  where it goes: every job with status `parked`, **oldest first**, capped
  at 100 rows, each with its id linked to `/jobs/{id}`, age, driver,
  source, class and the reason it is out of the queue. The reason is one
  of `held` (the owner pulled it — checked first, since `SweepDeps` never
  moves a held job), `dep-blocked` (`state.json`'s `dep_block`, e.g.
  `root:skipped`), `nightly` (nightly-tagged, the gate enqueues it),
  `plan` (plan child or a recorded wait reason), or `no reason recorded`
  — the park path that left nothing behind, which is the bucket the
  improve round for the parked lifecycle is about. The header breaks the
  pile down by reason and by age (0–7 / 8–30 / over 30 days). Both this
  page and `/failed` label a job with **no title of its own** by the job it
  was spawned from — `side-task of <parent title>`, or the parent's id when
  that parent is untitled (`jobLabel`, one level deep) — because a
  spawn_task side-task carries only its brief and every one of them opens
  with the same "Fix side-task…" line, so a blank title cell told the
  triager nothing and the brief's first line would have told them the same
  thing a hundred times.
  Read-only: retiring jobs is a queue-behaviour change, not this page), `/improvements` (the improve-loop
  proposal approval page — phase 2; pile banner with pending count / oldest
  wait / stale count (undecided past 48 h, linked) / last decision, per-card
  age, stale flag past 48 h, and a `?stale=1` view narrowing the list to the
  stale proposals via a filter chip.   Each card's why
  and proposal ship as collapsed `<details>` (the pile reached 148 cards and
  ~600 KB of HTML, 76% of it those bodies) with an expand-all toggle; `data-ts`
  carries RFC3339, not Go's `Time.String()`, so `new Date()` parses it),
  `/notes` and `/notes/{path...}`
  (the agent's notes tree, read-only and linkable — see below),
  `/resources` (uix-7: the memory view — one card per machine (label plus
  a green/grey online dot), one bar row per bucket: the label with used /
  total GB (one decimal), then a 28 px rounded bar whose segments are the
  slices, width = mb / total_mb, **coloured by owner** (uix-8): the segment
  takes the colour of its slice's owner from the response's `owners`
  legend; the untracked slice and the slices hidden from this viewer as
  "another user" are grey `#6e7681` — free space `#21262d`; the segment's
  what text shows inside when it is ≥8% of the bar, queued slices follow
  the used part as dashed-outline segments clipped at 100%, and a thin
  white tick marks measured_mb (uix-9: a yellow tick marks a mac node's
  `wired_limit_mb`, labelled "GPU wired limit", and a machine that is not
  online renders greyed with "away since <time>" next to its label). Hover
  tooltip: what, owner name, job id + title linked to `/jobs/{id}`, model,
  MB, since in the viewer's time zone
  (`toLocaleString()`), "preemptible" when true. Under the bars a compact
  one-line-per-slice list of the same slices for phones and copy/paste.
  Above the machines sits the **owners legend** (uix-8): one clickable
  coloured dot + name per entry of `owners`; clicking a name toggles an
  owner filter that dims every other owner's segments and list rows to 25%
  opacity, kept in `location.hash` as `#owner=<id>` (so it survives a
  reload and the 5 s refresh; the grey "another user"/untracked slices
  group under the id `another`).
  `stream_active` shows a "A game is streaming — the GPU is held" banner;
  `errors[]` one muted line at the top. Under the GPU bar a 40 px
  sparkline of the last hour's measured VRAM (uix-10): an inline SVG
  polyline, stroke `#388bfd`, no axes, "1 h" on the left and the hour's
  max MB on the right, fed by `GET /api/resources/history?device=gpu` on
  its own 60 s clock (not the page's 5 s poll); a failed history fetch
  keeps the last line drawn. The page shell carries no data:
  it fetches `GET /api/resources` (uix-6) every 5 s and, when a fetch
  fails, keeps the last good view with a "stale" badge next to the time).
- **Machines view (MVW, `/machines`)**: the whole-machine page.
  `GET /machines` server-renders `templates/machines.html` from
  `gatherMachines` (`internal/dashboard/machines.go`) so the first paint
  is complete without JS; `GET /api/machines` is its JSON feed
  (`{nodes, leases, waiting?, errors}` — `errors` is always present, an
  empty array when every probe answered, so a client can tell "no probe
  failures" from a missing field) and the page's 3 s poll redraws from
  it. Both sit inside `requireLogin` like `/resources`. The probes
  (`Server.prober`, built by `proberFromEnv`): resourced `GET /state`,
  the engine's `GET /slots`, the nvidia exporter `/metrics`, loopd's
  `GET /v1/overview` (skipped when `LOOPD_URL` is unset, never an error),
  plus the `swap-window.json`, `config/runtime.yaml` and
  `config/nodes.yaml` files; a failing probe appends one line to `errors`
  and marks only its own part unknown.
- **Channels (`/channels`, plg-18)**: the message board's human panel —
  channels, posts (author, kind, viewer-local time, job-page and Plane
  links), presence and claims, an owner composer and owner claim release.
  `GET /api/channels?after=<ts>` lists channels by last activity (RFC3339
  or unix-seconds cursor); `GET /api/channels/{ch}?after=<streamID>`
  returns the posts after a Redis stream cursor plus presence and claims;
  `POST /api/channels/{ch}/posts` and `DELETE /api/claims?channel=&job=`
  are owner-only (`requireOwner`) and put a `board.<ch>.post` /
  `board.<ch>.release` event on the bus — the message-board plugin is the
  board's one writer, so the dashboard never appends to the streams itself
  (it only reads `internal/msgboard`'s Redis keys). While the plugin is
  off (its settings switch, default off) the page is read-only history and
  posting is a 409. Posts poll every 3 s, the channel list every 15 s.
- **Planning (`/planning`, owner only)** (templates/planning.html,
  internal/dashboard/planningtab.go): when the night planner runs. Status,
  **Run planning now** (confirms that chat goes down), the plan jobs not yet
  finished, the night schedule and the history of windows. The dashboard
  starts and stops nothing: it shares files with the planner container
  (specs/planner.md) in `~/.local/share/jarvis/planning` (`PLANWIN_DATA`). It
  writes `schedule.json` (`enabled`, `night_start`, `night_end`,
  `max_window_minutes`; other keys such as `planner_model` are kept) and
  `requests/run-now-<unixnano>.json`; it reads `state.json` and
  `history.jsonl`. `state.json` older than 90 s means the service is down
  (45 min while it is opening or closing a window). `GET /api/planning`;
  `POST /api/planning/run-now` — 409 when the service is down, planning is
  off or a window is open, 400 when nothing waits, no second file while one
  is unconsumed; `POST /api/planning/schedule`
  `{"enabled","night_start","night_end","max_hours":1..8}`. Both POSTs need a
  JSON content type (415), so another website cannot send them.
  - **Finished plans** (templates/planning.html, internal/dashboard/planningtab.go): under Waiting plans, the newest 100 planning jobs whose status is `done`, `failed` or `skipped`. Both tables tell a planning job by its title (`Plan: …`, `Plan (…): …`) or a `plane-plan_epic-` id, because the older ones have other instruction formats. Newest first by `FinishedAt` (falling back to `CreatedAt`), capped at `planFinishedMax`. Each row shows the plan title (a link to the plan's own page, or to the job's page when its id is not a plan id), the finish time in the viewer's timezone, how many task cards it made (the `tasks` count in `tasks.json`, or the plan's `<id>-t<n>` / `<id>-<n>` task jobs when that file is missing) and the status, with the error text of a failed one. The rows ride in `GET /api/planning` as `finished`, plus `finished_error` when the job store cannot be read, so the page's 10 s poll redraws them.
  - **Plan page (`/planning/plans/{job id}`, owner only)** (templates/planningplan.html, internal/dashboard/planningplan.go): one finished plan as the night planner wrote it (specs/planner.md) — `plan.md`'s design document rendered as markdown, the task cards from `tasks.json` (title, files, steps, check, and the status of the card's own job `<id>-t<n>`, "not filed" when there is none), and each `plans/<id>/mockup-<page>.html` in an `<iframe sandbox>` next to that page's notes from the `# Page: <page>` block of `plan.md`. An old plan with no `plan.md`, no `tasks.json` or no mock-ups still renders and says what is missing. `GET /planning/plans/{id}/mockups/{page}` serves one mock-up's HTML with `Content-Security-Policy: sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:` and `X-Content-Type-Options: nosniff`; `{id}` must match the plan id pattern and `{page}` must be a page name (`^[a-z][a-z0-9-]{1,40}$`), anything else is a 404.
- **Mock-up comparison (on `/benchmarks`, owner only)** (templates/mockups.html,
  internal/dashboard/mockups.go, internal/mockups): one brief, one page each
  from the night planner and the brain, side by side in sandboxed frames.
  `GET /api/mockups` gives the names and the times only after the pick (or
  when a side failed), `POST /api/mockups` `{"brief"}`, `POST
  /api/mockups/{id}/pick` `{"side":"a"|"b"|"tie"}` (409 before both pages
  exist, or a second time), `GET /mockups/{id}/{a|b}` the page, under a CSP
  with no scripts and no network. The planner container draws the pages.
- **Benchmarks (`/benchmarks`) — run, watch, cancel and compare**
  (templates/benchrun.html, internal/dashboard/benchrunstate.go,
  benchrunsubmit.go, benchrunresults.go): the 4090 benchmark runner's
  section at the top of the page, with no model and no SQLite in the
  container. It shows the runner (up / down), the brain (on the 4090, out
  for a benchmark, out for another window) and what is happening now; a
  recipe list with descriptions and time limits; the fixed line "Every run
  uses 128K and 256K context."; the queue; finished runs with their
  metrics, error text and logs; and two runs of one recipe side by side.
  Launching goes through a dialog that says chat goes down and for how long
  at most (the sum of the picked recipes' timeouts). While the runner is
  down, or the dashboard stops answering, nothing can be launched and the
  page says why. The state is inlined on load, then polled: every 5 s while
  something is queued, running or down, every 15 s when idle, not at all in
  a hidden tab.
  - `GET /api/benchruns/queue` — `{now, phase, alive, present, readable,
    age_s, updated, window, runs[], recipes, pending[], rejected[],
    max_recipes}`. `alive` is the mtime verdict on `DATA/queue.json` (see
    Data), the same one the submit gate uses. `phase` is one of `down`,
    `running`, `starting`, `blocked` (queued behind another window),
    `waiting` (preflight, or a brain round finishing), `restoring`, `idle`.
    `window` is `swap-window.json` (`ours` = it is for exactly `gpu-bench`).
    `recipes` is null when `recipes.json` is missing or broken. `pending`
    lists request files the runner has not taken yet, `rejected` those it
    refused in the last 24 h with its reason (at most 20 each).
  - `GET /api/benchruns/results` — `{results[]}`: the newest 60
    `result.json` files, each with its run directory name (`dir`). Fetched
    on load and again only when a run has finished.
  - `GET /api/benchruns/live` — **owner-only**: the running benchmark's
    `live.json` (benchrunlive.go): what it is asking and the answer so far,
    scrubbed like job logs. 204 when there is nothing to show or nothing newer
    than `?since=<updated>`. The page polls it every 0.7 s while a run is in
    flight and the tab is visible. It reads a file and never the engine.
  - `GET /api/benchruns/logs/{dir}` — **owner-only**, plain text: the last
    128 KiB of that run's `preflight.log` and `run.log`, scrubbed like job
    logs (redact.go). `{dir}` must look like `<id>-<recipe>`; other files
    are not served.
  - `POST /api/benchruns/submit` — form (`recipes=a&recipes=b`) or JSON
    (`{"recipes":[...]}`), **owner-only** (`requireOwner`, the same gate as
    a channel post: this takes the brain off the 4090). Every name must be
    in `DATA/recipes.json` or the whole request is a 400 and **nothing is
    written**; empty picks and more than 8 names are 400s too (8 is the
    runner's own ingest cap). A runner that is not publishing is a **409**,
    because the file would sit in `requests/` unseen; so is a recipe that is
    already queued, because the runner skips it silently. On success it
    writes exactly one `DATA/requests/<unixnano>-submit.json`
    (`{"action":"submit","recipes":[...],"priority":0}`) and answers
    `{"ok":true,...}`.
  - `POST /api/benchruns/cancel` — `{"id":N}` (or `id=N`), owner-only. Only
    a row the snapshot calls `queued` is cancellable (the runner's own
    UPDATE is scoped that way, so anything else would be accepted and do
    nothing): a running, finished or unknown id is a 400. Writes one
    `DATA/requests/<unixnano>-cancel.json` (`{"action":"cancel","id":N}`).
    The page disables the button, relabels it "Cancelling…" at once and, on
    a 2xx, says the request was **sent** (the runner takes it on its next
    pass, and a runner that is down leaves the row queued) — the same
    wording the submit button uses, because nothing is cancelled yet.
  - Both writers are atomic (temp file `.pending-*` in `requests/`, then
    rename) and the name is `<unixnano>-<action>.json`, because the runner
    ingests `sorted(glob("*.json"))` and caps a request at 4 KiB.
- The **Models section** of `/benchmarks` (templates/models.html,
  internal/dashboard/modelfetch.go): search Hugging Face, pick a quant,
  download it to homeai, and see where every model file lives. No model in
  the path. Everything is **owner-only**; the POSTs only write request files
  for the host service `jarvis-modelfetch` (specs/jarvis-modelfetch.md).
  - `GET /api/models/search?q=` — the 20 most downloaded GGUF repositories
    for a name; a pasted link or `org/name` answers `{exact:true}` with that
    one. Asks huggingface.co, 15 s limit.
  - `GET /api/models/files?repo=` — `{gated, quants[]}`: files grouped by
    quant, split parts together, with size and a fit hint by size alone
    (up to 20 GB fits the 4090, up to 120 GB needs RAM too).
  - `GET /api/models/library` — `library.json` plus `alive` (younger than
    60 s) and `pending`.
  - `POST /api/models/download` `{"repo","files":[]}` and
    `POST /api/models/cancel` `{"id":N}` — 400 for bad names or a download
    that is not in progress, 409 while the service is down.
  - `MODELFETCH_DATA` moves the data directory (default
    `~/.local/share/jarvis/modelfetch`).
- **Shared navigation**: every full page renders the same top nav strip
  (`templates/nav.html`, the `topnav` partial — Queue, Resources, Kanban, Logs,
  Channels, Benchmarks, Planning, Map, Metrics, Secrets, Users, Improvements, Notes, Errors, Settings;
  relative hrefs, active
  link marked client-side), so every page is one click from every other
  (improve job dashboard-shell, 2026-12-12). htmx section fragments do
  not carry it. The `/logs` page moved from a Go string const to
  `templates/logs.html` for this. **Metrics** is the one external link:
  the Grafana "Home AI — GPU / CPU / Memory / Model" dashboard, in a new
  tab, built from the `metricsURL` template func (default
  `http://111.1.2.27:3000/d/home-ai-dashboard`, `JARVIS_GRAFANA_URL`
  overrides — improve job grafana-dashboard-data-check, 2026-12-14).
  `nav_test.go` locks both in.
- **Retired (card m9-6f): the "Agent Jobs" section.** loopd's web UI at
  `/ui/` replaced it — the running and parked jobs, their logs and their
  approvals live at `http://<loopd>/ui/` and `http://<loopd>/ui/task/{id}`
  (see `specs/loopd.md` and `docs/agent-loop.md`, "Web UI"). The
  section's template (`templates/agent-jobs-section.html`) and its panel
  are gone; `/api/jobs*` stays, because `/jobs/{id}` and the logs still
  read it.
- HTMX sections: `/html/machine`, `/html/workers`
  (the Workers panel — one row per driver, refreshed every 15 s), the
  job sections. A job the store holds with no title (a `spawn_task` child
  carries only its brief) is shown by its job id in the panel, never as an
  empty link (`displayTitle`, `internal/dashboard/displaytitle.go`); the
  queue's edit form still prefills the stored empty title, so saving does
  not silently write the id in as a title.
- The machine section's "Waiting jobs" card (2026-12-13, backlog
  `stale-waiting-jobs`) lists **every** job in the `waiting` status — any
  driver, not only the brain's — oldest wait first, capped at
  `waitingPanelMax` (12) rows plus an "… and N more" count row. Each row
  carries the wait age, the deadline left, the wait reason and the driver.
  The age is `State.WaitingSince` when the park path set it; several do not
  (the loop driver's child / approval / operation waits set neither it nor a
  deadline), so the row falls back to `State.ClaimedAt` — the time the round
  that parked it was claimed — and marks the figure approximate with a
  leading `~`. A wait older than `waitStaleAfter` (48 h) is flagged
  `meas-stale` and sorts ahead of the rest. The card only *shows* age;
  nothing nudges or expires a wait — that rule is proposed separately.
- The machine section's "Modes" card (2026-12-21, backlog
  `discord-mode-switch-verify`) shows the three NoBrakes switches —
  full auto (with its stored reviewer), auto mode and keep going — read
  from the same Redis keys the `!fullauto` / `!automode` / `!keepgoing`
  Discord commands and the `jarvis-jobs fullauto|automode|keepgoing` CLI
  write (`nobrakes:full_auto`, `nobrakes:auto_mode`,
  `nobrakes:keep_going`, via `nobrakes.NewFromClient` over the dashboard's
  existing Redis client). It is the only dashboard surface for them: the
  owner used to have to run the CLI to see a mode he had flipped. A missing
  or corrupt key reads **off** (the store's safe default). With no flag
  store (`JARVIS_REDIS` off, or Redis unreachable at boot) or a read error
  the card says **unknown** with the reason — it never reports a switch
  state it did not read. Read-only: the card changes nothing.
- Job pages (2026-12-12, backlog `jobs-page`): the Recent Jobs section
  carries a counts strip — the agent job store's live tally (`JobCounts`,
  `internal/dashboard/pages.go`: ready / running / waiting / parked /
  paused / failed / done / skipped — `held` is still counted for the total
  but the strip shows parked and paused apart, the parked chip linking to
  `/parked`) above the `jobs.jsonl` table, so the queue's state does not
  need the Workers panel or the CLI. Status cells are coloured by
  `StatusClass`, which covers both stores' vocabulary (the agent store's
  `done`/`ready`/`waiting`/`parked`/`paused`/`skipped` used to render
  uncoloured); `/jobs/{id}` defines the same classes for its status chip.
  Timestamps render in the viewer's timezone — the server writes
  `<time data-utc>` and the page's script formats it (the shell re-runs it on
  every `htmx:afterSwap`, so paged-in rows are local too). The table also
  has an Owner column (mu-3): the job's user, `nathan` when the record
  carries no owner (read-time fallback, same rule as the job store), and a
  Title column (improve job `jobs-list-title-field`, 2026-12-22): the
  record's `title` — the one field that says what a job *was*, where the id
  only says which one ran — clipped to one line with the full text in the
  cell's `title` attribute and linked to `/jobs/{id}`. `jobs.jsonl` writes
  a record's title when the round finishes, so a **running** row has none
  yet, and spawn_task side-tasks never carry one; both fall back to the id
  (`displayTitle`) so no cell is blank.
- **`/jobs/{id}` resolves from the whole history file, not a recent
  window** (improve job `jobs-jsonl-spec-drift`, 2026-12-14): the store is
  consulted first, then `jobs.jsonl` for ids with no job directory. That
  lookup scans every distinct record (`uniqueRecentJobs`, cached 10 s) — it
  used to read only the last 500 records, so every older history-only job
  answered 404 “No job with this ID is on disk” while its record was on
  disk. `jobVisibleFor` uses the same lookup, so the owner the scope check
  resolves is the owner the page renders. A genuinely absent id still 404s.
- **`GET /api/jobs?state=<s>` filters the finished-work history** (improve job
  `jobs-api-state-filter-ignored`, 2026-12-21): the `state` parameter was
  accepted but ignored — every value, bogus included, returned the same newest
  50 records. `handleJobs` → `recentJobsForState` now narrows to records whose
  `status` matches `<s>` case-insensitively, `done` accepted as an alias of
  `completed` (the two name the same finished-ok outcome; `StatusClass` already
  equates them). Matching is on the `jobs.jsonl` vocabulary — `running` /
  `completed` / `failed` / `denied` — so live-queue states that never land in
  the history (`ready`, `waiting`, `parked`, `skipped`) and typos yield an
  **empty list, not "everything"**; the queue's own state tally stays on
  `JobCounts` and `/api/queues`. No `state` (or empty) returns the newest 50 as
  before. Filtering runs **before** the 50-record cap and scans the full
  deduped history (`uniqueRecentJobs`, cached 10 s) rather than the newest tail,
  because the tail is dominated by `running` records: `?state=failed` returns
  the newest 50 failed jobs, not "failed among the newest 50". No consumer
  passed `?state=` before this (the MCP `jobs_recent` tool reads the store
  directly; `scripts/measure_slots.sh` calls `/api/jobs` bare), so the previous
  ignore-everything behaviour misled nobody in-tree. Tests:
  `internal/dashboard/jobstate_test.go`.
- **`/jobs/{id}` shows the round's notes and the transcript sidecar link**
  (plan-jobs-db-part2, cards `runner-job-notes` / `runner-transcript-ref`,
  2026-12-15): above the log controls the page renders a **Round notes**
  block — the round's stored `job-notes.md` (the file the runner puts under
  the job, `internal/runner.SaveRoundNotes`), read from the job's files and
  shown as preformatted text. A job with no stored notes (pre-card jobs, a
  failed store write) falls back to its result text, capped at the runner's
  200 lines with the `…(truncated)` marker and labelled as the fallback;
  the fallback is the already-scrubbed summary, so a secret pasted into a
  result never reaches the page. Notes over the runner's 40-line cap —
  which should not happen — render verbatim inside a collapsible
  `<details>` block; the view truncates nothing itself. Below it, a
  **Transcript sidecar** block shows `jobs.transcript_ref` (migration
  0002, written by `jarvis-jobs` on the pg backend): the sidecar path only,
  never contents — there is no route that serves them — with a copy button
  (the LAN dashboard is plain http, where `navigator.clipboard` is
  unavailable, so the copy falls back to `execCommand` and the path is
  click-selectable). A NULL column, a missing row, a failing lookup or no
  `JARVIS_PG_DSN` all render **nothing**: no block, no placeholder
  (`internal/dashboard/jobnotes.go`).
- The queue page carries the **Local workers** switch (card lw-5): one
  button per worker count up to the build-slot count, the running-round
  count and the free build slots, `POST /api/local-workers` on click,
  and below it the **Local throughput** panel
  (`/html/local-throughput`, refreshed every 30 s).
- APIs: `/api/workers` (per-worker state: running / waiting / queue / held,
  grouped by effective driver; a paid cloud driver — sonnet, opus, haiku,
  fable — carries `cloud_off: true` while the owner's `$JARVIS_CONF/
  no-cloud` flag is set and agent-cloud idles on it, and the panel badges
  its lane chip "cloud · off" so a queue of stranded cloud jobs reads as
  stranded),
  `/api/resources` (uix-6: the machines → buckets → slices memory view.
  Every logged-in user may read it — it is registered inside `requireLogin`,
  not behind `requireOwner`. `GET` returns `{machines, owners,
  stream_active, at, errors?}`: one `homeai` machine plus every
  `remote:<host>` node, each with
  buckets (the 4090 `vram` pool, one `unified` System RAM bucket covering the
  cpu and igpu devices together — uix-9: each `remote:<host>` node machine
  instead carries one `unified` "Unified memory" bucket: total = the node's
  `ram_total_mb`, `measured_mb` = its self-reported usage
  (`ram_total_mb − ram_free_mb`, when free > 0), and its slices are the
  leases on that device, drawn against `ram_mb` or `vram_mb` when `ram_mb`
  is 0) and, per
  bucket, its slices (the `brain`, `worker` `<cap>@<device>/<service>` leases,
  `job` holders, and — on the GPU only — a grey `untracked` "Not in the
  ledger" slice when the nvidia exporter's used MB exceeds the leased sum by
  more than 512 MB) plus the `queued` leases waiting on that bucket. Sources
  are gathered in parallel and a failed one appends a line to `errors` while
  the rest still renders (resourced down → no buckets, error "resourced
  down"): **resourced** `GET /state` (the ledger devices,
  leases and queue), the **nvidia exporter** `s.nvidiaURL/metrics` (the live
  used VRAM), the **engine** probe (the loaded brain model, naming the brain
  slice), the **agent job store** (the one running local round, attributing
  the brain slice's job and owner), and the **users** store (`s.usersPath`,
  resolving each lease owner to a display name). A machine's `online`
  means the device is present and its `last_report` landed within the last
  3 minutes (resourced's `ExpireRemotes` window, uix-9); an offline machine
  carries `last_report` so the page can grey it out with "away since
  <time>", and `node_state` is the node's own state string. The mac node
  fields (uix-9 — decoded from the raw `/state` body into a local
  `macNode` struct, `internal/resources` unchanged; mac-9 asks for nodes
  on this page): `wired_limit_mb`, `slots_total`/`slots_used` ride the
  remote bucket — the slot counts fold into its label as "… · slots
  used/total" and the wired limit draws as a yellow "GPU wired limit"
  tick on the bar.),
  `/api/resources/history?device=gpu` (uix-10: the last hour of measured
  GPU memory for the `/resources` sparkline. Range-queries **Prometheus**
  (`PROMETHEUS_URL`, default `http://prometheus:9090`) at
  `/api/v1/query_range?query=nvidia_gpu_mem_used_mb&start=now-1h&end=now
  &step=60` through the shared 2 s probe; returns
  `{points: [[unix, mb], ...], total_mb}` where `total_mb` is the gpu
  device's total from resourced `/state` (0 when resourced is down — the
  history still answers). Prometheus down or a non-success range result →
  **502** `{"error":"prometheus down"}`; any device other than `gpu` →
  400. Read-only, same auth as `/api/resources`.),
  `/api/local-workers` `GET|POST` (card lw-4: the `local_workers`
  setting, the engine's build slots, running local rounds, free/leased
  build slots from resourced; `POST {"workers": N}` sets the setting —
  clamped 1..build slots, never stops a running round),
  `/api/local-throughput` + `/html/local-throughput` (card lw-5: the last
  24 h of local rounds — wall time, tokens, decode tok/s from the brain's
  `/metrics`, slot, concurrency — the hourly buckets, and the 1-worker vs
  2-worker summary row; read-only). The scrape uses the configured
  `ENGINE_URL` plus the key loaded from `ENGINE_AUTH_FILE`, not the
  zero-value host-loopback default, so it works from the dashboard container;
  an unavailable engine leaves the rounds visible with `engine_ok:false` and
  an explanatory note. `/api/queue*`, `/api/queue/plan` (pq-3,
  read-only: `running` = every claimed/running job with lane, worker,
  driver and start time, oldest first; `runnable` = `agentjob.Store.
  PlanReady` in picker order, minus needs-brain jobs (the brain hold and
  swap window are stack-managed, the page does not track them); a
  runnable row whose spec driver is a paid cloud driver while
  `$JARVIS_CONF/no-cloud` is set carries `driver_off: true` — the picker
  still lists it in order, but agent-cloud idles on the flag and
  agent-run's local lane excludes cloud drivers, so nothing runs the job
  until the flag is cleared or it moves to a local driver (the six opus
  plan jobs that sat ready 2026-12-13 → 12-20 — job
  improve-no-cloud-ready-jobs-starve);
  `waiting` = the other ready jobs, each with structured `reasons` —
  `deps` ("after <ids>"), `backoff` ("retry HH:MM: <reason>", RFC3339
  `at` so the page renders the viewer's timezone), `brain` ("waits for
  the brain"), `driver-off` ("driver <name> is off (no-cloud flag)",
  appended to a waiting cloud-driver job's reasons under the same flag),
  `external` ("not offered to the picker", task-runner
  owned) — plus a server-rendered `reason` text joined with " · ");
  `blocked` = the dependency cascades (improve-dep-blocked-cascade-ui):
  every parked job the sweep left out of the queue with `dep_block` set,
  grouped by chain root — the failed/skipped/missing dep at the head of
  the cascade, found by walking the `dep_block` links (guarded against
  cycles) — biggest cascade first; each chain carries the root's live
  `root_status` ("missing" when it has no store entry) and its jobs
  nearest-root first, each with `blocked_by` (the dep that parked it).
  Other parked (nightly, manual stop), waiting and held jobs stay out
  of the plan view),
  Queue and Workers timestamps are RFC3339 UTC on the wire and localised
  in the browser (standing rule: never show raw UTC). `GET /api/queue`
  carries `created_at`/`started_at` as RFC3339 — not a server-formatted
  `2006-01-02 15:04`, which has no offset for the page to convert from —
  and the queue cards render them with `qTime()`; the Workers panel's
  "since" is a `data-ts` span that `qLocaliseTimes()` rewrites after
  every `htmx:afterSwap` (its fragment is swapped in every 15 s). The
  Plans table's "Uploaded" column (`GET /html/plans-section`, also
  swapped in every 15 s) uses the same `data-ts` + `title` span, and
  `GET /api/plans` carries `uploaded_at` as RFC3339 UTC too, so the
  JSON list and the page agree. All three were raw UTC until
  2026-12-22, so on a UTC-8 viewer a job created 23:53Z read as "23:53"
  while it happened at 15:53 local, and near midnight the date was
  wrong too),
  `/api/cloud-workers` (`GET` returns the pq-1 cloud-lane worker count
  with `min`/`max`/`default`; `POST {"workers": N}` sets it, 1..6,
  400 otherwise; lowering never stops a running round), `/api/jobs*` (records carry
  `owner`, mu-3 — the user the job belonged to; written into `jobs.jsonl`
  by the job runner, `nathan` for records that predate the field),
  `/api/owner-message`,
  `/api/kanban/*`, `/api/plans`, `/api/dead-letters*`, `/api/secrets*`,
  `/api/users` (mu-6: `GET` lists the `internal/users` records with each
  bot's invite URL — secret *names* only; `POST` stores the submitted
  token under `discord-bot-<id>` and appends the record via
  `users.Add`/`users.Save`, a rejected record writes nothing and a
  failed save rolls the secret back; `POST /api/users/{id}/test` reads
  the stored token and probes `https://discord.com/api/v10/users/@me`
  with it, answering `{online, username, reason}` — never the token),
  `/api/photo/*`, `/api/map`, `/api/map/health`, `/api/map/spec/{id}`,
  `/api/infra` (pgq-3, the shared `infra` block from `settings.json` —
  the postgres and rabbitmq endpoints. **Public on the LAN like
  `/healthz`**, which is safe because the block carries secret *names*
  and connection facts, never a value: `settings.Endpoint` has no field
  a password can land in and nothing here reads the secrets store. Other
  nodes resolve their endpoints from it — `internal/infra` step 3. The
  answer also carries `advertised_rabbitmq` (JDB t10): the endpoint
  **remote/LAN** clients are told to use, rendered by
  `settings.AdvertisedRabbitMQ()` — `111.1.2.27:5671, tls on`, the AMQPS
  listener on the LAN address. It is a deployment fact, not a stored
  setting, so no `settings.json` edit can move it, and it changes nothing
  about what this box dials),
  `/api/machines` and `/machines` (the **Machines view** (MVW): the full
  network-wide machine state in one aggregator. `GET /api/machines` answers
  the JSON body; `GET /machines` server-renders the HTML page from the same
  `gatherMachines` call, so the first paint is complete and the page works
  without JS — the template's 3 s poll then redraws in place from the API.
  **Response schema** (`{nodes[], leases[], waiting[], errors[]}`): `nodes[]`
  — one per machine (the box `homeai` plus every `remote:<host>` node) with
  `id`, `name`, `kind` (`desktop`|`laptop`), `state` (the node's own state
  string: `up`, `away`, `asleep`, `draining`, …; `"?"` when unknown), `arch`,
  `gpu`, `power_w` (float, watts), `last_report` (RFC3339, zero for the box —
  it never goes away), `away` (bool), `last_seen` (RFC3339, set only for an
  away node; the page prints "last seen <localised>"), `slots[]`, and `bars[]`.
  `slots[]` — one per brain-slot cube: `id`, `reserved` (bool — the chat slot),
  `holder` (resolved name: a lease holder, loopd's warm-map job, or "busy"
  when the engine says the slot is processing and nothing names it; empty =
  idle, never guessed), `kind` (the lease kind: `brain`|`chat`|`voice`|`job`|
  `worker`|`game`), `link`, `warm` ("warm" when loopd's slot manager holds the
  slot's cache warm; empty otherwise), `tokens` (the engine's `n_prompt_tokens`
  for this slot), `ctx` (`n_ctx`; zero when the engine did not answer).
  `bars[]` — one per memory domain (`vram`|`ram`|`unified`): `domain`,
  `total_mb` (float), `limit_mb` (the mac node's Metal wired limit — the yellow
  tick on the unified bar; zero when unset), and `segments[]` (each with `name`,
  `mb` (float), and `hatched` (bool, marks the unaccounted gap: measured −
  Σ segments, emitted only when positive and above the 512 MB noise floor)).
  `leases[]` — the network-wide leases table, sorted by node then slot:
  `holder`, `kind`, `where` (the device: `gpu`|`cpu`|`igpu`|`remote:<host>`),
  `slot`, `mem` ("22.6 GB" / "512 MB"), `since` (RFC3339 UTC — the page
  localises it), `link`. `waiting[]` — the queued waiters (mv-6's `buildWaiting`
  fills the list): `id`, `reason` (e.g. "gpu 24 GB", "swap window", "game
  stream ends"), `behind` (the holders it waits behind, for a slot wait),
  `kind` (the waiter's lease kind), `position` (1-based place in the FIFO).
  `errors[]` — never omitempty: `/api/machines` always carries the array
  (empty when every probe answered) so a client can tell "no probe failures"
  from a missing field. **Probe semantics**: every probe — resourced `/state`,
  the engine's `/slots` (JARVIS_BRAIN_URL fallback ENGINE_URL; the box probe
  sends the `ENGINE_AUTH_FILE` Bearer key, while remote probes stay
  unauthenticated), the nvidia exporter, the swap-window.json file, the
  optional loopd warm map (LOOPD_URL + token) — runs in parallel under the
  2 s `probeTimeout`; a failure sets
  only its own part to unknown (`State: "?"`, zero tokens, empty slots) and
  appends one line to `errors`; the page is never blanked and never panics.
  **Client polling**: the `/machines` page's template fetches `/api/machines`
  every 3 s and redraws in place; on failure it keeps the last drawn content
  (same pattern as `/resources`). The `prober` is built once from the
  environment at startup (`proberFromEnv`); tests install a stub pointed at
  `httptest` servers. Config: `RESOURCED_URL` (default `http://127.0.0.1:9104`),
  `NVIDIA_EXPORTER_URL` (default `http://127.0.0.1:3001`), `LOOPD_URL` (unset
  in the dashboard's env today, so the warm probe stays skipped until it is
  configured), `LOOPD_TOKEN_FILE` (default `~/.local/share/jarvis/secrets/
  loopd-token`), `JARVIS_BRAIN_URL` (the brain engine; falls back to
  `ENGINE_URL`), `ENGINE_AUTH_FILE` (the box engine's Bearer key file),
  `JARVIS_NODES_FILE` (default `/home/agent/deploy/ai-agent-build/
  config/nodes.yaml` — the remote engine URLs that gate the remote `/slots`
  probes; a missing file is not an error), `JARVIS_STATE_DIR` (the swap-window
  file lives here, default `~/.local/state/jarvis`).),
  `/api/board-outbox` (read-only view of the board outbox
  directory `internal/boardoutbox` reads — depth plus the pending and
  dead-lettered Plane writes; it joins the same Dead Letters section,
  retrying stays with `jarvis-board outbox requeue` in the CLI),
  `/api/improvements/{id}/decide` (the improve-loop approval
  decision; approve auto-schedules the planning job),
  `POST /api/plans` (pf-5, internal-first epics: stores the file under
  `<dataDir>/plans/<plan-id>/`, then files it **without a model round** —
  it ingests two jobs (`epic-<slug>-<stamp>`, tagged `epic-record` and
  held so the runner never claims it, and `plan-<slug>-<stamp>`, whose
  instructions are the `planworker.Job` JSON the worker's plan handler
  parses), publishes the epic record's `task.submitted` on `loop.events`
  — the listener turns that into the Plane project and its epic item —
  and puts the plan job at the front of the background queue. The planner
  and the effort are `default_planner` / `planner_effort` from
  `/api/settings`. A publish failure answers 502 and parks the plan
  job (never queued for a loop that would run the JSON as an agent round);
  the plan's text is carried into the prompt capped at 64 KB, the file on
  disk keeps all of it),
  `/api/settings` (pf-1, plan-flow upgrades: `GET` returns the
  plan-flow defaults `<dataDir>/settings.json` — the `internal/settings`
  package defaults when the file is missing; `PUT` validates the body
  against the model registry, saves and returns the saved document, 400
  with the validation error otherwise). `/api/settings/sections` (uix-3:
  `GET` lists the core settings sections with their current values, the
  group headings, and the model dropdown options; `PUT
  /api/settings/sections/{id}` updates one section's keys, validating
  and merging only that section's keys into the settings file). Keys the PUT body omits keep their
  stored value (it decodes onto the stored settings), so a partial form
  never resets the fields it does not send). The plan upload (pf-5) reads
  these defaults: `default_planner` (empty → the settings default) is the
  plan job's planworker `model_id`; `default_designer` (role `designer`, empty
  = the planner) draws a plan's web pages, and `planner_effort` is both its
  planworker effort and the job's `ReasoningEffort` (pf-3). The executor
  policy (pf-4) reads them too; the job store is the truth, Plane is
  never consulted. The error queue keys
  (eq-1) are `error_fixer` (default `qwen4-35b-a3b`, the local brain —
  the fixer ladder's bottom rung),
  `error_wait_minutes` (default 120, 5-1440) and `error_queue_enabled`
  (default true); keys a `PUT` omits keep their defaults. The one
  exception is `plugins` (plg-3): the main settings form never sends it,
  so a `PUT` whose body omits `plugins` carries the *stored* plugin map
  into the saved document — saving other settings must not wipe the
  per-plugin switches. A body that does include `plugins` wins.
  `gpu_priority` (pf-7) is the
  ordered tenant list `[{name, locked}]`, index 0 highest; `Validate`
  requires each of the six names once and `game` first (400 otherwise).
  `users` (mu-8) is the per-user override map
  `{<id>: {priority?, can_preempt_gpu?}}` (`internal/users.UserOverride`);
  override ids need not exist in users.json — the two stores are
  independent, and only an empty id is rejected. The /settings form posts
  the map for every rendered row: `priority` only when its input is
  non-empty (empty = no override), `can_preempt_gpu` always (an unchecked
  box is a deliberate "no"; clearing it again needs a hand edit of
  settings.json).

- `/api/plugins` (plg-7) and `/api/settings/plugins/{id}` (plg-7, the
  plugin host's dashboard side): `GET /api/plugins` proxies the plugin
  host's `/plugins` manifest+status list under a 2 s deadline
  (`PLUGIND_URL`); with the env unset or the host unreachable it answers
  502 `{"error":"plugin host down"}`, any other host status is passed
  through. `PUT /api/settings/plugins/{id}` takes `{"enabled": bool,
  "values": {...}}`, fetches the id's manifest from the host (502 when
  it is down, 404 when the id is not there), validates the values with
  `plugin.ValidateValues` against `DASHBOARD_MODELS_FILE` — one
  implementation: unknown keys, wrong types, out-of-range ints and model
  ids without the field's role are all 400 — then stores
  `plugins.<id>` in settings.json (`Load` → `SetPlugin` → atomic `Save`;
  a corrupt file is a 500, never a reset) and publishes
  `plugin.<id>.configured` on the events exchange, best-effort (a broker
  that is down logs one line and never fails the save). The `/settings`
  page's Plugins section renders whatever manifests the host carries —
  one generic JS renderer per field type — so a new plugin needs no
  dashboard change; with the host unreachable the section is one banner
  line and no switches.
### Elements episode API (owner only)

The elements routes are all wrapped in `requireOwner`:

- `GET /api/elements` reads episode folders directly from `ELEMENTS_DIR` and
  returns a slug-sorted JSON array, even when the elements HTTP service is down.
  Each entry has `slug`, `title`, `duration_s`, `published`, `stages`, `flags`,
  `script`, `facts`, `credits`, and `voices`. `stages` always contains the nine
  stages in service order (`research`, `script`, `storyboard`, `references`,
  `voice`, `images`, `animate`, `assemble`, `publish`), each as
  `{"name":...,"state":...,"error":...}`. The four metadata arrays and
  `voices` are empty arrays, never `null`, when their files or directory are
  missing. `published.json` supplies `published` (`ready`) and `duration_s`;
  legacy values in `state.json` are the fallback. `voices` lists the generated
  `voice-1.wav` .. `voice-3.wav` candidates as
  `{"candidate":N,"file":"voice-N.wav","in_use":true|false}`; `in_use` means
  the candidate's bytes are the currently selected `claudia.wav`.
- `POST /api/elements/{slug}/run` proxies to
  `POST <ELEMENTS_URL>/episodes/{slug}/run`; `POST
  /api/elements/{slug}/stages/{stage}/redo` proxies to
  `POST <ELEMENTS_URL>/episodes/{slug}/stages/{stage}/redo`. Both use a 15 s
  timeout and pass through the service status and body. An unreachable service
  returns 502 `{"error":"elements service unreachable: ..."}`. Slugs must
  match `^[a-z0-9-]+$`; redo stages must be one of the nine names.
- `GET /api/elements/{slug}/file/{path...}` serves a regular file below the
  episode folder through `http.ServeContent`, including `Accept-Ranges: bytes`
  and HTTP range responses. Every path segment must match
  `^[A-Za-z0-9._-]+$` and cannot be `.` or `..`; invalid slugs, empty paths,
  literal or encoded traversal, and paths escaping the episode folder return
  400/404 as appropriate. Missing files return 404.
- `POST /api/elements/{slug}/voices/choose` decodes `{"candidate":N}` for
  N=1..3, atomically copies `voices/claudia/voice-N.wav` over
  `voices/claudia/claudia.wav` through a temporary file and rename, and returns
  `{"in_use":N}`. An out-of-range candidate returns 400; a missing candidate
  returns 404.

### The MCP endpoint (`POST /mcp`, card jmc-5)

One route, registered **outside** `requireLogin`: an MCP client is a program
with no Discord session and no cookies, so the session gate would only ever
redirect it. It carries its own bearer check instead.

`Authorization: Bearer <token>` is looked up in the jmc-3 token file
(`jobops.LoadTokens`). Missing header, unknown token, or a token whose role
jobops has no rules for all answer `401 {"error":"bad token"}` — one text for
every failure, so a caller cannot probe which caller ids are real. The file
is re-read when its mtime or size moves, so a rotation or a revocation needs
no restart, and an unreadable or malformed file fails closed (no callers)
rather than serving the last good set.

The authenticated `jobops.Caller` goes into the request context; the handlers
build `jobops.Ops{Store, Audit: FileAudit(...)}` from it and let the jobops
rules decide what that role may do — the dashboard never re-implements a
role check. `tools/list` is not role-filtered either: every valid token, a
reader included, is answered with all 13 tools, and a role refuses on
`tools/call` (as an `isError` result carrying the rule's text, not as a
JSON-RPC error).

The four read tools:

| tool | args | result |
| --- | --- | --- |
| `queue` | none | ready/running/waiting jobs, one per line |
| `job_show` | `id` | spec and state as indented JSON, plus the last 30 lines of `acceptance.txt` when present |
| `job_log` | `id`, `lines?` (1-400, default 80) | tail of `output.txt`, or `transcript.txt` when output is empty |
| `jobs_recent` | `n?` (default 30) | most recently finished jobs, newest first, with the error |

The job line is `id  status  driver  class/priority  title`. Logs are read
backwards from the end of the file, so a multi-megabyte transcript never
lands whole in memory; a job with no log answers "no log for this job yet"
rather than failing.

### The write tools (card jmc-6)

Each write tool is `jobops` and nothing else: it reads the arguments, calls
the one `Ops` method and answers with one line saying what changed — or
returns the error, which the dispatcher renders as `isError`. The role
table, the paid-driver rule and the "an agent changes only the jobs it
created" rule all live in `internal/jobops/rules.go`; nothing here
re-checks them.

| tool | args | what it does |
| --- | --- | --- |
| `job_add` | `id`, `title`, `instructions`, `driver?` (local), `class?` (build), `priority?`, `depends_on?`, `acceptance?` | `Ops.Add` — the caller is stamped on the job as `created_by`; `acceptance` is written to the job's `acceptance.txt` |
| `job_requeue` | `id`, `driver?`, `class?`, `priority?` | `Ops.Requeue` (a paid driver needs an owner) |
| `job_skip` / `job_hold` (`reason?`) / `job_release` / `job_stop` | `id` | `Ops.Skip` / `Hold` / `Release` / `Stop` |
| `job_message` | `id`, `text` | `Ops.Message` — the job's own `messages.jsonl`, not the agent inbox |
| `plan_upload` | `filename`, `text`, `title?`, `class?`, `priority?` | `(*Server).uploadPlan` — the same code path as `POST /api/plans` (epic record + plan job + the two board events) |
| `board_comment` | `ref`, `text` | one `boardoutbox.Write` — the same write `jarvis-board comment` queues, prefixed with the caller's id |

`plan_upload` refuses a plan over **60 KB** with `split the plan: the
planner reads at most 64 KB` (`planToolMaxBytes`, under
`planMaxTextBytes = 64 KB` — the text that reaches the planner's prompt).
The HTTP endpoint's own file cap stays `maxPlanBytes` (20 MB); the tool is
stricter so a plan it accepts always fits the planner's window whole.

`plan_upload` and `board_comment` are not job operations, so they ask
`jobops.MayWrite(caller)` — a reader is refused on both, like every other
write.

A refusal is an error like any other: the tool does not soften it, and
`jobops` audits it (a failed entry, with its message) exactly like a
successful one.

### The job-changes audit card (`GET /api/jobops/audit`, card jmc-7)

Owner-only (`requireOwner`, so a member gets the same
`403 {"error":"owner only"}` the rest of the settings API gives), reading
the `JOBOPS_AUDIT` file and nothing else — the dashboard never writes it
and has no way to delete an entry.

The response is `{entries: [...], path}`. `entries` is the last
**100** attempted job operations, **newest first**; `?n=` asks for fewer
(400 on a non-positive or non-numeric value, clamped above 100). A missing
log file is `{"entries":[]}`, not an error — no job operation has run yet.

`jobops.ReadAudit` reverses only when it actually truncated the file, so a
log shorter than `n` arrives oldest-first; `handleJobopsAudit` sorts by
`at` descending itself so the documented order holds either way. The slice
is at most `n` entries in both branches, so the sort is cheap.

The **Settings → Job changes** card renders it. It sits *outside* the
settings form on purpose: saving the plan-flow defaults must never touch
the audit log, and the audit log has no form. It fetches the endpoint on
load, builds the table with `textContent` (an argument is a caller-supplied
string and an error is whatever `jobops` returned — never markup), shows
instants with `toLocaleString()` in the viewer's timezone, and prints the
log path under the count. The six columns do not fit a phone, so the table
sits in a horizontally scrollable wrapper with a 620px minimum width
(`.audit-wrap`): on a narrow screen the card scrolls the table instead of
squeezing the Job and Result columns off it. Caller and Role never wrap. Refusals are shown in the list rather than
filtered out: a caller that was told no is more worth reading than one that
was helped.

Full mechanics — the tools, the role table, the paid-driver rule, both
setups — are in `docs/jobs-mcp.md`.

`POST /mcp` is also the **sanctioned way to schedule and change work**
(Nathan, 2026-12-17): jobs are added, requeued, held, skipped and messaged
through these tools, not by writing `~/.local/share/jarvis/jobs/<id>/`
files. `jarvis-jobs` stays the box-local CLI the runner uses, and the path
for the job fields `job_add` does not carry yet (`effort`, `tags`, `prompt`,
`followup`, `kanban-task`, `owner`, `source`; there is no tool that rewrites
a job's `instructions`).

### The MCP tokens page (`/mcp-tokens`, dash-mcp-token-button)

Owner-only (`requireOwner`, same gate as `/secrets` and `/users`): mint,
list and revoke the bearer tokens `POST /mcp` authenticates against, from
the browser instead of the CLI — so Nathan can issue a token for a new
client (e.g. the laptop Hermes) without sudo or a shell on the box.

| route | does |
| --- | --- |
| `GET /mcp-tokens` | the page (`templates/mcptokens.html`, `topnav`-carrying, standalone like `secrets.html`): a caller-name input, a role select (agent/reader/owner), a "Generate token" button, and a table of existing callers with Revoke |
| `GET /api/mcp-tokens` | `[{caller, role, created}]` — never a hash, never a token |
| `POST /api/mcp-tokens` | body `{"caller":"...","role":"..."}`; `role` defaults to `agent`, `owner` is honoured only when spelled out (the endpoint is itself owner-only, so this is not an escalation — it is the CLI's `mcp-token add <caller> owner` through a browser). `caller` must match `^[a-z0-9][a-z0-9-]{1,31}$` and may not already have a token (400/409). Answers `{"token":"jmcp_...","caller":...,"role":...}` **once** — the token crosses the wire only in this response; `jobops.AddToken` stores its sha256 and nothing else, same rule as the secrets page |
| `DELETE /api/mcp-tokens/{caller}` | `jobops.RevokeToken` — removes every token for that caller (404 when it had none) |

Every mint and revoke is appended to `JOBOPS_AUDIT` (`mcp_token_add` /
`mcp_token_revoke`), keyed on the owner acting (`s.viewer(r).ID`) and the
target caller/role in `args` — never the token itself, so the audit log
cannot leak it by accident.

The page shows the new token once in a box with a Copy button and the two
ready-to-paste lines (`docs/jobs-mcp.md`, "From the dashboard"): the
`~/.config/jarvis/mcp-token` save command (what `scripts/hermes_planner_mcp.py`
will read, when that lands) and the `claude mcp add --transport http ...`
line. It says plainly: *shown once; store it now* — the dashboard cannot
show it again, exactly like the CLI's own "store it now; it is not shown
again" line.

The token format itself (`jmcp_` + 64 hex, `jobops.TokenPrefix`) is
documented in `docs/jobs-mcp.md`, "The token format"; `jobops.AddToken`
mints it, `jobops.Tokens.Lookup` does not check it (it hashes whatever the
client sends), so a token minted before the prefix existed keeps working.

## Configuration

- **`JOBOPS_TOKENS`** (jmc-5): the MCP token file `POST /mcp`
  authenticates against. Default `/home/agent/.config/jarvis/mcp-tokens.json`
  (`jobops.DefaultTokenPath()`); the compose service sets the variable to
  the same path (PR #569) and reaches it through the already-mounted
  `~/.config/jarvis` directory — **no separate mount, read-only or
  otherwise** (dash-mcp-token-button removed the `:ro` shadow-mount jmc-5
  had added, since `POST`/`DELETE /api/mcp-tokens` now write this file
  through `jobops.AddToken`/`RevokeToken`, the same functions the
  `jarvis-jobs mcp-token` CLI calls). With no file the endpoint answers
  401 to everything — it never fails open.
- **`JOBOPS_AUDIT`** (jmc-6): the file every MCP write appends to through
  `jobops.FileAudit` — one JSON line per attempt, ok or refused, with the
  caller, the op, the job and the error. Default
  `<agentjob data dir>/jobops-audit.jsonl` (`jobops.DefaultAuditPath()`);
  the tests point it at a temp file with this variable. Since jmc-7 it is
  also what `GET /api/jobops/audit` reads for the Settings → Job changes
  card, so the same variable moves both. Since dash-mcp-token-button it is
  also where `POST`/`DELETE /api/mcp-tokens` record every mint and revoke
  (`mcp_token_add` / `mcp_token_revoke`, keyed on the owner acting and the
  target caller — never the token itself), so one file is the whole trail
  of the MCP surface: reads, job writes, and the tokens that authorise them.
- **The /stats page reads Postgres through the read-only role** (pgq-24):
  `infra.PostgresReaderDSN()` — the same endpoint, TLS and CA as the app
  DSN (`internal/infra`, settings `infra.postgres`), but connecting as
  `jarvis_reader` with the password from the secrets store name
  `postgres-reader` (overridable with `JARVIS_PG_READER_USER` /
  `JARVIS_PG_READER_PASSWORD_SECRET`; `$JARVIS_PG_DSN` still wins
  outright). The four panel queries are embedded from
  `internal/jobdb/queries/stats_*.sql`. The pool is opened lazily on the first
  /stats request and cached; a failed open is retried on the next one.
- **/stats says which source it is reading, and whether that source has
  anything** (2026-12-22, improve job `stats-page-data-truth`). The Postgres
  job store is dark on this box — backend mode `files`
  (`<dataDir>/settings/jobs_backend.json` unset), so nothing ever wrote
  `jobs`/`job_runs` — and four honest-but-empty tables read as "the queue has
  done nothing" while the file store held 2642 jobs. So the handler probes
  `SELECT count(*) FROM jobs, job_runs, max(started_at)` once per request and
  renders a banner: dark or unreachable → a yellow warning naming the backend
  mode and the file store's job count; live → a grey line with the run count
  and the latest run's day. When the database section cannot answer, a second
  section follows with the same picture counted in Go from the file store
  (`fileStorePanels` in `internal/dashboard/stats.go`): runs per day bucketed
  by terminal state, plus runs per model and per driver, over the same 30-day
  window. It reads the jobs the queue page already caches, so no extra store
  walk. The database panels stay as they are — they become the page's answer
  when the store is migrated.
- **The voice-call card** (Machine panel, 2026-12-14): the three call
  engines are probed every 5 s like the others, and the card names the one
  that answers (`VOICE_MOSHI_URL` → moshi on `:8998` inside the network,
  `VOICE_ENGINE_URL` → the 27B call engine on `:11436`, `VOICECHAT_URL` →
  VoiceChat on `:8125/v1/realtime/health`; defaults are the `127.0.0.1`
  ports). All three are probed rather than just `VOICE_CALL_ENGINE`'s, so
  a leftover engine cannot pass for the configured one. The three readings:
  an engine up → `up`, naming it; nothing up and no window → `closed`,
  which is the **normal** idle state (compose profile `voice` — these
  engines never start with `docker compose up -d`, only `jarvis-swap out
  --voice` does); nothing up while a window whose `for` includes `voice` is
  open → `warn` ("a voice window is open but no call engine answered"). A
  window open for something else (a photo batch) leaves the card `closed`,
  not `warn`. Card captions come from `engineLabel`, so an idle or down
  card no longer reads "loaded model".
- Compose env: `ENGINE_URL` (the Strata brain, `http://jarvis-engine:8080`),
  `ENGINE_AUTH_FILE` (its Bearer key), `IGPU_URL`, `ART_URL`,
  `VOICE_MOSHI_URL`, `VOICE_ENGINE_URL`, `VOICECHAT_URL`,
  `JARVIS_REDIS`,
  `RABBITMQ_URL`, `NVIDIA_EXPORTER_URL`,
  `RESOURCED_URL`, `PROMETHEUS_URL` (the GPU history sparkline's metrics
  store, uix-10; `http://prometheus:9090`, the compose service),
  `JARVIS_CONF`, `JOBOPS_TOKENS` (the MCP token file for
  `jobops.TokensPath()`; default `/home/agent/.config/jarvis/mcp-tokens.json`,
  bind-mounted read-only), optionally `BENCH_ARTIFACTS_DIR`
  (the bench-worker artifact root the live half of `/benchmarks` scans;
  default `$HOME/.local/share/jarvis/artifacts`, matching `BW_OUT_DIR`)
  and optionally `BENCHRUN_RESULTS_DIR` (the jarvis-benchrun runs root
  its results list scans; default
  `$HOME/.local/share/jarvis/benchmarks/runs`, matching the runner's
  `$DATA/runs` — its **parent** is the runner's `$DATA`, where the
  run-a-benchmark box reads `recipes.json`/`queue.json` and writes
  `requests/*.json`, so one variable moves the whole exchange);
  `env_file: agent.env` **and `dashboard.env`**;
  `extra_hosts: host.docker.internal:host-gateway`.
- **Login: OFF by default — the LAN bypass.** `DASHBOARD_AUTH=on`
  switches the mu-9 Discord OAuth login on; off (or unset) means every
  request runs as the default owner. The old basicAuth
  (`DASHBOARD_USER`/`DASHBOARD_PASS`) is **removed** (docs/multi-user.md
  §7.1) — those env vars do nothing now. The OAuth credentials are not
  env: they live in the secrets store as `discord-oauth-client-id` and
  `discord-oauth-client-secret` (add with `jarvis-secrets add`), and
  the session key `dashboard-session-key` is generated there on first
  start. `DASHBOARD_AUTH=on` without those secrets does not fall open:
  gated pages answer a 503 setup page naming what to add, and the
  startup note says so on stderr.
- `DASHBOARD_PUBLIC_URL` (default `http://111.1.2.27:8080`) — the base
  of the OAuth `redirect_uri`; must match the URI registered on the
  Discord application. Set in the compose `environment`. Never derived
  from the request Host (a forged Host must not steer the code).
- `JARVIS_DISCORD_API` (default `https://discord.com`) — test knob:
  points the OAuth/token/@me calls at a fake Discord (used by the
  package tests and the spare-port verification below).
- Brain key file mounted at `/opt/strata-key/strata-api-key` (host
  `/var/lib/jarvis/engine`, ro).
- `PLUGIND_URL` (plg-7; compose sets `http://plugind:9120`, no default) —
  the plugin host the `/api/plugins` proxy and the plugin settings PUT
  validate against. Unset or unreachable → 502 and the /settings Plugins
  banner; nothing else degrades.
- `ELEMENTS_DIR` selects the episode and shared Claudia voice root for the
  owner-only elements API; default `~/.local/share/jarvis/elements`. The
  dashboard's existing Jarvis data mount makes this path available in the
  container. `ELEMENTS_URL` selects the elements service base for run/redo
  proxying; default `http://127.0.0.1:8091` for a host run, and deployments
  should set the compose-network service URL.
- `JARVIS_GRAFANA_URL` (default
  `http://111.1.2.27:3000/d/home-ai-dashboard`) — the shared nav's
  **Metrics** link target (the Grafana dashboard; new tab). Only set it
  when Grafana lives somewhere else than the compose default.
- `NOTES_DIR` (default `/home/agent/ai-agent-build/notes`) — the notes
  tree `/notes` serves; `JARVIS_DASHBOARD_URL` (default
  `http://111.1.2.27:8080`) — the base the page's copy-link uses. The
  notes tree is bind-mounted **read-only** from the live checkout; a
  missing mount degrades to a page that says so, it does not fail.
- `JARVIS_PG_DSN` (optional, runner-transcript-ref) — a PostgreSQL DSN for
  the job store's `jobs` table. Set: the dashboard opens a small pool
  (`internal/jobdb`, MaxConns 8) and the job page resolves
  `jobs.transcript_ref` per request (2 s timeout). Unset, or unreachable at
  start: transcript links are off (the page renders no block) and the
  dashboard starts anyway — a dead Postgres never gates the dashboard. The
  live container sets no DSN yet, so the block stays dormant until the ops
  wiring lands.
- `DASHBOARD_MODELS_FILE` — the model registry `PUT /api/settings`
  validates against (default
  `/home/agent/deploy/ai-agent-build/config/models.yaml`, the deploy
  tree, whose `config/` is bind-mounted read-only into the container at
  the same path). Reloaded per request, so a registry merge needs no
  restart; an unreadable registry makes PUT answer 500, never saves.
- `JARVIS_PLANE_BROWSE` (optional, MVW mv-6) — the Plane **browse base**
  the Machines view's link fallback builds from (`<base>/<REF>`, e.g.
  `http://111.1.2.222:8088/jarvis/browse/ELR-80`). A lease holder that is
  a Plane display id (`^[A-Z]{2,6}-\d+$`) links there; with the env unset
  the row carries no link at all (the dashboard has no other way to reach
  Plane). A holder that is a job id (12+ hex characters, or a `job-`
  prefix) links to the dashboard's own `/jobs/<id>/log` whatever this env
  says; any other holder (a person, a service name) links nowhere.
- `JARVIS_USERS_FILE` (mu-8) — the users store the /settings per-user
  section reads; default `<data dir>/users.json`
  (`~/.local/share/jarvis/users.json`, bind-mounted like the rest of the
  data dir). A missing file renders the default owner; a corrupt one
  renders a banner.
- Templates and specs are embedded at build time — a template or spec
  change needs an image rebuild.

### The notes pages

`/notes` lists every `.md` under the notes root, newest first;
`/notes/<path>` renders one with an `id` on every heading, so a section
can be linked. It exists so a job can **link** its notes instead of
saying "see notes" — Nathan reads the message on his phone and clicks
through to the text. `jarvis-notes link <file> ["<heading>"]`
(`scripts/jarvis-notes`) prints the matching URL; the anchor rule is
lowercase with every run of non-`[a-z0-9]` collapsed to `-`, and is
implemented twice — `noteAnchor()` here and `note_anchor()` in the CLI —
so change both together. Notes are never committed in a job PR, so a
GitHub link is not an option; this is the only URL that resolves while a
job is still running. Note times (the index's "Updated" column, the
file page's meta line) are emitted as an RFC3339 `data-ts` attribute and
reformatted client-side into the viewer's local timezone (standing rule:
never show raw UTC); the server-rendered text is a `… UTC`-labelled
no-JS fallback.

## Data

- Reads `~/.local/share/jarvis` (job store, kanban, plans, secrets, photo
  sidecars, the board outbox `board-outbox/` — pending/dead Plane writes,
  read-only, `GET /api/board-outbox`, `settings.json` — the plan-flow
  defaults, pf-1, plus its `users` override map, mu-8, `users.json` — the
  users store the /settings per-user section reads, mu-8, the
  `artifacts/*/index.json` bench.run index the `/benchmarks` live section
  lists — bounded scan, top-level dirs plus one level inside
  `artifacts/cap-bench.run/` (the bench-worker's default OutDir groups
  requests as `cap-<capability>/<corr>/`), newest 12 — and the
  `benchmarks/runs/*/result.json` finished-run records the page lists —
  one small file per run, newest 60 — with the run's `preflight.log` and
  `run.log` tails),
  and **writes** under `benchmarks/` (the runner's `$DATA`, the parent of
  `BENCHRUN_RESULTS_DIR`): reads `recipes.json` (what may be submitted) and
  `queue.json` (the run table; `Alive` is its mtime being under 90 s old —
  the runner rewrites it at least every 15 s, so a stale file means the
  service is down), `requests/` and `requests/rejected/` (what the runner has
  not taken or has refused), and writes `requests/<unixnano>-<submit|cancel>.json` for
  `jarvis-benchrun` to ingest on its next tick. The container never touches
  `bench.db` and never runs the runner (specs/jarvis-benchrun.md),
  `~/.local/state/jarvis` (swap-window state, logs), read-only the notes
  tree at `NOTES_DIR` and the deploy tree's `config/` (the model registry
  for settings validation).

- The elements API reads `state.json`, `published.json`, `flags.json`,
  `script.json`, `facts.json`, and `credits.json` below each episode folder,
  plus the shared `voices/claudia/` candidates. Voice selection is its only
  write: a temporary `.claudia-*.tmp` file in that directory is renamed over
  `claudia.wav`; episode files and the elements service's own state are not
  modified by the dashboard.

## Deploy

    docker compose build dashboard && docker compose up -d dashboard

`docker restart` keeps the old image. **Do not use
`scripts/install_dashboard.sh`** — it installs and starts the legacy host
unit `jarvis-dashboard.service`, which cannot bind :8080 while the
container runs.

## Verify live

The login is off, so pages answer without credentials (200):

    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/
    # the open health path (what the System map probes)
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/healthz
    curl -s http://111.1.2.27:8080/api/state | grep -o '"rabbitmq_healthy":[a-z]*'

The Machines view's end-to-end acceptance is self-contained — it builds
resourced + the dashboard, holds three named leases (chat, job, voice) on
its own instances and asserts the `/api/machines` rows, links and named
slot cubes (mv-7):

    bash scripts/mv7-live-check.sh
    # the queue plan (pq-3) and the cloud-workers setting
    curl -s http://111.1.2.27:8080/api/queue/plan | head -c 300
    curl -s http://111.1.2.27:8080/api/cloud-workers
    curl -s http://111.1.2.27:8080/api/map | head -c 200
    # the shared infra endpoints (pgq-3) — secret NAMES only, no values;
    # and the Infrastructure section is on the settings page
    curl -s http://111.1.2.27:8080/api/infra
    curl -s http://111.1.2.27:8080/settings | grep -c 'Infrastructure'
    # the endpoint remote/LAN clients are told to use (JDB t10): the API
    # answers it and the settings page shows the same string
    curl -s http://111.1.2.27:8080/api/infra | grep -o '"advertised_rabbitmq":"[^"]*"'
    curl -s http://111.1.2.27:8080/settings | grep -o 'connect to <b>[^<]*</b>'
    scripts/jarvis-infra-restart rabbitmq   # the same list, from the CLI
    # the Modes card (backlog discord-mode-switch-verify): the three
    # switches render, and agree with the CLI that writes the same keys
    curl -s http://111.1.2.27:8080/html/machine | grep -o 'full auto: o[nf]*'
    jarvis-jobs fullauto    # the same value the card shows
    # the notes pages, and that a section anchor exists in the rendered file
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/notes
    # the Errors page (eq-4): 200, "Open (N)" heading, nav link present
    curl -s http://111.1.2.27:8080/errors | grep -o 'Open ([0-9]*)'
    # the /stats page (pgq-24): 200, all four panel titles, and the SQL
    # toggle present even when the reader pool cannot connect
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/stats
    curl -s http://111.1.2.27:8080/stats | grep -c 'Runs per model, per day\|Top error first lines'
    # ...the source banner (2026-12-22): with the job store dark it must
    # say so and carry the file store's numbers, not four bare empty tables
    curl -s http://111.1.2.27:8080/stats | grep -o 'class="banner warn"\|File-backed store\|runs per day'
    # cross-check one day against the file store the banner quotes
    jarvis-jobs list --json | python3 -c "import json,sys,collections;d=json.load(sys.stdin);c=collections.Counter((j.get('state',{}).get('finished_at') or '')[:10] for j in d);print(sorted(c.items())[-3:])"
    # the Failed jobs page: 200, the store's failed tally, and the Queue
    # page's failed chip links to it
    curl -s http://111.1.2.27:8080/failed | grep -o '[0-9]* failed in the store'
    # ...the cause summary bar (counts over the whole store, one pill per
    # cause present) and a filter that narrows the table
    curl -s http://111.1.2.27:8080/failed | grep -c 'href="/failed?cause='
    curl -s 'http://111.1.2.27:8080/failed?cause=cloud-quota' \
        | grep -o 'Showing <strong>cloud-quota</strong>: [0-9]*'
    curl -s http://111.1.2.27:8080/html/jobs-section \
        | grep -o 'class="jobcount jobcount-failed" href="/failed"'
    # the Parked jobs page: 200, the store's parked tally, the reason and
    # age breakdown, and the Queue page's held chip linking to it
    curl -s http://111.1.2.27:8080/parked | grep -o 'parked in the store'
    curl -s http://111.1.2.27:8080/parked \
        | grep -oP '(?<=class="pill )[^"]*">[0-9]+ (dep-blocked|held|no reason recorded)'
    curl -s http://111.1.2.27:8080/parked | grep -c 'href="/jobs/'   # rows link to the job log
    curl -s http://111.1.2.27:8080/html/jobs-section \
        | grep -o 'class="jobcount jobcount-held" href="/parked"'
    # the resources page (uix-7): 200, the client-side mount point, and
    # the nav link (the bars themselves need /api/resources — uix-6)
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/resources
    curl -s http://111.1.2.27:8080/resources | grep -c 'id="resources-root"'
    # the GPU history sparkline's source (uix-10): 200 with points, or 502
    # when Prometheus is down (then the sparkline just keeps its last line)
    curl -s 'http://111.1.2.27:8080/api/resources/history?device=gpu' | head -c 200; echo
    # the Machines view (MVW): the rendered page's mount point, and the JSON
    # feed's errors array (always present)
    curl -s http://111.1.2.27:8080/machines | grep -c 'id="machines"'
    curl -s http://111.1.2.27:8080/api/machines | head -c 200; echo
    curl -s http://111.1.2.27:8080/notes/conversations/agent-2026-12-12.md \
        | grep -c 'id="00-55-elr-80-b3-after-gate-a-sonnet"'
    # the Channels page (plg-18): 200, and the list API answers
    # (read-only history until the message-board plugin is on)
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/channels
    curl -s http://111.1.2.27:8080/api/channels | head -c 200
    # the settings API (pf-1): GET answers the defaults; a PUT with a
    # bad id is a 400 naming the field
    curl -s http://111.1.2.27:8080/api/settings
    curl -s -o /dev/null -w '%{http_code}\n' -X PUT \
        -d '{"default_planner":"no-such-model"}' http://111.1.2.27:8080/api/settings
    # the settings page (pf-2): 200, the form, and the enabled planner
    # models offered as options (their registry ids in the markup)
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/settings
    curl -s http://111.1.2.27:8080/settings | grep -c 'id="settings-form"'
    curl -s http://111.1.2.27:8080/settings | grep -o 'qwen4-35b-a3b' | head -1
    # the per-user section (mu-8): one row per users.json record
    curl -s http://111.1.2.27:8080/settings | grep -c 'data-uid='
    # the users page (mu-6): 200, the wizard's password field and the
    # portal checklist; the API lists the records without token values
    curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/users
    curl -s http://111.1.2.27:8080/users | grep -c 'type="password"'
    curl -s http://111.1.2.27:8080/users | grep -c 'discord.com/developers/applications'
    curl -s http://111.1.2.27:8080/api/users | head -c 200

# the owner-only elements list and, for an existing episode, a ranged file
curl -s http://111.1.2.27:8080/api/elements | head -c 300
curl -s -H 'Range: bytes=0-9' -o /dev/null -w '%{http_code}\n' \
  http://111.1.2.27:8080/api/elements/<slug>/file/poster.jpg

Open the changed page from another device on the LAN — the browser must
prompt for the login and accept it.

To check the login itself without touching the live container, run the
binary on a spare port with the switch on and a fake Discord (the
`JARVIS_DISCORD_API` knob), driving the whole flow with curl:

    go build -o /tmp/dash ./cmd/dashboard
    # fake Discord + temp data dir + users file (partner = member) …
    DASHBOARD_ADDR=127.0.0.1:8099 DASHBOARD_AUTH=on \
      JARVIS_DISCORD_API=http://127.0.0.1:8098 \
      DASHBOARD_PUBLIC_URL=http://127.0.0.1:8099 \
      JARVIS_DATA_DIR=/tmp/dashdata JARVIS_USERS_FILE=/tmp/dashdata/users.json /tmp/dash &
    curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8099/healthz   # 200, always open
    curl -si http://127.0.0.1:8099/ | head -1                                # 302 → /auth/login
    # follow /auth/login?next=… against the fake Discord, post the code to
    # /auth/callback with the state cookie, keep the jarvis_session cookie:
    curl -s -c /tmp/cj -b /tmp/cj -o /dev/null -w '%{http_code}\n' \
      -L "http://127.0.0.1:8099/auth/callback?code=x&state=<state>"          # 302 → /
    curl -s -b /tmp/cj http://127.0.0.1:8099/api/me                          # the member
    curl -s -o /dev/null -w '%{http_code}\n' -b /tmp/cj \
      http://127.0.0.1:8099/api/settings                                     # 403 (member)
    # owner-only pages 200 for the owner session; another user's job id 404s.

## Failure modes

- **No broker named = the dashboard does not start** (JDB t6). The
  broker URL comes from `queue.ResolveURL()` — `$RABBITMQ_URL`, else the
  shared settings' RabbitMQ endpoint. The old hard-coded
  `amqp://jarvis:jarvis-local@localhost:5672` fallback is gone, so a
  stack that names neither source fails at startup with the resolver's
  own message on stderr and exit 1, rather than serving a queue tile
  pointed at a broker nobody configured (the kshadow tile it used to
  serve went with the 2026-12-15 Kafka retirement, PR #701). Compose sets
  `RABBITMQ_URL` inline for this service, so the deployed dashboard is
  unaffected.
- **/stats with Postgres unreachable is a page of errors, never a 500**
  (pgq-24). If the reader DSN cannot be built (no settings, missing
  `postgres-reader` secret) or the pool cannot ping, each panel renders
  its error line **and its SQL** — the query text is the answer a reader
  wants even when the data cannot be fetched. The failure is not cached:
  the next request retries the open.
- **The login switch without the OAuth secrets is a setup page, not an
  illusion.** `DASHBOARD_AUTH=on` with `discord-oauth-client-id` /
  `-secret` missing from the secrets store: gated pages answer a 503
  page naming the missing secret (and `authStartupNote` says so on
  stderr at start). It is deliberately not fail-open — the pre-mu-9
  behaviour (open + a warning) was an illusion of protection. `/healthz`
  stays open so the System map and stack probes never break.
- **One internal caller still breaks when the login goes on.**
  `scripts/memory_service.py` reads
  `http://127.0.0.1:8080/api/pending` (container `jarvis-memory`) with
  no credentials — it will 401 once `DASHBOARD_AUTH=on`. Give the feeder
  a path (a service credential or an exempt route) **before** flipping
  the switch. The other pre-mu-9 casualty is resolved:
  `internal/notifier`'s `/api/approvals?id=…&action=…` URLs are clicked
  by a human, and the login now answers them with a 302 to
  `/auth/login?next=…`, which returns to the URL after login.
- **The session key is generated, never rotated.** `dashboard-session-key`
  is created on first start and reused; deleting it from the secrets
  store invalidates every session (everyone logs in again) and mints a
  new key. A removed or disabled user's cookie stops working at once —
  the session is re-resolved against `users.json` per request.

- Stale binary in the container after a merge (2026-10-26, 11-08).
- Go 1.26 `{{template "x"}}` without `.` renders with nil data — pass `.`
  explicitly (2026-11-06).
- `getPendingQueues` used autoAck and destroyed pending jobs on every
  render (fixed 2026-11-05, PR #169).
- RabbitMQ connection was never started, silently disabling queue views
  (fixed 2026-11-08, EVB-10).
- A dead AMQP link was reported as "RabbitMQ unreachable" forever (fixed
  2026-12-09): `queue.Conn.IsClosed` only reports a close *we* initiated,
  so after a broker restart or network blip every path guarded by it kept
  poking the dead channel — `getQueueDepths` skipped all failed inspects
  and returned `(nil, nil)` (empty queues, no log line), and nothing ever
  reconnected; only a dashboard restart helped. All rabbit paths now go
  through `Server.rabbit()`, which reconnects a `Dead()` connection in
  place, lazily starts one when `StartRabbitMQ` failed at boot, and
  `getQueueDepths` surfaces a total inspect failure as an error. Live
  check: `curl -s http://111.1.2.27:8080/api/state` →
  `"rabbitmq_healthy": true`, and `rabbitmqctl list_connections` shows a
  connection from the dashboard's IP.
- `renderSection` swallowed the `ExecuteTemplate` error (bare 500, no
  log) and a handler once passed an un-called closure as the template
  data — "can't evaluate field At in type func() interface {}"
  (2026-11-22). The render error now goes to stderr; pass the data map
  itself, never a closure.
- A link that says "see notes" without a URL is a dead end for the owner
  (2026-12-12, ELR-80): the notes were not reachable from anywhere
  outside the box, because they are deliberately never committed. Hence
  `/notes` and `jarvis-notes link`.
- The dashboard container has no docker CLI and no docker socket, so
  `docker inspect`-based status can never work in it — the `/logs` page
  status bar was permanently "unknown" until 2026-12-09, when it became
  health-probe based (model/context/loaded parsed from the engine's
  `/health`). Do not re-add container-state probing without mounting the
  socket (root-equivalent; not planned).
- The Phase-6 basicAuth middleware (2026-10-22) sat dead for ~7 weeks:
  `DASHBOARD_USER/PASS` were written to `~/.config/jarvis/local.env`,
  which no compose service loads — the LAN dashboard answered 200 with no
  login (found 2026-12-12, fixed by wiring `dashboard.env` into the
  dashboard's `env_file`). A middleware that activates on env presence is
  only as good as its wiring: check the env actually reaches the
  container (`docker exec jarvis-dashboard env | grep DASHBOARD_`), not
  just that the code exists.
- **The /users Test button probes Discord from the container.** The
  dashboard image (debian:trixie-slim) has no curl/wget, so egress to
  `discord.com` cannot be checked from inside it before merging; a
  blocked egress shows up only as "● offline — Discord API unreachable:
  dial tcp …" on every test. The probe is server-side and carries the
  token in the `Authorization` header only — the token never travels in
  a URL the probe could leak (mu-6).
- **A corrupt `users.json` shows a banner, never a 500.** GET /users
  renders the warning and an empty list; POST /api/users refuses with
  "users store unreadable, not touching it" and writes neither the
  secret nor the record. The file is never overwritten until it parses
  (mu-6).
- **No Postgres, no transcript link — never a broken job page.**
  `JARVIS_PG_DSN` unset, the database down at start, a per-request query
  timeout or error: the lookup answers "" (the failure is logged) and
  `/jobs/{id}` renders without the transcript block. The Round notes block
  reads the job's files only and is unaffected; the transcript contents are
  never read or served from the dashboard either way.

- The elements API rejects invalid slugs and unknown redo stages before any
  proxy or filesystem operation. File paths are checked segment by segment;
  literal and percent-encoded `..` traversal both return 400 before ServeMux
  can clean the URL, and a symlink cannot escape the episode root. A missing
  episode file or voice candidate returns 404, while an unreachable elements
  service returns 502 with the `elements service unreachable:` error.

## Waiting page

`GET /waiting` (linked from the nav) shows how many local worker places
are in use, then every job that is not moving: working jobs that hold a
place, loop claims nobody is working, waiting jobs with what they wait
for, and parked or blocked jobs.

Each waiting row's reason (`waitReason`, `internal/dashboard/waiting.go`)
says four things: the correlation ids it waits for and their job statuses,
the runtime's own `wait_reason` in words (`operation`, `approval`, `model`,
`child`, `user`; an unrecognised value passes through), the yielding round's
note, and **whether the wait ends on its own** — `due back in <d>` while the
`wait_until` deadline is ahead, `deadline passed <d> ago and it has not been
woken` once it is behind (the switchboard's timeout pass is overdue or not
running; the same condition `Store.StalledWaiting` reports to the picker),
or `no deadline: it will not time out on its own`. That last case is real:
`Store.Yield` always sets a future deadline (invariant 2) but a loopd park
carries none, and the switchboard skips deadline-less waits by design —
`review-bd2eea97` waited nine hours on an operation with no recorded reason
before this line existed. Durations use the page's own buckets (minutes,
hours+minutes, days), never a wall time.

`POST /api/waiting/resolve`
`{action: requeue|park|cancel, jobs: [{id, from}]}` acts on them —
owner only, JSON body only; a job whose status changed since the page
loaded is refused (409) and the rest still apply.

Open questions from jobs are listed first on `/waiting`, each with an
answer box and how long it has been waiting (`askedAgo`, a duration —
never a wall time), and every page shows a red bar and a count while one
is open. `GET /api/questions`, `POST /api/questions/answer` `{id, answer}`
(JSON only; a member sees and answers only their own). A sent answer
turns its block green in place and holds the 30s auto-refresh for 90s so
the confirmation is readable — an answered question is no longer in the
open list, so the next refresh would drop it unread.

Actions on `/waiting` (`POST /api/waiting/resolve`): `requeue`, `park`,
`cancel` (the Kill button), `revive` (a killed or failed job back to
ready) and `investigate` (the Try to resolve button: queues an
`unstick-<job>-<time>` local fix job, one open per job). A running job is
stopped from its job page instead.
