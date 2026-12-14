# Friendlier dashboard: settings sections and the cluster resource view (DSH)

Nathan (voice, 2026-12-13) asked for two things on the dashboard:

1. **Settings.** `/settings` exists (plan-flow defaults, the GPU priority
   list, the error queue; mu-8 adds per-user priority, PR #445 open). Many
   tasks now want settings of their own on a web page. This plan makes a
   **standard way for a feature or a plugin to add a settings section**, and
   a **clear menu of all settings** in one place.
2. **Resources.** A graphical, intuitive, easy-on-the-eyes page showing the
   cluster's resources as **buckets/bars**: VRAM (and unified RAM) per
   machine and per GPU, with **who** and **what** (user, job, model) is using
   each slice, **live**. Multi-user aware (owners on leases, mu-4) and ready
   for more machines (the M1 Max node, plan MAC).

Written against origin/main `2cd2b7f` (2026-12-14). Epic: **DSH-1**, Plane
project "Friendlier dashboard: settings sections + cluster resources"
(identifier **DSH**, created by this job).

## The frame this fits

Nathan's framing (2026-12-13, whole plan): **Jarvis is an operating system
around the AI.** There is one job queue, and a worker system that uses any
amount of VRAM anywhere on the network as **slots** — the 4090 box, the iGPU,
the M1 Max, more later. Bots take jobs from the queue and run them in
whatever slot fits.

Both halves of this plan follow from that:

- **A new machine adds slots to the same scheduler.** The resource view is
  therefore a view of **resourced's ledger**, not a new inventory: machines
  are where the ledger's devices live, slices are leases, and "free" is what
  no lease holds. Nothing here grows a private notion of capacity.
- **New behaviour arrives as a plugin on the event bus.** The settings
  standard is the same declaration a plugin manifest uses (PLG-1), so a
  plugin's settings are *a section like any other*, rendered by one generic
  renderer — not a hand-written page per plugin.
- **Nothing gets a private queue or a private scheduler.** The page reads
  the one ledger and the one job store. It writes nothing except settings.

## What exists today (checked live 2026-12-14)

**`/settings`** (`internal/dashboard/templates/settings.html`, 323 lines, one
form): a `.card` per group — "Plan-flow defaults" (planner / executor /
cloud executor dropdowns from the registry, cloud tags, effort select, and
the **GPU priority** drag list, pf-7) and "Errors" (eq-2: fixer, wait
minutes, enabled). Save PUTs the whole document to `/api/settings`
(pf-1). No menu, no per-section save, no roles beyond `requireOwner`.

**The machine panel** (`/html/machine`, HTMX every 5 s,
`templates/sections.html` `machine-section`): loaded engines, host RAM/load/
disk, a VRAM card (`free / total GB · W`, from the nvidia exporter), resourced's
measured-VRAM overlay (EVB-28), the swap window, the lease list per device
(`holder (capability) · GB · since`, **no owner** — PR #472 open adds it),
cap depths and waiting jobs. Times are rendered `data-at` + `.js-local-time`
so the viewer's browser localises them.

**resourced `GET /state`** (live, `172.17.0.1:9104`):

```
devices: [{name: cpu|gpu|igpu, present, vram_total_mb, ram_total_mb, cores, last_report}]
leases:  [{id, holder, capability?, device, vram_mb, ram_mb, preemptible, since, queued_at?}]
queued:  [same shape]
stream_active: bool
window:  {open, opened_at, reason, last_tick, cap_depths{…}, brain_back_at, voice_until?, …}
```

Live values on the box: `gpu` 24564 MB total, lease `l1` holder `brain`
24176 MB; `cpu` 125645 MB RAM with three worker leases (64 / 800 / 4096 MB);
`igpu` 125645 MB RAM, no lease.

**Gaps this plan has to design around** (all verified, not assumed):

- `internal/resources.Lease` **has** `Owner string` (mu-4, PR #442 merged)
  and `Request` accepts it, but **no live lease carries one** — the
  capability workers do not send it (`internal/capworker.LeaseSpec` has no
  Owner field, `lease.go:46`), so only voice windows stamp an owner
  (`cmd/resourced/main.go:425`, default `nathan`).
- **No `slot` field** on leases. Per-slot brain leases are lw-4 (PR #451,
  open, conflicting with main).
- **No node concept**: `config/nodes.yaml` does not exist yet (mac-3), and
  `/state` `devices` has no `node_state`, `arch`, `os`, `mem_total_mb`,
  `wired_limit_mb`, `slots_total`, `slots_free`, `power` or
  `last_heartbeat`. mac-node-plan §8 names those exact fields and says
  "dash-plan-1's resources page reads exactly these fields" — so this plan
  is the consumer, and mac-3/mac-4/mac-9 are the producers.
- **No plugin host yet**: `internal/plugin` and `internal/plugins` do not
  exist. PLG (PR #463, merged) plans them, including a generated Plugins
  section on `/settings` (plg-7) with its own field-renderer table.
  **This plan generalises plg-7's idea instead of competing with it**: one
  section declaration, one field vocabulary, one renderer; plg-7 becomes
  "register a section from a manifest" (card dsh-5).
- The dashboard container mounts `/config:ro` (`docker-compose.yml`) and
  already reaches resourced (`RESOURCED_URL=http://host.docker.internal:9104`)
  and the nvidia exporter (`NVIDIA_EXPORTER_URL=http://nvidia-exporter:3001`).
  It does **not** reach Prometheus, and this plan keeps it that way: history
  stays in Grafana, the page is live-only.
- No JS chart library is vendored; htmx comes from unpkg, `map.html` draws
  hand-rolled SVG, `moebench.html` draws CSS charts. The resource view uses
  **CSS flex bars only** — no new dependency.

**Open PRs on this ground** (do not duplicate; read before building):
#472 owner in the queue page's lease panel, #451 lw-4 per-slot leases +
`local_workers`, #445 mu-8 per-user priority, #478 Grafana nav link.

## Part 1 — Settings: one standard, one menu

### 1.1 The section declaration

A new package `internal/settings/section` holds **only** the declaration,
its validation and value coercion — no HTML, no HTTP. The dashboard owns
rendering (as in PLG, where the manifest is data and the page is the
dashboard's).

```go
package section // internal/settings/section

type Kind string
const (
    KindForm   Kind = "form"   // fields bound to paths under settings.json
    KindRemote Kind = "remote" // fields come from a live source; saved by their own endpoint
    KindLink   Kind = "link"   // a pointer at an existing page; no fields, no save
)

type Role string
const (RoleOwner Role = "owner"; RoleMember Role = "member"; RoleAny Role = "any")

type Type string
const (
    TypeBool Type = "bool"; TypeInt Type = "int"; TypeString Type = "string"
    TypeStrings Type = "strings"; TypeEnum Type = "enum"; TypeModel Type = "model"
)

type Field struct {
    Key     string // [a-z0-9_]; unique inside the section
    Label   string
    Help    string
    Type    Type
    Default any
    Min     int      // int only
    Max     int      // int only
    Options []string // enum only
    Role    string   // model only: the registry role the id must carry
    Path    string   // form only: dotted path under settings.json, e.g. "error_fixer"
    Widget  string   // optional: a named custom renderer ("gpu_priority", "")
}

type Section struct {
    ID      string   // [a-z0-9-]; the anchor, the URL fragment, the PUT path
    Title   string
    Summary string   // one line in the menu
    Kind    Kind
    Role    Role     // who may see and save it
    Order   int      // menu position; ties broken by Title
    Fields  []Field  // form, remote
    Link    string   // link: a dashboard path, e.g. "/secrets"
    Source  string   // remote: the source key, e.g. "plugind"
    Save    string   // remote: the endpoint that takes the values
}

type Set []Section
func (s Set) Sorted() Set          // by Order, then Title
func (s Set) IDs() []string
func (s Set) ByID(id string) (Section, bool)

func Validate(s Section) error     // id charset, kind-required fields, field keys/types/bounds
func ValidateSet(ss Set) error     // unique ids, no duplicate field keys inside a section
func Coerce(f Field, raw any) (any, error)   // "3" → 3, "a,b" → []string{"a","b"}
func ValidateValues(s Section, vals map[string]any, reg *registry.File) error
```

`Validate` rejects, per kind: a `form` with a field that has no `Path`, a
`remote` with no `Source` or no `Save`, a `link` with fields, an `enum` with
no `Options` or a `Default` outside them, an `int` with `Min > Max`, a
`model` with no `Role`, an unknown `Type`, and an id or key outside
`[a-z0-9_-]` / `[a-z0-9_]`. `ValidateValues` additionally checks a `model`
id against the registry (exists, enabled, carries `Role`) — the same rule
`settings.Validate` applies today, so a section cannot accept a default the
registry would refuse.

The field vocabulary is **deliberately the one PLG-1 declares** for plugin
manifests (`plugin.Field`: Key, Label, Help, Type, Default, Min, Max,
Options, Role). When `internal/plugin` lands it should be
`type Field = settingssection.Field` (a type alias), so a plugin manifest
and a built-in section are the same data and plg-7's renderer table is this
renderer. dsh-5 records that hand-off; it does not block on it.

### 1.2 Section kinds

| kind | fields come from | saved by | example |
|---|---|---|---|
| `form` | `settings.json`, by each field's `Path` | `PUT /api/settings/{id}` | plan-flow defaults, Errors, GPU priority |
| `remote` | a live source the dashboard fetches (`PLUGIND_URL/plugins`) | the source's own endpoint (`/api/settings/plugins/{id}`) | Plugins (plg-7) |
| `link` | nothing — the menu points at a page that already exists | nothing | Secrets, Users, Error queue, Resources |

`link` is the piece that makes the menu honest: Nathan sees **everything**
settings-shaped in one list, and a section that is really a page says so
instead of being duplicated into a form.

### 1.3 The menu and the page

`/settings` becomes a shell: the shared top nav (`templates/nav.html`,
unchanged), a **left menu** of sections, and a content area that renders one
section at a time.

- `GET /api/settings/sections` (owner sees all, member sees `Role != owner`)
  → `{"sections":[{"id","title","summary","kind","role","order","link","fields":N}]}`.
  This is the menu's data and the contract a plugin host reads.
- `GET /html/settings/{id}` renders one section fragment
  (`templates/settings-section.html`) from the registry: the title, the
  summary, the fields through the generic renderer, and a Save button. An
  unknown id is 404; a section the viewer's role may not see is 403 (the
  same shape `requireOwner` answers).
- `GET /settings` renders the shell + the menu, and loads the first section
  (or the one in `#/id`) client-side. Deep links: `/settings#gpu-priority`,
  `/settings/errors`. The fragment is also fetchable on its own, so a page
  can embed one section (`<div hx-get="/html/settings/errors">`).
- The generic field renderer maps the six field types to inputs exactly as
  PLG-7's table does (bool → checkbox, int → number with min/max, string →
  text, strings → comma-separated text, enum → select, model → select of the
  enabled registry models carrying `Role`), plus `Widget` for the two things
  a plain input cannot do: `gpu_priority` (the existing drag-to-reorder
  list, moved as-is) and `model` with a cloud-driver option (the error
  fixer's today behaviour, which keeps `claude-opus-5-5` selectable even
  though it is planner-only — the section declares `Role: "executor_or_cloud"`
  … no: it declares the field `Widget: "fixer"` and the renderer offers
  executor models + the cloud drivers, which is what eq-2 shipped).

### 1.4 Saving

- `PUT /api/settings/{id}` (owner unless the section says `member`): body
  `{"values": {key: value}}`. The dashboard loads the document, applies
  only the section's `Path`s, runs `settings.Validate` + the registry check
  for the whole document (so a section cannot save the file into a state
  another section would reject), writes atomically (`settings.Save` already
  does) and returns the stored document. A bad value is 400 naming the
  field, as today.
- The whole-form `PUT /api/settings` (pf-1) **stays** for compatibility, and
  changes in one way: it **keeps every top-level key it does not own**.
  Today an unknown key in the file is dropped on save — that is the bug
  plg-3 calls out for `plugins`. Fixing it here once means a `remote`
  section's storage survives a form save. (plg-3's "a fix that comes with
  it" is then already done; if plg-3 lands first, this is a no-op check.)
- A `remote` section's Save goes to its own endpoint (`Save`), which writes
  the same file under its own key. Both paths go through
  `settings.Load` → mutate → `Save`, so the file is never written from two
  places at once; the mtime re-read pattern resourced uses is the precedent.

### 1.5 Roles

`requireOwner` gates the page today. The registry adds `Role` per section:
`owner` (Secrets, Users, GPU priority — they change how the machine serves
everyone), `member` (a user's own preferences, e.g. mu-8's per-user priority
once it lands), `any` (read-only reference). The menu filters server-side;
`/html/settings/{id}` re-checks, because a fragment can be fetched direct.
With `DASHBOARD_AUTH=off` (today's default) every request is `nathan` with
the owner role, so nothing changes on the box until mu-9's login is on.

### 1.6 Adding a section: the recipe

`docs/settings-sections.md` (card dsh-4) is the contract, and it is short:

1. Declare a `section.Section` in the feature's own package (or in
   `internal/dashboard/settings_sections.go` for a dashboard built-in).
2. `form` → give each field a `Path` under `settings.json`; add nothing
   else. The renderer, the menu entry, the save endpoint and the validation
   come free.
3. `remote` → name a `Source` and a `Save`; the dashboard fetches and the
   endpoint validates.
4. `link` → name the page.
5. Update the spec of the service whose settings these are, in the same PR.
6. A plugin does 1–3 from its manifest: PLG's `Manifest.Settings []Field`
   **is** a section's fields, and the Plugins section is one `remote`
   section per plugin (plg-7).

The worked example in the doc is a hypothetical `voice` section (call
minutes, the engine choice, the wake word) declared in six lines, so the
next feature does not have to guess.

## Part 2 — Resources: the cluster as buckets

### 2.1 The data contract

The page reads four things, all of them existing or already planned, and
writes nothing:

| source | what it gives | status |
|---|---|---|
| resourced `GET /state` | devices with totals, leases (holder, capability, device, MB, since, **owner**), the queued FIFO, the window | live |
| `config/nodes.yaml` | machine identity: id, arch, os, engine model, slots, `allow_owners`, node state | mac-3 (not built) |
| nvidia exporter `/metrics` | the box's GPU used/total MB and watts (`nvidia_gpu_mem_used_mb`, `nvidia_gpu_mem_total_mb`, `nvidia_gpu_power_w`) | live, already probed by `machine.go` |
| the job store + engine probes | running jobs (id, title, driver, owner, model) and the model each engine has loaded | live |

resourced stays the **source of truth for who holds what**: a slice is a
lease. The exporters give the physical totals and the live utilisation the
ledger does not measure; the job store gives the job behind a slot.

### 2.2 Machines, devices, slots — the mapping rule

Today resourced's `devices` are `cpu`, `gpu`, `igpu` — all on one machine.
The page groups them into machines with one rule, so it works before and
after the Mac arrives:

- a device whose name starts with `remote:` belongs to the node with that
  id (`remote:mac-m1` → the node `mac-m1` from `config/nodes.yaml`);
- every other device belongs to **the box** (`id: box`, `arch: amd64`,
  `os: linux`, `state: up`), which is always present and needs no registry
  entry;
- a node in `config/nodes.yaml` with no device in `/state` yet renders as a
  card in its last known state (`away`, `draining`), greyed, with its
  heartbeat age — a machine that left is still part of the cluster picture.

**Slots.** A brain slot is a lease on a device with a `slot` number (lw-4,
#451). Where `slot` is absent the device renders as one bucket with no slot
numbers, and the card shows `slots — ` rather than inventing them. Where
`slots_total`/`slots_free` are present (mac-4) the card shows
`slots 3/8 used`.

### 2.3 The snapshot API

`GET /api/resources` (and the fragment `GET /html/resources`) answer one
document:

```json
{
  "generated_at": "2026-12-14T13:20:16Z",
  "totals": {
    "vram_total_mb": 24564, "vram_used_mb": 24176, "vram_free_mb": 388,
    "ram_total_mb": 251290, "ram_used_mb": 4960,
    "slots_used": 0, "slots_total": 0,
    "waiting_mb": 6144, "waiting_jobs": 3, "longest_wait_s": 42
  },
  "machines": [
    {
      "id": "box", "name": "the box", "arch": "amd64", "os": "linux",
      "state": "up", "local": true, "power_w": 61.5,
      "devices": [
        {
          "name": "gpu", "kind": "vram",
          "total_mb": 24564, "used_mb": 24176, "free_mb": 388,
          "slots_total": 0, "slots_free": 0,
          "slices": [
            {"lease_id": "l1", "holder": "brain", "owner": "nathan",
             "display_name": "Nathan", "capability": "", "tenant": "brain",
             "job": "", "job_title": "", "model": "qwen4-35b-a3b",
             "slot": -1, "vram_mb": 24176, "ram_mb": 0,
             "since": "2026-12-14T03:25:15Z", "preemptible": false}
          ],
          "queued": [
            {"lease_id": "l2", "holder": "llm.small", "owner": "nathan",
             "capability": "llm.small", "vram_mb": 6144, "ram_mb": 0,
             "wait_s": 42, "position": 1}
          ]
        }
      ],
      "window": {"open": false, "reason": "no queued GPU work", "age_s": 0},
      "jobs": [
        {"id": "rb-plan-1", "title": "Plan: the automatic PR review bot",
         "driver": "local", "owner": "nathan", "status": "running",
         "model": "qwen4-35b-a3b"}
      ]
    }
  ],
  "warnings": ["igpu: no lease held"]
}
```

Rules the aggregator (`internal/dashboard/resources.go`, card dsh-7) keeps:

- every probe runs with the existing 2 s `probeTimeout`
  (`machine.go`), all in parallel; **a dead source is a `warnings` entry,
  never a 500**. resourced down → the page says "ledger down" and shows the
  exporters' totals with no slices. The nvidia exporter down → `vram`
  totals from resourced's `devices` instead, marked stale.
- `tenant` is derived from the holder the way resourced's priority list
  derives it (`game`, `voice`, `photo`, `capability`, `round`, `chat`, plus
  `brain` for the standing engine lease) — one function,
  `tenantOf(holder)`, shared with the queue page's lease rows so the two
  never disagree.
- `owner` is resolved with `users.Resolve` (empty → `nathan`) and matched
  with `users.Get` for the display name; an id with no record renders as the
  raw id, because a lease from an unknown user is a fact worth seeing.
- `waiting_mb` / `waiting_jobs` / `longest_wait_s` come from `/state`'s
  `queued` FIFO: the memory the queue is asking for and the oldest wait.
  This is the number that tells Nathan the cluster is undersized.
- No caching beyond what the probes already do; the fragment is fetched
  every 5 s like `/html/machine`.

### 2.4 Attribution: who, what job, what model

Three levels, and the plan is honest about which one is available today:

1. **Who** — `owner` on the lease (mu-4). Exists in the ledger, **not sent
   by the capability workers today**: `internal/capworker.LeaseSpec` has no
   Owner and its POST body (`lease.go:124`) omits it. Card dsh-6 adds
   `Owner` to `LeaseSpec`, sends it, and takes it from the delivery's job
   owner (falling back to the worker's configured owner, then `nathan`), so
   a member's capability work is attributed to them. Voice windows already
   stamp it (`X-Owner`).
2. **What job** — a lease that belongs to one job carries `job`. That is the
   **slot** lease (lw-4, #451): a local round leases a brain slot and knows
   its job id. Capability leases are held by the *worker* across many
   deliveries, so they legitimately have no job — the page shows the worker
   and the capability instead, and the machine card lists the **running
   jobs** from the job store (`jobs[]` above) so "what is running on this
   machine" is answered without pretending a lease is a job. dsh-6 adds the
   optional `job`/`model` fields to `resources.Request`/`Lease` and to
   `/state` so lw-4's path can stamp them; the dashboard renders them when
   present.
3. **What model** — the model the engine has loaded, from the engine probe
   `machine.go` already runs (`probeEngine`), shown on the device row and on
   the brain slice; a slot lease's own `model` when it carries one.

### 2.5 The page

`/resources`, nav link **Resources** (before Settings), one page, no tabs:

- **Summary strip** (four tiles, CSS only): VRAM `used / total` across all
  machines; RAM `used / total`; slots `used / total` (or `—` when no node
  registry); **waiting** — MB asked for and the longest wait. The waiting
  tile turns amber above 25% of free VRAM and red when a job has waited
  longer than the window bracket (~2 min), because that is the moment the
  cluster is the bottleneck.
- **One card per machine.** Header: name, `arch/os`, a state dot
  (up / draining / away / unknown — the same tone vocabulary as the machine
  panel: `--green`, `--purple`, `--red`), power when known, and for a node
  its heartbeat age.
- **One bar per device** inside the card — the bucket view Nathan asked
  for. A single horizontal bar, `total_mb` wide, made of:
  - one **segment per lease**, width `MB / total_mb`, coloured by **owner**
    (a stable palette of eight muted colours keyed by user id, so a person
    keeps their colour across machines and refreshes);
  - the **queued** demand as a hatched segment at the right end (what the
    FIFO is asking for, not what is held);
  - **free** space as the muted remainder, labelled `3.9 GB free`.
  A segment shows its owner's display name when it is wider than 8% of the
  bar, otherwise nothing (the tooltip and the table carry it). Each segment
  is focusable (`tabindex="0"`) with an `aria-label` spelling out the whole
  slice, and a `title` tooltip: holder · capability · tenant chip · owner ·
  job (linked) · model · MB · since (viewer-local).
- **A slice table under each bar** — because eight 2% segments are not
  readable as a picture. Columns: owner, tenant, holder, capability, job
  (link to `/jobs/<id>` when there is one), model, MB, since. This is also
  the accessible fallback for the bar.
- **The swap window** (box only) as a chip on the machine header:
  `window open — photo batch, 42s`, using the window state resourced already
  reports.
- **Empty and degraded states are first-class**: no leases → "nothing held —
  the whole bucket is free"; resourced down → one banner line and the
  exporter totals; no nodes.yaml → one machine card and a muted footnote
  "one machine; `config/nodes.yaml` adds more" (mac-3).
- **Look**: the dashboard's existing dark palette and CSS variables
  (`--bg`, `--card`, `--border`, `--muted`, the tone colours), `.section` /
  `.section-title` / `.card` classes, 8 px radii, no gradients, no animation
  beyond a 200 ms width transition. "Easy on the eyes" means: muted slices,
  one accent per owner, generous whitespace, and no chart junk — the bars
  are the whole graphic.
- **No new dependency**: htmx (already loaded from unpkg) and CSS. The bars
  are `<div>`s with percentage widths; the hatching is a repeating-linear-
  gradient.

### 2.6 Live refresh and viewer-local times

`hx-get="/html/resources" hx-trigger="load, every 5s"`, the same pattern as
`/html/machine`, with `htmx:afterSwap` → `renderLocalTimes` (already in
`index.html:878`) so every `data-at` instant renders in the viewer's
timezone. The fragment carries no nav strip (fragments never do). A refresh
that fails keeps the last good render (htmx's default) and the banner from
`warnings` appears.

### 2.7 Multi-user: what a member sees

The privacy rule is `docs/multi-user.md` §6 — a member sees their own jobs,
the owner sees all. Applied here, **server-side, never in JS**:

- **owner**: every slice with its owner, job id and title, model, and the
  queued FIFO with owners.
- **member**: the bars and totals (capacity is not private), their own
  slices in full, and every other user's slice **collapsed into one
  "another user" segment** with no job id, no title and no model. The slice
  table lists their own rows only.
- The mask is applied in the aggregator (`resources.go`), so
  `/api/resources` and `/html/resources` cannot leak it, and a test asserts
  a member's response contains no other user's job id.

### 2.8 Degrading: one machine, no slots, no registry

The page must be correct on the box today, with one machine, no `slot`
fields, no `owner` on most leases and no `config/nodes.yaml`. Every field
above is optional in the renderer; the card for the box is the only card
until mac-3 lands, and the "waiting" tile is the one that already earns its
place (three queued leases on the box right now).

### 2.9 History stays in Grafana

The page is live-only. Trend, per-day and per-month views belong to Grafana
(`docker/monitoring/grafana/provisioning/dashboards/dashboards/`), which
already scrapes resourced (`resourced_leases_vram_mb`,
`resourced_leases_active`, `resourced_queue_depth`,
`resourced_device_vram_total_mb`) and the nvidia exporter. A Grafana board
for the cluster is a **later** card (§ Later), not part of this plan: the
dashboard container has no route to Prometheus and this plan does not add
one.

## Decisions for Nathan

1. **Bar colour: by owner** (default) — Nathan asked *who*; the palette is
   small and stable. The alternative is colour by tenant (the scheduler's
   vocabulary: game/voice/photo/capability/round/chat), which shows
   preemption pressure but not people. One CSS variable switch, so flipping
   it later is cheap. **Default: owner, with the tenant as a chip.**
2. **`/resources` is a new page, not a replacement for the machine panel**
   on the queue page. The panel stays (it is the round's context); the new
   page is the cluster view. PR #472 (owner in the panel's lease rows) is
   independent and stays independent.
3. **The resource page is owner-and-member readable** (members see masked
   slices), not owner-only like `/users`. Capacity is not private; job
   titles are.
4. **Slots wait for lw-4 (#451) and mac-3.** The page renders slots when the
   ledger reports them and `—` when it does not. No card here builds the
   slot pool.

## Jobs

**Every card:**
- Read the spec of every service you touch (`specs/`) and update it in the
  same PR.
- `go build ./... && go vet ./... && go test ./...` passes.
- One PR per card; the PR body has an `## Impact checked` section
  (`jarvis-impact --base origin/main`).
- A card that deploys runs the deploy command its spec names
  (`docker compose build dashboard && docker compose up -d dashboard`), then
  confirms the running thing is the new one.
- Times in a UI render with `data-at` + `.js-local-time`, never raw UTC.
- No link shown to the owner uses `localhost` or `127.0.0.1` — the LAN
  address `111.1.2.27`.

**Drivers:** every card runs on the **local** model. None benchmarks,
restarts or swaps the brain; none needs the 4090 free. dsh-6 restarts
`resourced` (a host systemd service — `sudo systemctl restart resourced`)
and the capability workers pick the change up on their next restart; dsh-13
holds a real lease through the queue, which is the only card that touches
running work, and it uses a `cpu`-placed capability so it costs no swap
window.

**Never** put a token, a key or a `.env` value into a setting, a lease
field, a log line or a post.

| id | driver | depends | title |
|---|---|---|---|
| dsh-1 | local | – | `internal/settings/section`: the section + field declaration, validation, coercion |
| dsh-2 | local | dsh-1 | the built-in sections registered; `GET /api/settings/sections` + `/html/settings/{id}` |
| dsh-3 | local | dsh-2 | `/settings`: menu shell, deep links, per-section `PUT /api/settings/{id}`; the whole-form PUT keeps unknown keys |
| dsh-4 | local | dsh-2 | `link` sections + `docs/settings-sections.md` (the recipe) |
| dsh-5 | local | dsh-1, plg-5 | plugin sections through the registry (`PLUGIND_URL/plugins`) |
| dsh-6 | local | – | resourced + capworker: a lease carries `owner`, `job`, `model` |
| dsh-7 | local | – | `GET /api/resources`: the cluster snapshot, degrading |
| dsh-8 | local | dsh-6, dsh-7 | attribution: owner names, loaded model per engine, running jobs per machine |
| dsh-9 | local | dsh-7 | `/resources` + `/html/resources`: machine cards, stacked bars, summary strip |
| dsh-10 | local | dsh-9 | member view: server-side masking of other users' slices |
| dsh-11 | local | dsh-9 | nodes: `config/nodes.yaml` + `remote:*` devices → a card per machine |
| dsh-12 | local | dsh-9 | nav "Resources", `docs/resources.md`, specs, impact check |
| dsh-13 | local | dsh-6…dsh-12 | live verification end to end |

---

### dsh-1 — `internal/settings/section`: the declaration (driver: local)

**Files:**
- new `internal/settings/section/section.go` + `section_test.go`;
- `specs/` — no new spec (it is a package, not a service), but
  `docs/settings-sections.md` gets its pointer in dsh-4.

**Behaviour:** exactly the package in §1.1 — `Kind`, `Role`, `Type`,
`Field`, `Section`, `Set` (`Sorted`, `IDs`, `ByID`), `Validate`,
`ValidateSet`, `Coerce`, `ValidateValues`. No HTML, no HTTP, no file I/O:
the package is data and rules so both the dashboard and a plugin host can
import it. `Coerce` accepts the JSON shapes a browser form produces
(`"3"` → `3`, `"a, b"` → `[]string{"a","b"}`, `""` → `nil` for strings) and
refuses anything else with an error naming the key.

**Check:** `go test ./internal/settings/section/` — table-driven:
- `Validate` passes for one section of each kind and fails for: a `form`
  field with no `Path`, a `remote` with no `Save`, a `link` with fields, an
  `enum` whose `Default` is not in `Options`, `Min > Max`, a `model` with no
  `Role`, an id `GPU Priority` (space) and a key `foo-bar`;
- `ValidateSet` fails on two sections with the same id;
- `Coerce` on `"3"`, `"3.5"` (int → error), `"a,b"`, `nil`, `true`;
- `ValidateValues` with a fake `registry.File`: a model id that exists but
  lacks the role → error naming the field; an enabled model with the role →
  nil.

**Deploy:** none (library only).

### dsh-2 — the built-in sections and the menu API (driver: local)

**Files:**
- new `internal/dashboard/settings_sections.go` + `settings_sections_test.go`;
- new `internal/dashboard/templates/settings-section.html`;
- `internal/dashboard/dashboard.go` (two routes);
- `internal/dashboard/settings_test.go` (the existing tests keep passing);
- `specs/dashboard.md`.

**Behaviour:**
- `builtinSections() []section.Section` returns, in order:
  1. `plan-flow` — "Plan-flow defaults" (role `owner`, order 10):
     `default_planner`, `default_executor`, `cloud_executor`, `cloud_tags`,
     `planner_effort`, each with its `Path` under `settings.json` and the
     same options the page has today (registry dropdowns by role, the effort
     select from `settings.Efforts`);
  2. `gpu-priority` — "GPU priority" (role `owner`, order 20): one field
     `gpu_priority`, `Widget: "gpu_priority"`, `Path: "gpu_priority"` — the
     drag list, moved out of the plan-flow card into its own section;
  3. `errors` — "Error queue" (role `owner`, order 30): `error_fixer`
     (`Widget: "fixer"` — executor models + the cloud drivers, as eq-2
     shipped), `error_wait_minutes` (int, `Min: 5`, `Max: 1440`),
     `error_queue_enabled` (bool).
  The three sections' fields are **the same values the current form
  submits**, so `PUT /api/settings` keeps working byte-for-byte.
- `GET /api/settings/sections` (owner): the menu array (§1.3). A member
  gets only `Role != owner` sections (none today → an empty array, not a
  403).
- `GET /html/settings/{id}`: the fragment. `form` sections load values with
  `settings.Load(s.settingsPath)`; a corrupt file renders the same banner
  the page has today instead of failing. `link` sections render the title,
  summary and a button to `Link`. `remote` sections render a banner
  "managed by its own host" until dsh-5. Unknown id → 404. A section the
  viewer's role may not see → 403.
- The renderer `templates/settings-section.html` walks `Fields` and emits
  the input for its `Type` (the PLG-7 table) or calls the widget map for
  `Widget`. The widget map lives in `settings_sections.go`:
  `{"gpu_priority": renderGPUPriority, "fixer": renderFixer}` — both moved
  from today's template, markup and JS included, so the drag list behaves
  exactly as pf-7 shipped it.

**Check:** `go test ./internal/dashboard/ -run Settings` with httptest:
- `GET /api/settings/sections` → 200, three ids in order
  (`plan-flow`, `gpu-priority`, `errors`), each with `kind: "form"`;
- `GET /html/settings/errors` → 200 and contains `error_wait_minutes`;
- `GET /html/settings/nope` → 404;
- a member session (the test's fake viewer) gets an empty menu and a 403 on
  `/html/settings/errors`;
- `ValidateSet(builtinSections())` is nil (a registry-level guarantee that
  the built-ins are well formed).

**Deploy:** `docker compose build dashboard && docker compose up -d
dashboard`.

**Verify live:** `curl -s http://111.1.2.27:8080/api/settings/sections |
head -c 300` lists the three sections; `curl -s
http://111.1.2.27:8080/html/settings/errors | grep -c error_wait_minutes`
is 1.

### dsh-3 — the `/settings` page: menu, deep links, per-section save (driver: local)

**Files:**
- `internal/dashboard/templates/settings.html` (rewritten as the shell);
- `internal/dashboard/pages.go` (`handleSettingsPage`, `settingsPageData`);
- `internal/dashboard/dashboard.go` (the new PUT route; the whole-form PUT
  changes);
- `internal/dashboard/settings_test.go`;
- `specs/dashboard.md`.

**Behaviour:**
- The shell renders the shared nav, an `<aside class="settings-menu">`
  built from the same `builtinSections()` list (server-side, so the menu is
  there before JS runs) and a `<main id="settings-body">` that loads
  `/html/settings/<id>` on click. `#/id` in the URL selects the section;
  the default is the first; `history.replaceState` keeps the fragment in
  step so a section can be linked.
- `PUT /api/settings/{id}` (owner unless the section says `member`): body
  `{"values":{…}}`. Coerce each field, apply it at its `Path`, run
  `settings.Validate` + the registry check on the whole document, `Save`,
  return the stored document. 400 with the field name on a bad value; 404
  on an unknown id; 403 for a role that may not save it.
- The whole-form `PUT /api/settings` keeps every top-level key it does not
  own: unmarshal into `map[string]json.RawMessage`, decode the known keys
  into `settings.Settings`, re-inject the unknown ones into the saved
  document. A test writes a file with `"plugins":{"echo":{"enabled":true}}`
  and asserts a whole-form PUT of the plan-flow fields leaves `plugins`
  intact. (This is plg-3's fix; if plg-3 lands first, the test is the only
  new thing here.)
- The old single-form JS goes; the per-section Save button posts to
  `/api/settings/{id}` and shows "Saved" or the error, as today.
- `GET /settings` stays `requireOwner` (the menu filters inside).

**Check:** `go test ./internal/dashboard/ -run Settings`:
- `GET /settings` → 200, contains `settings-menu`, the three section titles
  and `id="settings-body"`;
- `PUT /api/settings/errors` with `{"values":{"error_wait_minutes":30}}` →
  200, the file on disk has 30, and `default_planner` is unchanged;
- the same PUT with `{"error_wait_minutes":1}` → 400 naming
  `error_wait_minutes`;
- the unknown-key preservation test above;
- the existing pf-1/pf-2/eq-2 tests still pass unchanged where they assert
  the document, and are updated only where they assert the removed form.

**Deploy:** `docker compose build dashboard && docker compose up -d
dashboard`.

**Verify live:** `curl -s -o /dev/null -w '%{http_code}\n'
http://111.1.2.27:8080/settings` → 200; `curl -s
http://111.1.2.27:8080/settings | grep -c 'settings-menu'` → 1;
`curl -s -X PUT -d '{"values":{"error_wait_minutes":115}}'
http://111.1.2.27:8080/api/settings/errors | head -c 200` then
`curl -s http://111.1.2.27:8080/api/settings | grep -o
'"error_wait_minutes":[0-9]*'` → 115, and set it back to the owner's value.

### dsh-4 — `link` sections and the recipe doc (driver: local)

**Files:**
- `internal/dashboard/settings_sections.go` (the link sections);
- new `docs/settings-sections.md`;
- `specs/dashboard.md`;
- `docs/work-board/friendly-dashboard-plan.md` (this file, a pointer).

**Behaviour:** `builtinSections()` gains four `link` sections, ordered
after the forms: `secrets` → `/secrets` ("write-only key storage"),
`users` → `/users` ("who may use Jarvis"), `error-queue` → `/errors` ("the
error queue and its reports"), `resources` → `/resources` ("the cluster's
memory, live" — the page dsh-9 builds; until then the link is rendered but
marked "soon" so the menu is honest). A `link` section renders as a card
with the summary and a button; it has no fields and no Save.
`docs/settings-sections.md` is §1.6: the two kinds a feature can use today
(`form`, `link`), the `remote` kind and its plugin case, the field types,
the roles, the save path, the spec requirement, and the six-line worked
example.

**Check:** `go test ./internal/dashboard/ -run Settings`:
- the menu now has seven entries, the four `link` ones with their `link`
  path and `fields: 0`;
- `GET /html/settings/secrets` → 200 containing `/secrets` and no `<input`;
- a `link` section with a field fails `Validate` (covered in dsh-1) — the
  test asserts `ValidateSet` on the built-ins still passes.

**Deploy:** dashboard build + up.

**Verify live:** `curl -s http://111.1.2.27:8080/api/settings/sections |
grep -o '"id":"[a-z-]*"'` lists all seven; `curl -s
http://111.1.2.27:8080/html/settings/users | grep -c '/users'` → 1.

### dsh-5 — plugin sections through the registry (driver: local)

**Depends:** dsh-1, and PLG's `plugind` (plg-5) — **if plg-7 lands first,
this card is reduced to swapping plg-7's hand-written renderer for the
registry's** and its endpoints stay as it built them. Read
`docs/work-board/plugins-plan.md` (plg-3, plg-7) before starting.

**Files:**
- `internal/dashboard/plugins.go` (new, or the file plg-7 created);
- `internal/dashboard/settings_sections.go` (the section);
- `internal/dashboard/dashboard.go`;
- `docker-compose.yml` + the dashboard spec (`PLUGIND_URL`, default
  `http://plugind:9120`);
- `specs/dashboard.md`, `specs/plugind.md` (if it exists by then).

**Behaviour:** one `remote` section per plugin, generated from
`GET $PLUGIND_URL/plugins` (2 s timeout), each with `ID: "plugin-<id>"`,
`Title: <manifest name>`, `Summary`, `Source: "plugind"`,
`Save: "/api/settings/plugins/<id>"`, and `Fields` from
`manifest.Settings` (the same `Field` type — PLG-1 aliases it here). The
menu shows them under the built-ins with a `Plugins` group heading. If the
host is down, the group is one banner line and no switches (plg-7's rule).
Saving goes through plg-7's endpoint, which validates with
`plugin.ValidateValues` and publishes `plugin.<id>.configured`; the
dashboard does not write the file itself for a `remote` section.

**Check:** `go test ./internal/dashboard/ -run Plugin` with a fake plugind
serving one manifest (`echo`, one string field):
- the menu contains `plugin-echo` with `kind: "remote"` and one field;
- with the host down, the menu still lists the built-ins and the fragment
  for `plugin-echo` renders the "host down" banner, not a 500;
- `PUT /api/settings/plugins/echo` with an unknown key → 400 (plg-7's
  endpoint, asserted here so the registry path is covered).

**Deploy:** dashboard build + up (and `plugind` if it is not up yet).

**Verify live:** with `plugind` running, `curl -s
http://111.1.2.27:8080/api/settings/sections | grep -o '"id":"plugin-[a-z-]*"'`
lists the plugins; switching one in the UI and reading
`GET $PLUGIND_URL/plugins` shows the new value.

### dsh-6 — a lease carries `owner`, `job` and `model` (driver: local)

**Files:**
- `internal/resources/resources.go` (`Request`, `Lease`);
- `cmd/resourced/main.go` (the POST /lease handler passes them through);
- `internal/capworker/lease.go` (`LeaseSpec`, the POST body) and
  `internal/capworker/capworker.go` (where the delivery's owner is known);
- `specs/resourced.md`, `specs/capworker-remote.md` (or the spec that
  claims `internal/capworker` — `grep -l capworker specs/*.md`);
- tests in `internal/resources/resources_test.go`,
  `internal/capworker/*_test.go`, `cmd/resourced/*_test.go`.

**Behaviour:**
- `resources.Request` and `resources.Lease` gain `Job string` and
  `Model string` (json `job`, `model`, `omitempty`) beside the existing
  `Owner`. `POST /lease` accepts all three; `/state` returns all three on
  leases **and** on the `queued` entries (the FIFO wants attribution too —
  "who is waiting and for what").
- `capworker.LeaseSpec` gains `Owner`, `Job`, `Model`; the broker's POST
  body sends them. The worker fills `Owner` from the delivery it is
  serving when it has one (the job's `owner`, resolved with
  `users.Resolve`), else its configured owner, else empty (resourced
  defaults to `nathan`, as today). `Model` is `w.cfg.Model`. `Job` stays
  empty for a worker-held lease — a capability lease spans many jobs (§2.4)
  — and is set by a **slot** lease (lw-4's path) when that lands.
- Nothing else changes: the ledger's fit logic, the FIFO, the window
  controller and the priority list are untouched. The new fields are
  carried, never interpreted (except that `owner` already gates nothing).
- **Restart:** `sudo systemctl restart resourced` (host service), then the
  capability workers restart with their own units/containers
  (`docker compose restart <worker>` for the containerised ones) so they
  send the new fields. Confirm with `systemctl is-active resourced` and the
  worker's log line.

**Check:** `go test ./internal/resources/ ./internal/capworker/
./cmd/resourced/`:
- a POST /lease with `owner`, `job`, `model` → 201, and `GET /state`
  returns them on the lease;
- a queued request keeps them through the grant;
- `capworker`'s request body contains the three keys (the test's fake
  broker asserts the JSON);
- an old client (no owner) still gets `nathan` — the existing default test
  passes.

**Deploy:** `sudo systemctl restart resourced`; restart the capability
workers that take leases.

**Verify live:**
```
curl -s -X POST http://172.17.0.1:9104/lease -H 'Content-Type: application/json' \
  -d '{"holder":"dsh-6-probe","owner":"nathan","job":"dash-plan-1","model":"qwen4-35b-a3b","device":"cpu","ram_mb":1}' | head -c 200
curl -s http://172.17.0.1:9104/state | python3 -c "import json,sys; print([l for l in json.load(sys.stdin)['leases'] if l['holder']=='dsh-6-probe'])"
curl -s -X DELETE http://172.17.0.1:9104/lease/<id>
```
The probe lease shows `owner`, `job` and `model`; release it immediately
(the DELETE above) so the ledger is clean.

### dsh-7 — `GET /api/resources`: the cluster snapshot (driver: local)

**Files:**
- new `internal/dashboard/resources.go` + `resources_test.go`;
- `internal/dashboard/dashboard.go` (the route);
- `specs/dashboard.md`.

**Behaviour:** the aggregator of §2.3 — `gatherResources()` builds the
document from `probeResourced()` (extended to read the new fields),
`probeVRAM()`, `probeEngine()` per engine, `probeHost()` and the job store
(`s.agentJobs` or whatever `machine.go` uses to get running jobs). Machines
are grouped by the §2.2 rule (`remote:<id>` → that node; everything else →
`box`). `tenantOf(holder)` is the one derivation, and `machine.go`'s lease
rows use it too so the queue page and this page cannot disagree. Every
source is probed with the 2 s timeout in parallel; failures become
`warnings` entries. `totals` are summed over machines; `waiting_*` from
`/state`'s `queued`. No caching, no writes, no new env (resourced and the
exporter URLs are already there).

**Check:** `go test ./internal/dashboard/ -run Resources` with httptest
fakes for resourced, the exporter and the engines:
- the happy path: one machine, `gpu` + `cpu` devices, two leases (one with
  owner/job/model, one without), one queued entry → the document matches
  the fixture, `totals.vram_used_mb` is the sum, `waiting_jobs` is 1;
- resourced down → 200 with `warnings` containing "ledger" and no slices;
- the exporter down → totals fall back to resourced's `devices` and the
  warning says so;
- a `remote:mac-m1` device with no nodes.yaml → a second machine card with
  `state: "unknown"` and no crash;
- `tenantOf("brain") == "brain"`, `tenantOf("echo@cpu/cap-echo") ==
  "capability"`, `tenantOf("game") == "game"`.

**Deploy:** dashboard build + up.

**Verify live:** `curl -s http://111.1.2.27:8080/api/resources | python3 -m
json.tool | head -40` — one machine `box`, a `gpu` device with the brain
slice at 24176 MB, `totals.vram_free_mb` small, and `warnings` empty (or
only the igpu note).

### dsh-8 — attribution: names, models and running jobs (driver: local)

**Files:**
- `internal/dashboard/resources.go`;
- `internal/dashboard/resources_test.go`;
- `specs/dashboard.md`.

**Behaviour:** fill the three attribution levels of §2.4:
- `display_name` from `users.Load(users.DefaultPath())` + `users.Get`
  (loaded once per gather, not per slice); an unknown id renders as the id;
- `model` on a device row from the engine probe (`probeEngine` already
  returns `(up, model)`), and on a slice from the lease's own `model` when
  dsh-6's fields are present;
- `jobs[]` per machine from the job store: running and claimed jobs whose
  driver places them on that machine (`local` → the box; a node's driver →
  that node), each with id, title, driver, owner, status and model. A job
  with no driver is attributed to the box.
- The brain slice's `job` stays empty (the engine is not a job); the card
  shows the running jobs beside it instead.

**Check:** tests with a fake store and a fake users file:
- a lease with `owner: "member-1"` and a users file where that id has
  display name "Alice" → `display_name: "Alice"`; an unknown id → the raw
  id;
- two running local jobs → `jobs[]` has both, with titles;
- an engine probe that returns `(false, "")` → the device's model is empty
  and no slice claims a model.

**Deploy:** dashboard build + up.

**Verify live:** `curl -s http://111.1.2.27:8080/api/resources | grep -o
'"display_name":"[^"]*"' | head -3` and `grep -o '"model":"[^"]*"' | head -3`
(the brain's model appears; the running job for this round appears in
`jobs[]`).

### dsh-9 — the `/resources` page (driver: local)

**Files:**
- new `internal/dashboard/templates/resources.html` (the page) and
  `resources-section.html` (the fragment);
- `internal/dashboard/resources.go` (`handleResourcesPage`,
  `handleResourcesHTML`);
- `internal/dashboard/dashboard.go` (two routes);
- `specs/dashboard.md`;
- new `internal/dashboard/resources_css_test.go` or assertions in
  `resources_test.go` for the markup.

**Behaviour:** §2.5 in full — the summary strip, one card per machine, one
bar per device with owner-coloured segments, the hatched queued segment, the
slice table, the window chip, the degraded states. Bars are CSS flex
segments with percentage widths; the palette is eight muted colours added as
CSS variables (`--slice-1` … `--slice-8`) chosen to sit on `--bg` without
glaring, keyed by a stable hash of the user id. Segments are focusable with
`aria-label` and a `title` tooltip; the table under each bar is the
accessible fallback. Refresh `hx-get="/html/resources" hx-trigger="load,
every 5s"`; `data-at` on every instant; `renderLocalTimes` on swap. No new
JS dependency, no canvas, no chart library.

**Check:** `go test ./internal/dashboard/ -run Resources`:
- `GET /resources` → 200 with the nav strip and `id="resources-root"`;
- `GET /html/resources` → 200, contains one `.res-bar` per device and a
  `.res-slice` row per lease, with `data-at` on the since instants;
- a device with no leases renders "nothing held" and no segments;
- the markup has no `localhost` and no `127.0.0.1` (the repo's no-localhost
  rule — `grep` the rendered fragment);
- `go test ./internal/dashboard/` includes the existing `nobrakes_test.go`
  (no double braces in template comments) passing.

**Deploy:** `docker compose build dashboard && docker compose up -d
dashboard`.

**Verify live:** `curl -s -o /dev/null -w '%{http_code}\n'
http://111.1.2.27:8080/resources` → 200; `curl -s
http://111.1.2.27:8080/html/resources | grep -c 'res-bar'` ≥ 2 (gpu and cpu
on the box); from inside the container: `docker exec jarvis-dashboard
wget -qO- http://localhost:8080/html/resources | head -c 200`. **Nathan
looks at it** — the aesthetic call ("easy on the eyes") is his; the PR says
`NOT VERIFIED LIVE: the look, needs Nathan's eyes` if he has not seen it
when the PR opens.

### dsh-10 — the member view (driver: local)

**Files:**
- `internal/dashboard/resources.go`;
- `internal/dashboard/resources_test.go`;
- `specs/dashboard.md`.

**Behaviour:** §2.7 — the aggregator takes the viewer (`s.viewer(r)`) and
masks: a member's document keeps totals and bars, keeps their own slices in
full, and replaces every other user's slices with one synthetic
`{"owner":"<user-id>","display_name":"another user", …}` segment whose MB is
the sum, with no `job`, `job_title` or `model`. The queued FIFO keeps
positions and MB but drops owners that are not theirs. The mask is applied
before rendering, in Go, so neither the JSON nor the HTML can leak it.

**Check:** tests with two fake users and `DASHBOARD_AUTH=on`:
- a member's `/api/resources` contains no other user's job id, title or
  model (assert on the whole JSON string);
- the owner's contains everything;
- the member's bar total still equals the device total (the masked segment
  keeps the MB);
- with auth off (today's default) every request is the owner and nothing is
  masked.

**Deploy:** dashboard build + up.

**Verify live:** with `DASHBOARD_AUTH=on` and a member session cookie,
`curl -s -b "$COOKIE" http://111.1.2.27:8080/api/resources | grep -c
'"job":"'` is 0 for other users' jobs; with auth off it is unchanged. (If
the login is off on the box, the card verifies the masking with the unit
test and says so in the PR.)

### dsh-11 — nodes: a card per machine (driver: local)

**Depends:** dsh-9. **Reads** mac-3's `config/nodes.yaml` and mac-4's node
fields in `/state` (`docs/work-board/mac-node-plan.md` §2, §3, §8). It does
not build them: if the file or the fields are absent, the page is exactly
what dsh-9 built.

**Files:**
- `internal/dashboard/resources.go` (the node reader + the machine grouping);
- new `internal/dashboard/testdata/nodes.yaml` and a fake `/state` fixture
  with a `remote:mac-m1` device;
- `specs/dashboard.md`;
- `docker-compose.yml` only if the nodes file needs a mount the dashboard
  does not already have (`/config:ro` is already mounted — check, and say
  so in the PR).

**Behaviour:**
- Read `config/nodes.yaml` (`NODES_FILE`, default `/config/nodes.yaml`,
  falling back to the repo's `config/nodes.yaml` in tests). A missing or
  unreadable file is not an error: one machine, plus a muted footnote.
- Each node becomes a machine card: `id`, `name` (the id, prettified),
  `arch/os`, `state` (`up` / `draining` / `away` from `/state`'s node
  fields, else `unknown`), power and heartbeat age when reported, and its
  devices (`remote:<id>` and any device the node reports).
- A node's memory bar is **unified RAM**: `total_mb` from
  `mem_total_mb` (or `wired_limit_mb` when that is the cap), used from its
  leases' `ram_mb` + `vram_mb` (on Apple Silicon the ledger books one
  number). The card labels the bar `unified memory`.
- Slots: `slots_total` / `slots_free` when present → `slots 3/8 used` in the
  header and a slot number on each slice; absent → `slots —`.
- A node that is `away` renders greyed with "away — last heartbeat 4m ago"
  and no segments (its leases were revoked).
- `allow_owners` is **not** enforced here (resourced enforces it on lease);
  the card shows it as a muted line "allows: nathan" so Nathan sees the
  gate.

**Check:** `go test ./internal/dashboard/ -run Nodes`:
- with the fixture (one node `up` with 8 slots and two leases, one node
  `away`) → two machine cards, the Mac's bar labelled `unified memory`,
  `slots 2/8 used`, the away card greyed with no segments;
- with no nodes file → one card and the footnote, no error;
- with a malformed nodes file → one card, a warning entry, no 500.

**Deploy:** dashboard build + up.

**Verify live:** today there is no `config/nodes.yaml`, so the check is the
degraded path: `curl -s http://111.1.2.27:8080/api/resources | grep -c
'"id":"box"'` → 1 and `warnings` has no nodes entry. When mac-3 lands, the
follow-up check is that the Mac appears without a dashboard change — say so
in the PR either way.

### dsh-12 — nav, docs and the specs (driver: local)

**Files:**
- `internal/dashboard/templates/nav.html` (the **Resources** link, before
  Settings);
- `internal/dashboard/nav_test.go`;
- new `docs/resources.md`;
- `specs/dashboard.md`, `specs/resourced.md` (dsh-6's fields), and the spec
  that claims `internal/capworker`;
- `config/facts.yaml` only if a new fact is needed (it is not: the page
  reads no fact).

**Behaviour:** the nav link is a plain `<a href="/resources">Resources</a>`
like the others (the active-link script marks it client-side). `docs/
resources.md` documents the page: what each bar means, the data contract
(§2.1), how to add a machine (mac-3's `config/nodes.yaml` + resourced's
node fields), what a member sees, and the failure modes (ledger down,
exporter down, node away). The specs get the new routes, the HTMX section
list entry and the verify-live lines.

**Check:** `go test ./internal/dashboard/ ./specs/`:
- `nav_test.go` passes with the new link and asserts its position;
- `go test ./specs/` passes (no spec names something that no longer exists,
  every section present);
- `jarvis-impact --base origin/main` run from the branch, every hit listed
  as updated or with a reason in the PR body.

**Deploy:** dashboard build + up.

**Verify live:** `curl -s http://111.1.2.27:8080/ | grep -c 'href="/resources"'`
→ 1; `curl -s http://111.1.2.27:8080/map | grep -c dashboard` → unchanged
(the map is drawn from the specs, and the dashboard spec still parses).

### dsh-13 — live verification end to end (driver: local)

**Depends:** dsh-6 … dsh-12. No new code unless a check finds a defect —
then the fix is a card of its own or a small follow-up commit in this PR.

**Steps (all from the LAN address, and the container-side ones from inside
the container):**
1. `curl -s http://111.1.2.27:8080/api/resources | python3 -m json.tool |
   head -60` — one machine, the brain slice, totals, no warnings.
2. Hold a real lease through the queue, on a `cpu` placement so it costs no
   swap window: `jarvis-mq listen flow.$JARVIS_JOB_ID --wake $JARVIS_JOB_ID`
   then `jarvis-mq submit echo --reply-to flow.$JARVIS_JOB_ID --corr res1`.
   While it runs, poll
   `curl -s http://172.17.0.1:9104/state | grep -o '"capability":"echo"'`
   and `curl -s http://111.1.2.27:8080/html/resources | grep -c 'echo'` —
   the slice appears on the page while the lease is held, and the page
   shows the owner and the capability. When the job ends, the slice is gone
   (poll once more).
3. `curl -s -o /dev/null -w '%{http_code}\n' http://111.1.2.27:8080/resources`
   → 200, and `docker exec jarvis-dashboard wget -qO-
   http://localhost:8080/resources | head -c 120` → the page from inside
   the container (the host has mounts and env the container lacks).
4. Settings: `curl -s http://111.1.2.27:8080/api/settings/sections | head
   -c 400` (the menu), `PUT /api/settings/errors` with the owner's current
   `error_wait_minutes` (a no-op save proves the path without changing
   anything), and `GET /settings` in a browser for the menu + deep link
   `#/gpu-priority`.
5. `docker exec jarvis-dashboard wget -qO- http://localhost:8080/healthz`.
6. Screenshot for Nathan: if a headless browser is available on the box,
   capture `/resources` and post it to Discord with the PR; if not, say
   `NOT VERIFIED LIVE: the look, needs Nathan's eyes` as the first line of
   the PR body and the Discord note, and ask him to look.

**Check:** the six steps above, with their outputs in the PR body;
`go test ./...` green; the branch has no conflict (`gh-pr-wait <n>` exits 0).

**Deploy:** none new (the dashboard was deployed by the cards above);
confirm the running image is the one from those cards
(`docker inspect jarvis-dashboard --format '{{.Created}}'`).

## Later (not in this plan)

- **A Grafana cluster board** (§2.9): per-day VRAM and lease history from
  the metrics resourced already exports. Provisioned JSON in
  `docker/monitoring/grafana/provisioning/dashboards/dashboards/`.
- **Per-user priority in the settings menu** (mu-8, #445): a `member`
  section, the first real use of `Role: member`.
- **Slot-level view**: when lw-4 (#451) and mac-4 land, the bar can be drawn
  per slot (8 thin buckets on the Mac) instead of per lease. The document
  already carries `slot`; the renderer is the only change.
- **Plugin-owned pages**: a plugin that wants a whole page (not a settings
  section) registers a `link` section — the menu stays the one place Nathan
  finds everything.
- **Alerting on the waiting tile**: when the queue has waited longer than
  the window bracket, a Discord line (a plugin on `events`, PLG).