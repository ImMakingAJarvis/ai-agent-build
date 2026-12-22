# Friendlier dashboard: settings sections + cluster resource view (UIX)

Nathan (voice, 2026-12-13) asked for two things:

1. **Settings.** Many features want their own settings on a web page.
   There should be one standard way for a feature or a plugin to add a
   settings section, and a clear menu of all settings.
2. **Resources.** A graphical, easy-on-the-eyes page that shows the
   cluster's resources as bars: VRAM and RAM per machine and per GPU,
   who and what (user, job, model) is using each slice, live. It must
   be multi-user aware and ready for more machines (the M1 Max node).

Epic: **UIX-1**, Plane project "Friendlier dashboard". Written against
origin/main `2cd2b7f` (2026-12-14). Planning only; every card below is
for the local implementer (qwen4), and each one ends with a runnable
check.

## What exists today (read before building)

**Settings.**
- `internal/settings/settings.go`: one `Settings` struct stored at
  `<dataDir>/settings.json`. Keys: `default_planner`, `default_executor`,
  `cloud_executor`, `cloud_tags`, `planner_effort`, `error_fixer`,
  `error_wait_minutes`, `error_queue_enabled`, `gpu_priority`.
- `GET/PUT /api/settings` (`internal/dashboard/dashboard.go`,
  `handleSettingsGet` / `handleSettingsPut`). **The PUT starts from
  `settings.Default()` and decodes the body over it, so a key the client
  leaves out is reset to its default.** A script that PUTs only one key
  silently resets the others. uix-1 fixes this.
- `/settings` page: `internal/dashboard/templates/settings.html`, one
  form with two hand-written sections (Plan-flow defaults, Errors) and
  the GPU priority list. Page data: `handleSettingsPage` in
  `internal/dashboard/pages.go`.
- The cloud lane's worker count is **not** in settings.json. It has its
  own API: `GET/POST /api/cloud-workers`.
- The plugins plan (`docs/work-board/plugins-plan.md`, epic PLG) already
  designs plugin settings: `plugin.Field` (types bool, int, string,
  strings, enum, model) in `internal/plugin` (card plg-1), the
  `plugins` key in settings.json (plg-3), and a generated **Plugins**
  section on `/settings` with one generic field renderer (plg-7). This
  plan reuses `plugin.Field` and that renderer. It does not design a
  second field system.

**Resources.**
- resourced `GET /state` (from inside the dashboard container:
  `s.resourcedURL + "/state"`; on the host `curl -s 172.17.0.1:9104/state`).
  Shape (`internal/resources/resources.go`):
  - `devices[]`: `name` (`cpu`, `gpu`, `igpu`, or `remote:<host>`),
    `present`, `vram_total_mb`, `ram_total_mb`, `cores`, `ram_free_mb`
    and `last_report` (remote only);
  - `leases[]`: `id`, `holder`, `owner`, `capability`, `device`,
    `vram_mb`, `ram_mb`, `preemptible`, `since`;
  - `queued[]`: the same lease shape, waiting;
  - `stream_active` (a game holds the GPU) and `window` (swap window).
- Live example (2026-12-14): the brain holds `gpu` with
  `{"holder":"brain","vram_mb":24176}` and no owner;
  capability workers hold `cpu` with holders like
  `echo@cpu/cap-echo` and `bench.run@cpu/bench-worker`; three GPU
  workers (`llm.small`, `image.describe`, `image.generate`) are queued.
- `cpu` and `igpu` report the **same** RAM pool (`ram_total_mb` 125645
  on both). Never add them up as two pools.
- nvidia exporter `/metrics` (`s.nvidiaURL`): measured
  `nvidia_gpu_mem_used_mb {gpu="0"}`, `nvidia_gpu_mem_total_mb`,
  `nvidia_gpu_power_w`, `nvidia_gpu_utilization`, `nvidia_gpu_temp`.
  `parseVRAMMetrics` in `internal/dashboard/machine.go` already reads it.
