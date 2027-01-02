package superagent

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// Runtime holds the tool plugins available to a superagent round and the
// settings values for the plugins enabled in this round.
type Runtime struct {
	All     []ToolPlugin
	Enabled []ToolPlugin
	Values  map[string]map[string]any
}

// SettingsPath returns the settings document used by the round. It mirrors
// agentjob's settings-file resolution so both readers use the same store.
func SettingsPath() string {
	if path := os.Getenv("SETTINGS_FILE"); path != "" {
		return path
	}
	return filepath.Join(agentjob.DataDir(), "settings.json")
}

// LoadRuntime resolves the enabled tool plugins without allowing a bad
// settings document to stop a round. A load failure falls back to the
// manifests' defaults; the kill switch applies in either case.
func LoadRuntime(path string, all []ToolPlugin) (*Runtime, error) {
	st, loadErr := settings.Load(path)
	cfg := make(map[string]plugin.PluginConfig, len(st.Plugins))
	if loadErr == nil {
		for id, config := range st.Plugins {
			cfg[id] = config
		}
	}

	r := &Runtime{
		All:     all,
		Enabled: make([]ToolPlugin, 0, len(all)),
		Values:  make(map[string]map[string]any),
	}

	kill := os.Getenv("SUPERAGENT_TOOLS")
	killSet := kill != ""
	killOff := false
	selected := make(map[string]bool)
	if killSet {
		trimmed := strings.TrimSpace(kill)
		killOff = strings.EqualFold(trimmed, "off") || strings.EqualFold(trimmed, "none")
		if !killOff {
			for _, id := range strings.Split(kill, ",") {
				if id = strings.TrimSpace(id); id != "" {
					selected[id] = true
				}
			}
		}
	}

	for _, p := range all {
		m := p.Manifest()
		enabled := ToolPluginEnabled(m, cfg)
		if loadErr != nil {
			// Fail open: only a manifest's default can enable a plugin when
			// the stored settings cannot be read or parsed.
			enabled = m.DefaultEnabled
		}
		if !enabled {
			continue
		}
		if killSet {
			if killOff || (!selected[m.ID] && !selected[m.Tool]) {
				continue
			}
		}
		r.Enabled = append(r.Enabled, p)
		r.Values[m.ID] = ToolPluginValues(m, cfg)
	}
	return r, nil
}

// Specs returns the prompt tool declarations in enabled plugin order.
func (r *Runtime) Specs() []ToolSpec {
	specs := make([]ToolSpec, 0, len(r.Enabled))
	for _, p := range r.Enabled {
		m := p.Manifest()
		specs = append(specs, ToolSpec{Name: m.Tool, Description: m.Args})
	}
	return specs
}

// ValuesFor returns the resolved values for id, or nil when id is not enabled.
func (r *Runtime) ValuesFor(id string) map[string]any {
	return r.Values[id]
}
