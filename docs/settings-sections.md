# Adding a settings section

`/settings` is drawn from data, not from hand-written HTML: `internal/settingsui`
declares the sections, the dashboard renders them, and the sections API
saves them. A field's `Key` **is** its `settings.json` key, so adding a
setting is a declaration — there is no per-section code to write. Pick one
of the three ways below.

The field vocabulary is `internal/plugin.Field`, the same one a plugin
manifest uses, so a built-in section and a plugin's settings are the same
data and one renderer draws both:

| `Type`    | Value                              | Extra fields            |
|-----------|------------------------------------|-------------------------|
| `bool`    | on/off                             | —                       |
| `int`     | whole number                       | `Min`, `Max` (0 = none) |
| `string`  | free text, a driver or model id    | —                       |
| `strings` | list                               | —                       |
| `enum`    | one of a fixed set                 | `Options` (required)    |
| `model`   | a model registry id                | `Role` (required)       |

Keys match `^[a-z0-9_]+$`; a section's `ID` matches `^[a-z0-9]+(-[a-z0-9]+)*$`
and is both the URL fragment (`/settings#plan-flow`) and the API id.

## 1. A plugin gets a section automatically

Declare `Settings` in the manifest (`internal/plugin.Manifest`). Nothing
else — no dashboard change, no HTML, no settings struct field.

```go
func (p *Plugin) Manifest() plugin.Manifest {
    return plugin.Manifest{
        ID:   "weather-alerts",
        Name: "Weather alerts",
        Settings: []plugin.Field{
            {Key: "rain_mm", Label: "Rain threshold (mm)", Type: plugin.TypeInt, Min: 0, Max: 100},
        },
        DefaultEnabled: false, // the on/off switch is not a Field
    }
}
```

The card lands under the `Plugins` group. The switch is stored as
`plugins.<id>.enabled`; the declared fields as `plugins.<id>.values`
(`settings.PluginConfig`). `plugin.ValidateManifest` rejects a bad key,
type, `Min`/`Max`, missing `Options`/`Role`, and a default that its own
field would reject; `plugin.ValidateValues` checks what Nathan saves.

## 2. A core feature whose settings live in `settings.json`

Three edits, in this order:

1. **`internal/settings/settings.go`** — add the field to `Settings` with
   a `json` tag equal to the key, give it a value in `Default()`, and add
   a check in `Validate()` (range, allowed values, non-empty). The saved
   document goes through `settings.Validate`, so a default `Default()`
   itself does not satisfy is a startup failure, not a UI warning.
2. **`internal/settingsui/sections.go`** — add or extend one `Section`:
   list the json keys in `Keys` and describe each in `Fields`. Every
   field key must appear in `Keys` (`settingsui.Validate` fails the
   dashboard's own startup check otherwise), and the write path refuses a
   key the section does not own. Reuse an existing section when the
   setting belongs to what that card already says; only add a section
   when it needs its own heading.
3. **Test:** `go test ./internal/settingsui/ ./internal/dashboard/`.

`settingsui.Values` reads the section's keys out of a `settings.Settings`
(each field's `Default`, then the stored value over it);
`settingsui.ToKeys` validates a save and maps it back to json keys.
Neither needs code of yours.

## 3. A feature with its own API

When the value does **not** live in `settings.json`, a section can carry a
`Widget` instead of `Fields`: the card is drawn by a named renderer and
the save goes wherever that widget says. Two exist today
(`settingsui.Widgets`):

- `cloud-workers` — the cloud lane's worker count, which the job store
  holds, not the settings file.
- `gpu-priority` — the draggable tenant list.

`Widget: "link:/users"` is the third shape: a card that points at a page
that already exists, with no save of its own.

A widget section leaves `Keys` empty (nothing in `settings.json` to own)
and its card's HTML and JS live in
`internal/dashboard/templates/settings.html`. Do not reach for this when
the value could live in `settings.json` — path 2 is three edits and no
renderer; path 3 is a card the generic renderer cannot draw and a save
path of its own.

## Worked example: a quiet-hours window on the Errors section

Nathan wants notifications suppressed between two clock times. The value
lives in `settings.json`, so this is path 2 — an existing section gains a
field.

```diff
--- a/internal/settings/settings.go
+++ b/internal/settings/settings.go
@@ type Settings struct {
        ErrorFixer        string `json:"error_fixer"`
        ErrorWaitMinutes  int    `json:"error_wait_minutes"`
        ErrorQueueEnabled bool   `json:"error_queue_enabled"`
+       // "22:00-07:00"; empty means never quiet. Wraps past midnight.
+       NotifyQuietHours string `json:"notify_quiet_hours"`
@@ func Default() Settings {
        ErrorWaitMinutes:  120,
        ErrorQueueEnabled: true,
+       NotifyQuietHours:  "",
@@ func (s Settings) Validate() error {
        if s.ErrorFixer == "" {
                return fmt.Errorf("settings: error_fixer must be set")
        }
+       if err := validateQuietHours(s.NotifyQuietHours); err != nil {
+               return err
+       }
        return s.validateGPUPriority()
 }
+
+// validateQuietHours accepts "" or "HH:MM-HH:MM" with both ends 00:00-23:59.
+func validateQuietHours(v string) error { /* ... */ return nil }
```

```diff
--- a/internal/settingsui/sections.go
+++ b/internal/settingsui/sections.go
@@        {
                ID:      "errors",
                Title:   "Error queue",
                Group:   "Errors",
-               Summary: "The fixer a failed job is sent to, how long it waits for that fix, and the master switch.",
+               Summary: "The fixer a failed job is sent to, how long it waits for that fix, the quiet hours, and the master switch.",
                Fields: []plugin.Field{
                        // ... the three existing error fields ...
+                       {
+                               Key:   "notify_quiet_hours",
+                               Label: "Quiet hours",
+                               Help:  "Notifications stay quiet between these times, HH:MM-HH:MM. Empty means never quiet.",
+                               Type:  plugin.TypeString,
+                       },
                },
-               Keys: []string{"error_queue_enabled", "error_fixer", "error_wait_minutes"},
+               Keys: []string{"error_queue_enabled", "error_fixer", "error_wait_minutes", "notify_quiet_hours"},
        },
```

Then `go test ./internal/settingsui/ ./internal/dashboard/`, and the
setting is on `/settings` under **Errors** with no other change anywhere.

## Checklists

- Plugin: manifest `Settings` declared → `go test ./internal/plugin/`.
- Core, in `settings.json`: field + `Default` + `Validate`, then a
  `Section` with `Keys` and `Fields` → `go test ./internal/settingsui/
  ./internal/dashboard/`.
- Own API: `Widget` in `settingsui.Widgets` (or `link:/path`), card and
  JS in `templates/settings.html`, `Keys` left empty.
- Never write the label, the help text or the settings file by hand in a
  template: the declaration is the only source, and a second copy is how
  the page and the validator drift apart.