- The queue page's **Machine** section (`GET /html/machine`,
  `internal/dashboard/machine.go`, `MachineState`) already gathers the
  engine probes (which model the brain runs), host RAM, the measured
  VRAM, and leases per device. The new page reuses those probe
  functions; it does not copy them.
- Users: `internal/users` (`Load`, `Get`, `Owner`, `CanSee(viewer,
  owner)`); `/api/me` says who is logged in. A lease's empty owner
  means `nathan` (`users.Resolve("")`).
- M1 node: `docs/work-board/mac-node-plan.md`. The Mac appears in
  resourced as device `remote:mac-m1`; mac-4 adds brain slots and mac-9
  adds `GET /api/resources/nodes` and says "show it on the resources
  page from dash-plan-1 if that page exists". This plan builds that
  page; uix-9 makes remote devices render without waiting for mac-*.

## Decisions

- **One field system.** Core settings sections declare their fields with
  `plugin.Field`, so core sections and plugin sections render with the
  same JS renderer and validate with the same `plugin.ValidateValues`.
- **Sections are declared in Go, in one list**
  (`internal/settingsui/sections.go`, `func All() []Section`). A feature
  that wants settings adds one entry there. A plugin gets its section
  for free from its manifest (plg-7). No per-feature HTML, except a
  section may name a **custom widget** for the two controls that are
  not plain fields (the GPU priority list and the cloud worker count).
- **Each section saves on its own** with
  `PUT /api/settings/sections/{id}`, which changes only that section's
  keys. The whole-form `PUT /api/settings` keeps working for old
  scripts, but now keeps omitted keys (uix-1).
- **The menu** is a left column on `/settings`, grouped:
  *Work* (Plan flow, Cloud lane), *Errors*, *Hardware* (GPU priority),
  *Plugins* (one entry per plugin), *People* (link to `/users`).
  `/settings#<section-id>` opens a section directly.
