// Package settingsui declares the sections of the /settings page
// (uix-2, docs/work-board/friendly-dashboard-plan.md). A Section is data:
// the dashboard renders it, the settings API saves it, and nothing here
// knows HTML or HTTP.
//
// The field vocabulary is the one internal/plugin declares (plg-1), so a
// built-in section and a plugin's settings are the same data and one
// renderer draws both.
//
// A field's Key IS its settings.json key. Values picks a section's keys
// out of a settings.Settings and ToKeys maps validated values back to
// keys, so adding a section is a declaration — there is no per-section
// code to write.
package settingsui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// Section is one card on /settings: a heading, the fields under it, and
// the settings.json keys it owns.
type Section struct {
	ID      string // [a-z0-9-]+: the URL fragment (#plan-flow) and the API id
	Title   string // the card heading
	Group   string // one of Groups: the menu heading this card sits under
	Summary string // one line in the menu
	Fields  []plugin.Field

	// Widget names a renderer for the whole card instead of plain
	// fields: one of Widgets, or "link:/path" for a card that points at
	// a page that already exists. Empty renders Fields.
	Widget string

	// Keys are the settings.json keys this section owns. Empty for a
	// widget section that saves through its own API (the cloud lane's
	// worker count lives in the job store, not settings.json). Every
	// field key must be listed here; Validate checks it.
	Keys []string
}

// Groups are the menu headings, in display order. A group with no
// section is simply not drawn.
var Groups = []string{"Work", "Errors", "Hardware", "Plugins", "People"}

// Widgets are the named renderers a section may ask for. "gpu-priority"
// draws the draggable tenant list (settings.gpu_priority); "cloud-workers"
// draws the cloud lane's worker count, which the job store holds.
var Widgets = []string{"gpu-priority", "cloud-workers"}

// LinkPrefix starts a widget that is a pointer at an existing dashboard
// page: "link:/users".
const LinkPrefix = "link:"

var (
	idRe  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	keyRe = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// Values returns the section's field values from the stored settings:
// each field's Default, then the settings.json value over it. The
// settings are marshalled and their keys picked, so no section needs
// code of its own; numbers arrive as float64 and lists as []any, the
// shapes plugin.Values' getters read.
func Values(sec Section, st settings.Settings) (plugin.Values, error) {
	m, err := settingsMap(st)
	if err != nil {
		return nil, fmt.Errorf("settingsui: section %q: %w", sec.ID, err)
	}
	out := plugin.Values{}
	for _, f := range sec.Fields {
		if f.Default != nil {
			out[f.Key] = f.Default
		}
		if v, ok := m[f.Key]; ok {
			out[f.Key] = v
		}
	}
	return out, nil
}

// ToKeys validates one section's values and maps them to settings.json
// keys: plugin.ValidateValues first (every key declared, every value its
// field's type, ints inside Min/Max, enums inside Options, model ids
// enabled in the registry with the field's Role), then one marshal per
// key. The caller merges the result into the settings file.
//
// A key the section does not own is refused here too: Validate catches
// it at startup, and the write path must not depend on that having run.
func ToKeys(sec Section, v map[string]any, reg *registry.File) (map[string]json.RawMessage, error) {
	if err := plugin.ValidateValues(sec.Fields, v, reg); err != nil {
		return nil, fmt.Errorf("settingsui: section %q: %w", sec.ID, err)
	}
	owned := make(map[string]bool, len(sec.Keys))
	for _, k := range sec.Keys {
		owned[k] = true
	}
	out := make(map[string]json.RawMessage, len(v))
	for k, raw := range v {
		if !owned[k] {
			return nil, fmt.Errorf("settingsui: section %q does not own the key %q", sec.ID, k)
		}
		b, err := json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("settingsui: section %q key %q: %w", sec.ID, k, err)
		}
		out[k] = b
	}
	return out, nil
}

// Validate checks a section list before the dashboard serves it: ids
// unique and well-formed, titles set, groups known, widgets known, field
// keys unique inside a section, and every field key listed in Keys.
func Validate(secs []Section) error {
	seen := map[string]bool{}
	for _, sec := range secs {
		if !idRe.MatchString(sec.ID) {
			return fmt.Errorf("settingsui: section id %q is not [a-z0-9-]+", sec.ID)
		}
		if seen[sec.ID] {
			return fmt.Errorf("settingsui: duplicate section id %q", sec.ID)
		}
		seen[sec.ID] = true
		if sec.Title == "" {
			return fmt.Errorf("settingsui: section %q has no title", sec.ID)
		}
		if !slices.Contains(Groups, sec.Group) {
			return fmt.Errorf("settingsui: section %q has unknown group %q", sec.ID, sec.Group)
		}
		if err := validateWidget(sec); err != nil {
			return err
		}
		if err := validateKeys(sec); err != nil {
			return err
		}
	}
	return nil
}

// validateWidget checks the card's renderer: empty, a named widget, or
// "link:/path".
func validateWidget(sec Section) error {
	w := sec.Widget
	if w == "" || slices.Contains(Widgets, w) {
		return nil
	}
	path, ok := strings.CutPrefix(w, LinkPrefix)
	if !ok {
		return fmt.Errorf("settingsui: section %q has unknown widget %q", sec.ID, w)
	}
	if !strings.HasPrefix(path, "/") || len(path) < 2 {
		return fmt.Errorf("settingsui: section %q widget %q is not %s/path", sec.ID, w, LinkPrefix)
	}
	return nil
}

// validateKeys checks the keys the section owns and that every field is
// one of them.
func validateKeys(sec Section) error {
	owned := map[string]bool{}
	for _, k := range sec.Keys {
		if !keyRe.MatchString(k) {
			return fmt.Errorf("settingsui: section %q owns the key %q, which is not [a-z0-9_]+", sec.ID, k)
		}
		owned[k] = true
	}
	declared := map[string]bool{}
	for _, f := range sec.Fields {
		if !keyRe.MatchString(f.Key) {
			return fmt.Errorf("settingsui: section %q has the field key %q, which is not [a-z0-9_]+", sec.ID, f.Key)
		}
		if declared[f.Key] {
			return fmt.Errorf("settingsui: section %q declares the key %q twice", sec.ID, f.Key)
		}
		declared[f.Key] = true
		if !owned[f.Key] {
			return fmt.Errorf("settingsui: section %q has the field %q but does not list it in Keys", sec.ID, f.Key)
		}
	}
	return nil
}

// settingsMap marshals a Settings to the settings.json map Values picks
// from.
func settingsMap(st settings.Settings) (map[string]any, error) {
	b, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}