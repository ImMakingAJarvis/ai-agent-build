// Package superagent includes tool plugins.
//
// A tool plugin runs inside a superagent round; it holds no queue, no listener
// and no model. It is not a bus plugin: it never appears in plugind,
// internal/plugins/registry.go or a specs/plugin-*.md.
package superagent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
)

var (
	toolIDRe   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	toolNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// ToolManifest declares one tool plugin and its settings. Tool is the tool
// name used by the superagent executor; Args sketches its JSON arguments.
type ToolManifest struct {
	ID             string
	Name           string
	Summary        string
	Tool           string
	Args           string
	Settings       []plugin.Field
	DefaultEnabled bool
	Write          bool
}

// ToolPlugin is implemented by a tool that runs in a superagent round.
type ToolPlugin interface {
	Manifest() ToolManifest
	Execute(ctx context.Context, env ToolEnv, args map[string]any) (string, error)
}

// ToolEnv is the environment a tool plugin may use during a round.
type ToolEnv struct {
	WorkDir string
	JobID   string
	HTTP    *http.Client
	Values  map[string]any
	Run     func(ctx context.Context, name string, args ...string) (string, error)
}

// ValidateToolManifest checks the tool declaration and applies the same
// settings-field rules as bus plugins.
func ValidateToolManifest(m ToolManifest) error {
	if !toolIDRe.MatchString(m.ID) {
		return fmt.Errorf("tool plugin %q: id must be kebab-case", m.ID)
	}
	if m.Name == "" {
		return fmt.Errorf("tool plugin %q: name is empty", m.ID)
	}
	if m.Summary == "" {
		return fmt.Errorf("tool plugin %q: summary is empty", m.ID)
	}
	if m.Args == "" {
		return fmt.Errorf("tool plugin %q: args is empty", m.ID)
	}
	if !toolNameRe.MatchString(m.Tool) {
		return fmt.Errorf("tool plugin %q: tool name %q must match [a-z][a-z0-9_]*", m.ID, m.Tool)
	}
	return plugin.ValidateFields(m.ID, m.Settings)
}

// ToolPluginEnabled resolves the stored switch, falling back to the
// manifest default only when no stored value is present.
func ToolPluginEnabled(m ToolManifest, cfg map[string]plugin.PluginConfig) bool {
	stored, ok := cfg[m.ID]
	if !ok || stored.Enabled == nil {
		return m.DefaultEnabled
	}
	return *stored.Enabled
}

// ToolPluginValues merges field defaults with the stored values. A nil
// default leaves its key absent until storage supplies a value.
func ToolPluginValues(m ToolManifest, cfg map[string]plugin.PluginConfig) map[string]any {
	values := make(map[string]any)
	for _, field := range m.Settings {
		if field.Default != nil {
			values[field.Key] = field.Default
		}
	}
	if stored, ok := cfg[m.ID]; ok {
		for key, value := range stored.Values {
			values[key] = value
		}
	}
	return values
}

// argStr returns a string argument as-is, or def when it is missing or has
// another type.
func argStr(args map[string]any, key, def string) string {
	if value, ok := args[key].(string); ok {
		return value
	}
	return def
}

// argInt returns a numeric argument as an int, or def when it is missing or
// has another type. JSON numbers decoded into any arrive as float64.
func argInt(args map[string]any, key string, def int) int {
	switch value := args[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case json.Number:
		if number, err := value.Float64(); err == nil {
			return int(number)
		}
	}
	return def
}

// argStrings accepts either a Go string slice or the []any produced by
// decoding a JSON array. A list containing a non-string returns nil.
func argStrings(args map[string]any, key string) []string {
	switch value := args[key].(type) {
	case []string:
		return value
	case []any:
		strings := make([]string, 0, len(value))
		for _, element := range value {
			text, ok := element.(string)
			if !ok {
				return nil
			}
			strings = append(strings, text)
		}
		return strings
	default:
		return nil
	}
}