- **Resources page** is a new page `/resources` with its own JSON API
  `GET /api/resources`. It polls every 5 s (the Machine panel's rhythm).
  No new service; the dashboard gathers everything.
- **Colours by owner**, not by job: each user gets one stable colour,
  so "who is using the GPU" reads at a glance. Free space is the dark
  background; queued requests are dashed outlines after the used part.
- **Members see everything exists, but only their own details.** A
  slice whose owner the viewer cannot see (`users.CanSee` false) shows
  as grey "another user", with size only.

## Cards

| id | driver | depends | title |
| --- | --- | --- | --- |
| uix-1 | local | – | settings: `Patch` by key, and the whole-form PUT keeps omitted keys |
| uix-2 | local | plg-1, uix-1 | `internal/settingsui`: the section declaration and the core sections |
| uix-3 | local | uix-2 | dashboard: `GET /api/settings/sections`, `PUT /api/settings/sections/{id}` |
| uix-4 | local | uix-3, plg-7 | `/settings` page: the grouped menu and one panel per section |
| uix-5 | local | uix-4 | `docs/settings-sections.md`: how a feature adds a section; spec updates |
| uix-6 | local | – | dashboard: `GET /api/resources` (machines → buckets → slices) |
| uix-7 | local | uix-6 | `/resources` page: the bars, the legend, the 5 s refresh, nav link |
| uix-8 | local | uix-7 | multi-user on `/resources`: owner colours, owner filter, hidden details |
| uix-9 | local | uix-6 | remote machines on `/resources` (`remote:<host>` devices, node fields when present) |
| uix-10 | local | uix-7 | GPU history: last hour of measured VRAM from Prometheus under the GPU bar |
| uix-11 | local | uix-5, uix-8, uix-9, uix-10 | live check of the whole epic and the specs |

---

### uix-1 — settings: `Patch` by key, and the whole-form PUT keeps omitted keys (driver: local)

**Files:** `internal/settings/settings.go`, `internal/settings/settings_test.go`,
`internal/dashboard/dashboard.go` (`handleSettingsPut`),
`internal/dashboard/settings_test.go`, `specs/dashboard.md`.

**Behaviour.**
1. Add to `internal/settings`:
   ```go
   // Patch loads the stored settings, replaces only the given top-level
   // keys with the given JSON values, validates, and saves atomically.
   // Unknown keys are an error. It returns the saved settings.
   func Patch(path string, reg *registry.Registry, keys map[string]json.RawMessage) (Settings, error)
   ```
   - Load with `Load(path)` (missing file → `Default()`).
   - Marshal the loaded settings to a `map[string]json.RawMessage`.
   - For each key in `keys`: if the map has no such key, return
     `fmt.Errorf("unknown settings key %q", k)`; else replace it.
   - Unmarshal the map back into a `Settings`, call `Validate(reg)`,
     then `Save(path, st)`.
2. `handleSettingsPut`: start from the **stored** settings instead of
   `settings.Default()`: replace `st := settings.Default()` with
   `st, err := settings.Load(s.settingsPath)`; on a load error use
   `settings.Default()` (same as the page does). Keep the rest.
   Update the comment: keys the client omits keep their stored value.

**Check:** `go test ./internal/settings/ ./internal/dashboard/` with new tests:
- `TestPatchChangesOnlyGivenKeys`: save settings with
  `error_wait_minutes: 30`, Patch `{"planner_effort":"low"}`, reload:
  effort is `low`, wait is still 30.
- `TestPatchUnknownKey`: Patch `{"nope":1}` → error, file unchanged.
- `TestPatchValidates`: Patch `{"error_wait_minutes":1}` → error (below
  the minimum 5), file unchanged.
- `TestSettingsPutKeepsOmittedKeys` (dashboard): store
  `error_wait_minutes: 30`, PUT `{"planner_effort":"low"}`, GET shows
  wait 30.

**Spec:** `specs/dashboard.md`, the `/api/settings` line: "omitted keys
keep their stored value".

**Deploy:** `docker compose build dashboard && docker compose up -d dashboard`.

**Verify live:** `curl -s 127.0.0.1:8080/api/settings` (note
`error_wait_minutes`), then PUT the same body back with one key
removed and confirm the GET is unchanged. (With `DASHBOARD_AUTH=on`,
use an owner session as `specs/dashboard.md` describes.)

### uix-2 — `internal/settingsui`: the section declaration and the core sections (driver: local)

**Files:** new `internal/settingsui/settingsui.go`, `sections.go`,
`settingsui_test.go`.

**Types.**
```go
package settingsui

// Section is one entry in the /settings menu.
type Section struct {
    ID      string         // [a-z0-9-]; the URL fragment and API id
    Title   string         // menu label
    Group   string         // one of Groups
    Summary string         // one line under the title
    Fields  []plugin.Field // plain fields, rendered by the shared renderer
    Widget  string         // optional custom widget: "gpu-priority" | "cloud-workers" | ""
    Keys    []string       // the settings.json keys this section owns (empty for Widget sections that use their own API)
}

var Groups = []string{"Work", "Errors", "Hardware", "Plugins", "People"}

// Values reads the section's current values from the settings document,
// keyed by Field.Key.
func Values(sec Section, st settings.Settings) (plugin.Values, error)

// ToKeys turns submitted values into the settings.json keys for
// settings.Patch, after plugin.ValidateValues.
func ToKeys(sec Section, v map[string]any, reg *registry.Registry) (map[string]json.RawMessage, error)

func Validate(secs []Section) error // unique ids, known groups, each Field key in Keys
```
- Field keys **are** the settings.json keys (so `Values` and `ToKeys`
  marshal `Settings` to a map and pick the keys; no per-section code).

**The core sections** (`func All() []Section` in `sections.go`, in this order):

| id | group | title | fields (Key: Type, notes) | widget |
| --- | --- | --- | --- | --- |
| `plan-flow` | Work | Plan flow | `default_planner`: model, Role planner; `default_executor`: model, Role executor; `cloud_executor`: model, Role executor; `cloud_tags`: strings; `planner_effort`: enum `off,low,medium,high` | – |
| `cloud-lane` | Work | Cloud lane | – (Keys empty) | `cloud-workers` |
| `errors` | Errors | Error queue | `error_queue_enabled`: bool; `error_fixer`: string; `error_wait_minutes`: int, Min 5, Max 1440 | – |
| `gpu-priority` | Hardware | GPU priority | – (Keys `gpu_priority`) | `gpu-priority` |
| `users` | People | Users | – (Keys empty) | `link:/users` |

Labels and help text: copy them from the current `settings.html`
labels so nothing reads differently.

**Check:** `go test ./internal/settingsui/`:
- `Validate(All())` is nil.
- `Values` of the `errors` section on `settings.Default()` returns the
  three default values.
- `ToKeys` for `errors` with `error_wait_minutes: 2` returns an error.
- a section whose field key is not in `Keys` fails `Validate`.

**Spec:** none yet (no route); uix-3 updates `specs/dashboard.md`.

### uix-3 — dashboard: `GET /api/settings/sections`, `PUT /api/settings/sections/{id}` (driver: local)

**Files:** new `internal/dashboard/settingsections.go` and
`settingsections_test.go`, `internal/dashboard/dashboard.go` (routes,
owner-only like the other settings routes), `specs/dashboard.md`.

**`GET /api/settings/sections`** (owner) returns:
```json
{"groups": ["Work","Errors","Hardware","Plugins","People"],
 "sections": [{"id":"plan-flow","title":"Plan flow","group":"Work","summary":"...",
               "fields":[ ...plugin.Field as JSON... ],
               "values":{"default_planner":"qwen4-35b-a3b", ...},
               "widget":""}],
 "options": {"planner":[...], "executor":[...]} }
```
- `options` holds the registry dropdown choices per role, built with the
  existing `roleOptions` helpers in `pages.go`.
- Plugin sections are **not** in this list; the page gets them from
  `/api/plugins` (plg-7) and puts them under the Plugins group.

**`PUT /api/settings/sections/{id}`** (owner), body
`{"values": {...}}`:
1. Find the section; 404 when unknown; 400 when it has no `Keys`.
2. `settingsui.ToKeys` → `settings.Patch`. A validation error → 400
   with the message.
3. Return the section as in the GET.

**Check:** `go test ./internal/dashboard/` with httptest:
- GET lists the five core sections with values.
- PUT `errors` with `{"error_wait_minutes": 45}` → 200, and the stored
  `planner_effort` is unchanged.
- PUT `errors` with `{"error_wait_minutes": 2}` → 400.
- PUT `nope` → 404.

**Spec:** `specs/dashboard.md` Interfaces: the two routes.

**Deploy:** rebuild the dashboard. **Verify live:**
`curl -s 127.0.0.1:8080/api/settings/sections | python3 -m json.tool | head -40`.

### uix-4 — `/settings` page: the grouped menu and one panel per section (driver: local)

**Files:** `internal/dashboard/templates/settings.html`,
`internal/dashboard/pages.go` (page data shrinks: the page now loads
from the APIs), `internal/dashboard/pages_test.go`.

**Layout.**
- Two columns. Left: the menu, a `<nav>` with one heading per group
  (`Groups` order) and one link per section (`href="#<id>"`). Plugins
  group lists one link per plugin from `/api/plugins` (plg-7); when the
  plugin host is down, the group shows "plugin host down".
- Right: one `<section id="<id>">` panel per section. Only the panel
  in the URL fragment is shown (default: the first). Clicking a menu
  link shows that panel and updates `location.hash`; the active link is
  highlighted (`#58a6ff`, same as the nav).
- Each panel: title, summary, the fields, and its **own Save button**
  plus a message line. Save sends `PUT /api/settings/sections/{id}`
  (core) or `PUT /api/settings/plugins/{id}` (plugin, plg-7) and shows
  "Saved" or the error text.
- Fields render with the **same JS function** plg-7 wrote for plugin
  cards. Move it to a `{{define "fieldrenderer"}}` block in the
  template so both use it; do not write a second renderer.
- Widgets: `gpu-priority` reuses today's drag list markup and JS
  (move it into the panel); `cloud-workers` is a number input 1–6 that
  reads `GET /api/cloud-workers` and saves with
  `POST /api/cloud-workers` (the existing API); `link:/users` is one
  line with a link.
- Keep the dark palette and fonts the page uses today.

**Check:**
- `go test ./internal/dashboard/`: a page test renders `/settings` and
  finds the menu (`id="settings-menu"`) and one `<section` per core
  section id.
- Load `/settings` in a headless browser on the box (Playwright, as
  other dashboard cards do) or fetch the HTML and grep: the five ids
  are present.

**Deploy:** rebuild the dashboard. **Verify live:** open
`http://111.1.2.27:8080/settings#errors`; the Errors panel shows;
change "minutes to wait" to 60, Save, reload: still 60, and the Plan
flow panel is unchanged. Put the value back.

### uix-5 — `docs/settings-sections.md`: how a feature adds a section; spec updates (driver: local)

**Files:** new `docs/settings-sections.md`; `specs/dashboard.md`
(Purpose and docs list); `docs/dashboard.md` (one paragraph and a link).

**Content of the doc** (short, with one worked example):
1. A **plugin** gets a section automatically: declare `Settings` in its
   manifest (plugins plan, "The declaration"). Nothing else.
2. A **core feature** that stores its settings in settings.json:
   - add the field(s) to `settings.Settings` with a json tag, a default
     in `Default()`, and a check in `Validate`;
   - add or extend one `Section` in `internal/settingsui/sections.go`
     (`Keys` lists the new json keys, `Fields` describes them);
   - run `go test ./internal/settingsui/ ./internal/dashboard/`.
3. A feature with its **own API** (like the cloud worker count) adds a
   `Widget` and a small JS block in `settings.html`; use this only when
   the value does not live in settings.json.
4. Worked example: adding a hypothetical `notify_quiet_hours` string
   to the Errors section, as a diff sketch.

**Check:** `go test ./specs/` passes; `grep -n settings-sections
specs/dashboard.md` finds the link.

### uix-6 — dashboard: `GET /api/resources` (machines → buckets → slices) (driver: local)

**Files:** new `internal/dashboard/resources.go` and
`resources_test.go` with fixture `testdata/resources-state.json` (copy
the live `/state` example from "What exists today" into it, plus one
lease with `owner: "alex"`), `internal/dashboard/dashboard.go` (route:
logged-in users, not owner-only), `specs/dashboard.md`.

**Response types.**
```go
type ResourcesView struct {
    Machines []ResMachine `json:"machines"`
    StreamActive bool     `json:"stream_active"` // a game holds the GPU
    At       time.Time    `json:"at"`
    Errors   []string     `json:"errors,omitempty"` // e.g. "resourced down"
}
type ResMachine struct {
    ID      string      `json:"id"`      // "homeai" for local devices; <host> for remote:<host>
    Label   string      `json:"label"`   // "HomeAI (4090 box)"; remote: the host name
    Online  bool        `json:"online"`
    Buckets []ResBucket `json:"buckets"`
}
type ResBucket struct {
    Device   string     `json:"device"`   // gpu | ram | remote:<host>
    Kind     string     `json:"kind"`     // "vram" | "ram" | "unified"
    Label    string     `json:"label"`    // "RTX 4090 VRAM", "System RAM (CPU + iGPU)", "Unified memory"
    TotalMB  int64      `json:"total_mb"`
    UsedMB   int64      `json:"used_mb"`     // sum of slice MB
    MeasuredMB int64    `json:"measured_mb,omitempty"` // nvidia exporter (gpu) or total-free (remote); 0 when unknown
    Slices   []ResSlice `json:"slices"`
    Queued   []ResSlice `json:"queued,omitempty"`
}
type ResSlice struct {
    LeaseID    string    `json:"lease_id,omitempty"`
    What       string    `json:"what"`        // human label, see rules
    Kind       string    `json:"kind"`        // brain | worker | job | untracked
    Owner      string    `json:"owner"`       // resolved user id (users.Resolve)
    OwnerName  string    `json:"owner_name"`  // display name from users
    Capability string    `json:"capability,omitempty"`
    JobID      string    `json:"job_id,omitempty"`
    JobTitle   string    `json:"job_title,omitempty"`
    Model      string    `json:"model,omitempty"`
    MB         int64     `json:"mb"`
    Since      time.Time `json:"since,omitempty"`
    Preemptible bool     `json:"preemptible"`
}
```

**Building it** (`func buildResources(st resources.State, gpu *machineVRAM, brainModel string, running []agentjob.Job, us []users.User) ResourcesView`, a pure function so the test needs no network):
- Machines: devices `cpu`, `gpu`, `igpu` → machine `homeai`; each
  `remote:<host>` → machine `<host>` (`Online` = `present`; uix-9 adds
  more).
- Buckets for `homeai`:
  - `gpu` → Kind `vram`, Total `vram_total_mb`, slices from leases with
    `device == "gpu"` using `vram_mb`;
  - **one** `ram` bucket for `cpu` + `igpu` together, Total = the
    `cpu` device's `ram_total_mb`, slices from leases on either device
    using `ram_mb`. Label "System RAM (CPU + iGPU)".
- Slice rules, by holder:
  - `brain` → Kind `brain`, What `"Brain: " + brainModel` (brainModel
    from the existing engine probe in machine.go; empty → "Brain"),
    JobID/JobTitle = the **running local job** from the job store, if
    exactly one is running; Owner = that job's owner, else the lease
    owner.
  - `<cap>@<device>/<service>` → Kind `worker`, What `<service>`
    (e.g. `bench-worker`), Capability `<cap>`.
  - anything else → Kind `job`, What = holder.
  - Owner = `users.Resolve(lease.owner)`; OwnerName from `users.Get`,
    falling back to the id.
- GPU `MeasuredMB` = the exporter's used MB. When measured exceeds the
  sum of leases by more than 512 MB, add a slice Kind `untracked`,
  What "Not in the ledger", MB = the difference, Owner "" (shown grey).
- Queued leases go to their bucket's `Queued` with the same rules.
- Sort slices by MB, largest first.
- Any source that fails adds a line to `Errors` and the rest still
  renders (resourced down → no buckets, error "resourced down").

**Handler** gathers the inputs in parallel with the existing probe
helpers (`getBody(s.resourcedURL+"/state")`, `probeVRAM`, the engine
probe, the job store's running jobs, `users.Load`) with `probeTimeout`,
then calls `buildResources`.

**Check:** `go test ./internal/dashboard/ -run Resources`:
- fixture → one machine `homeai`, two buckets (`gpu`, `ram`);
- the gpu bucket has the brain slice (24176 MB), What "Brain: <model>"
  when a model is passed;
- the ram bucket has `cpu` worker slices (echo 64, audio 800, bench
  4096) and the queued GPU workers are on the gpu bucket's `Queued`;
- measured 26000 vs leased 24176 → one `untracked` slice of 1824 MB;
- the `alex` lease resolves Owner `alex`.

**Spec:** `specs/dashboard.md` Interfaces: `GET /api/resources`,
sources resourced + nvidia-exporter + job store + users.

**Deploy:** rebuild the dashboard. **Verify live:**
`curl -s 127.0.0.1:8080/api/resources | python3 -m json.tool | head -60`
shows the brain slice on the gpu bucket.

### uix-7 — `/resources` page: bars, legend, 5 s refresh, nav link (driver: local)

**Files:** new `internal/dashboard/templates/resources.html`,
`internal/dashboard/pages.go` (`handleResourcesPage`, renders the
template with no data; the page fetches the API),
`internal/dashboard/dashboard.go` (route `GET /resources`),
`internal/dashboard/templates/nav.html` (add `<a href="/resources">Resources</a>`
after Queue), `internal/dashboard/nav_test.go` (the link list),
`specs/dashboard.md`.

**Look.** Same dark palette as the other pages (`#0d1117` page,
`#161b22` cards, `#30363d` borders, `#c9d1d9` text).
- One card per machine: title (label, online dot green/grey), then one
  row per bucket.
- A bucket row: label on the left with `used / total GB` (one decimal,
  `DivGB`), then a full-width bar 28 px high with rounded ends:
  - one segment per slice, width = `mb / total_mb` as a percentage,
    background = the owner's colour (uix-8 sets colours; until then use
    `#388bfd` for brain, `#3fb950` for workers, `#d29922` for jobs,
    `#6e7681` for untracked);
  - the segment shows its `what` text inside when it is at least 8% of
    the bar, otherwise nothing (the tooltip has it);
  - free space is the bar background `#21262d`;
  - queued slices follow the used part as dashed-outline segments
    (`border: 1px dashed #8b949e`, transparent fill), clipped at 100%;
  - when `measured_mb` is set, a thin white tick marks it on the bar.
- Hovering a segment shows a tooltip: what, owner name, job id + title
  (linked to `/jobs/<id>`), model, MB, since (in the viewer's time zone,
  `toLocaleString()`), "preemptible" when true.
- Under the bars: a compact list of the same slices (one line each),
  for phones and for copy/paste.
- When `stream_active`: a banner "A game is streaming — the GPU is held".
- `errors[]` show as one muted line at the top.
- Refresh: `fetch('/api/resources')` every 5 s; keep the old view when
  a fetch fails and show "stale" next to the time.

**Check:**
- `go test ./internal/dashboard/`: the page route answers 200 and the
  HTML contains `id="resources-root"`; the nav test includes
  `/resources`.
- Playwright on the box: load the page with the API stubbed by
  `page.route` to return the uix-6 fixture; assert one machine card,
  two bucket rows and a segment whose title contains "Brain".

**Deploy:** rebuild the dashboard. **Verify live:** open
`http://111.1.2.27:8080/resources`; the GPU bar is almost full with
the brain; the RAM bar shows the CPU workers. Screenshot to the PR.

### uix-8 — multi-user on `/resources`: owner colours, owner filter, hidden details (driver: local)

**Files:** `internal/dashboard/resources.go`, `resources_test.go`,
`templates/resources.html`, `specs/dashboard.md`.

**Behaviour.**
- Server side, in the handler, with the viewer from the session (the
  same helper `/api/me` uses): for each slice whose owner the viewer
  cannot see (`users.CanSee(viewer, owner)` false) clear `JobID`,
  `JobTitle`, `Model`, `Capability`, set What "another user" and
  OwnerName "another user". MB, Since and Kind stay.
- Each response gains `owners: [{"id","name","colour"}]` for the owners
  present. Colour: a fixed palette of 8
  (`#388bfd,#3fb950,#d29922,#db61a2,#a371f7,#39c5cf,#f0883e,#8b949e`);
  `nathan` (the owner) is always the first; others take
  `palette[1 + fnv32(id) % 7]`. "another user" and untracked are
  `#6e7681`.
- Page: the legend (coloured dot + name) above the machines; clicking
  a name toggles a filter that dims other owners' segments to 25%
  opacity. The filter is kept in `location.hash` (`#owner=alex`).

**Check:** `go test ./internal/dashboard/ -run Resources`: a member
viewer `alex` sees Nathan's brain slice with What "another user" and
no JobID; the owner viewer sees everything; colours are stable across
two calls.

**Verify live:** with the login off, the bypass owner sees all details.
If a second user exists in `/users`, take a lease as them
(`curl -s -X POST 172.17.0.1:9104/lease -d '{"holder":"uix8-test","owner":"<id>","device":"cpu","ram_mb":64}'`),
see it on the page in their colour, then `DELETE /lease/<id>`.

### uix-9 — remote machines on `/resources` (driver: local)

**Files:** `internal/dashboard/resources.go`, `resources_test.go`
(new fixture `testdata/resources-state-remote.json`),
`templates/resources.html`, `specs/dashboard.md`.

**Behaviour.**
- A `remote:<host>` device becomes machine `<host>` with **one bucket**
  Kind `unified`, Label "Unified memory", Total `ram_total_mb`,
  `MeasuredMB = ram_total_mb - ram_free_mb` (when `ram_free_mb > 0`),
  slices from leases with that device (use `ram_mb`, or `vram_mb` when
  `ram_mb` is 0).
- `Online` = `present` and `last_report` within the last 3 minutes.
  Offline machines render greyed with "away since <time>".
- **Node fields from the mac plan, when present.** mac-4 may add to the
  device JSON: `node_state`, `wired_limit_mb`, `slots_total`,
  `slots_used`. Decode them as optional fields (add them to a local
  struct; do not change `internal/resources`). When `wired_limit_mb` is
  set, draw a tick on the bar at that value labelled "GPU wired limit";
  when slot counts are set, show "slots used/total" in the bucket label.
- mac-9 asks for nodes on this page: leave a comment in
  `resources.go` pointing at mac-9, and in `docs/work-board/mac-node-plan.md`
  under mac-9 add one line "the resources page exists (uix-9): render
  nodes there".

**Check:** `go test ./internal/dashboard/ -run Resources` with the
remote fixture (`remote:mac-m1`, `ram_total_mb` 65536, `ram_free_mb`
20000, one lease of 30000 MB owned by `nathan`, `wired_limit_mb`
49152): machine `mac-m1`, one unified bucket, measured 45536, one
slice; a `last_report` 10 minutes old → `Online` false.

**Verify live:** no remote node exists yet. Post a self-report the way
EVB-37 does (`specs/resourced.md`, `POST /device-report`) for a fake
host `uix9-test`, see it on the page, wait 3 minutes, see it go away.

### uix-10 — GPU history: last hour of measured VRAM under the GPU bar (driver: local)

**Files:** `internal/dashboard/resources.go` (new
`GET /api/resources/history?device=gpu`), `resources_test.go`,
`templates/resources.html`, `specs/dashboard.md`, the dashboard's
compose env `PROMETHEUS_URL` (default `http://prometheus:9090`; check
`specs/prometheus.md` for the real port and name).

**Behaviour.**
- The endpoint calls Prometheus
  `GET /api/v1/query_range?query=nvidia_gpu_mem_used_mb&start=<now-1h>&end=<now>&step=60`
  with a 2 s timeout and returns `{"points":[[unix, mb], ...],
  "total_mb": <from /state>}`. Prometheus down → 502
  `{"error":"prometheus down"}`.
- The page draws a 40 px tall sparkline (inline SVG polyline, stroke
  `#388bfd`, no axes) under the GPU bar, with "1 h" on the left and the
  max value on the right. It refreshes every 60 s, not every 5 s.

**Check:** `go test ./internal/dashboard/ -run History` with an
httptest Prometheus returning two points → the endpoint returns two
points; Prometheus down → 502.

**Verify live:** `curl -s '127.0.0.1:8080/api/resources/history?device=gpu' | head -c 300`
shows points; the page shows the line.

### uix-11 — live check of the whole epic and the specs (driver: local)

**Files:** none unless a fix is needed; `docs/dashboard.md` gets a
"Settings menu" and "Resources" paragraph if uix-5 did not add them.

**Steps.**
1. `go test ./internal/settings/ ./internal/settingsui/ ./internal/dashboard/ ./specs/`.
2. `/settings`: every menu link opens its panel; saving one panel
   changes only its keys (`curl` the settings before and after).
3. `/resources`: the GPU bar matches `nvidia-smi --query-gpu=memory.used
   --format=csv` within 5%; the brain slice names the running model.
4. Screenshot both pages (deviceScaleFactor 2) and attach them to the
   epic's Plane item with `jarvis-board comment UIX-1 "<what you saw>"`.
5. Anything wrong becomes a small follow-up card in this file, not a
   hidden fix.

**Check:** the four steps above pass; the PR body lists what was seen.
